package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/support/bridgeapi"
	"github.com/go-redis/redis/v8"
)

const supportActionRedisPrefix = "ztapi:support-actions:v1:"

var errSupportActionThrottled = errors.New("support action budget unavailable")
var supportActionModel = regexp.MustCompile(`^zt-[a-z0-9][a-z0-9.\-]{0,125}$`)

// Use Redis time for cross-process accounting, not the Web instance's clock.
var takeSupportActionSlot = redis.NewScript(`
local clock = redis.call("TIME")
local ms = tonumber(clock[1]) * 1000 + math.floor(tonumber(clock[2]) / 1000)
redis.call("ZREMRANGEBYSCORE", KEYS[1], "-inf", ms - 60000)
if redis.call("ZCARD", KEYS[1]) >= tonumber(ARGV[1]) then return 0 end
redis.call("ZADD", KEYS[1], ms, ARGV[2])
redis.call("PEXPIRE", KEYS[1], 60000)
return 1
`)

func ClaimZTAPISupportActionNonce(ctx context.Context, nonce string) (bool, error) {
	if !common.RedisEnabled || common.RDB == nil {
		return false, errSupportActionThrottled
	}
	return common.RDB.SetNX(ctx, supportActionRedisPrefix+"nonce:"+nonce, "1", 181*time.Second).Result()
}

type supportActionTransport struct {
	key  string
	rate int
	base http.RoundTripper
}

func (t supportActionTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodGet || !common.RedisEnabled || common.RDB == nil {
		return nil, errSupportActionThrottled
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, errSupportActionThrottled
	}
	n, err := takeSupportActionSlot.Run(req.Context(), common.RDB, []string{supportActionRedisPrefix + t.key}, t.rate, hex.EncodeToString(nonce[:])).Int()
	if err != nil || n != 1 {
		return nil, errSupportActionThrottled
	}
	return t.base.RoundTrip(req)
}

var supportActionDirectTransport = func() *http.Transport {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = nil
	return t
}()

func newSupportReadbackHTTP(key string, rate int) *http.Client {
	return &http.Client{
		Transport:     supportActionTransport{key: key, rate: rate, base: supportActionDirectTransport},
		Timeout:       15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func RunZTAPISupportAction(ctx context.Context, action bridgeapi.ActionRequest) bridgeapi.ActionResult {
	result := bridgeapi.ActionResult{State: "unavailable"}
	if !action.Valid() || model.DB == nil || !common.RedisEnabled || common.RDB == nil {
		return result
	}
	switch action.Action {
	case bridgeapi.ReconcileRequest:
		return reconcileSupportRequest(ctx, action.ID, time.Now())
	case bridgeapi.CheckUSDTTransaction:
		result.State = checkSupportUSDTTransaction(ctx, action.ID, time.Now())
	}
	return result
}

func reconcileSupportRequest(ctx context.Context, request string, now time.Time) bridgeapi.ActionResult {
	db := model.DB.WithContext(ctx)
	var rows []model.ZTAPIRequestSettlement
	if err := db.Where("request_id = ?", request).Limit(2).Find(&rows).Error; err != nil {
		return bridgeapi.ActionResult{State: "unavailable"}
	}
	if len(rows) != 1 || rows[0].RequestID != request || !supportActionModel.MatchString(rows[0].PublicModel) {
		return bridgeapi.ActionResult{State: "not_found"}
	}
	row := rows[0]
	d := &bridgeapi.PublicDiagnosis{Model: row.PublicModel, Time: row.CreatedAt.UTC().Format(time.RFC3339)}
	var attempts []model.ZTAPIRequestAttempt
	if db.Where("settlement_id = ?", row.ID).Order("attempt").Limit(3).Find(&attempts).Error != nil {
		return bridgeapi.ActionResult{State: "unavailable"}
	}
	for _, a := range attempts {
		if a.HTTPStatus >= 100 && a.HTTPStatus <= 599 {
			d.HTTPStatus = a.HTTPStatus
		}
	}
	out := bridgeapi.ActionResult{Diagnosis: d}
	switch row.Status {
	case model.ZTAPISettlementSettled, model.ZTAPISettlementReleased:
		d.Settlement, out.State = row.Status, row.Status
		return out
	case model.ZTAPISettlementReserved, model.ZTAPISettlementPending:
		d.Settlement, out.State = "pending", "still_pending"
	default:
		return bridgeapi.ActionResult{State: "unavailable"}
	}
	if row.Status != model.ZTAPISettlementPending {
		return out
	}
	held, err := common.RDB.SetNX(ctx, supportActionRedisPrefix+"request:"+strings.ToLower(request), "1", 30*time.Second).Result()
	if err != nil || !held {
		return out
	}
	if _, err := model.ReleaseZTAPITriagedPending(row.ID, 0, now); err == nil {
		d.Settlement, out.State = "released", "released_now"
		return out
	}
	if len(attempts) == 0 || len(attempts) > 2 || !row.Dispatched || row.UpdatedAt.IsZero() ||
		row.UpdatedAt.After(now.Add(-3*time.Second)) || row.CreatedAt.Before(now.Add(-48*time.Hour)) {
		return out
	}
	for _, a := range attempts {
		if a.SafetyOutcome || a.UpstreamRequestID == "" || a.UpstreamRequestID != strings.TrimSpace(a.UpstreamRequestID) ||
			a.UpdatedAt.IsZero() || a.UpdatedAt.After(now.Add(-3*time.Second)) {
			return out
		}
		var other []uint
		if db.Model(&model.ZTAPIRequestAttempt{}).Where("upstream_request_id = ? AND settlement_id <> ?", a.UpstreamRequestID, row.ID).
			Limit(1).Pluck("id", &other).Error != nil || len(other) > 0 {
			return out
		}
	}
	client := newSupportReadbackHTTP("statement-per-minute", 15)
	applied := false
	switch attempts[0].ChannelID {
	case 13, 14:
		applied = reconcileSupportQianxing(ctx, row, attempts, client, now)
	case 4, 8:
		if len(attempts) == 1 {
			applied = reconcileSupportXcloud(ctx, row, attempts[0], client, now)
		}
	}
	var current model.ZTAPIRequestSettlement
	if db.Select("status").Take(&current, row.ID).Error == nil {
		switch current.Status {
		case model.ZTAPISettlementSettled, model.ZTAPISettlementReleased:
			d.Settlement, out.State = current.Status, current.Status
			if applied {
				out.State += "_now"
			}
		}
	}
	return out
}

func reconcileSupportQianxing(ctx context.Context, row model.ZTAPIRequestSettlement, attempts []model.ZTAPIRequestAttempt, client *http.Client, now time.Time) bool {
	var snap relaycommon.ZTAPIPublicationSnapshot
	if !model.ZTAPIQianxingSupportPendingEligible(row, attempts, now) ||
		common.RejectDuplicateJsonObjectMembers(strings.NewReader(row.PriceSnapshotJSON)) != nil ||
		common.UnmarshalJsonStr(row.PriceSnapshotJSON, &snap) != nil || snap.QianxingCostSourceID <= 0 {
		return false
	}
	statements := map[string]map[string][]xcloudTokenLogRow{}
	load := func(a model.ZTAPIRequestAttempt) map[string][]xcloudTokenLogRow {
		if cached, ok := statements[a.CredentialVersion]; ok {
			return cached
		}
		key := supportManagedCredential(a, "https://fast.qianxing.pro", true)
		if key == "" {
			return nil
		}
		entries, err := fetchQianxingStatement(ctx, client, key)
		if err != nil {
			return nil
		}
		statements[a.CredentialVersion] = entries
		return entries
	}
	n, _ := reconcileQianxingStatementRow(row, snap, attempts, load, now, true)
	return n == 1
}

func supportManagedCredential(a model.ZTAPIRequestAttempt, origin string, encrypted bool) string {
	ch, err := model.GetChannelById(a.ChannelID, true)
	if err != nil || ch == nil || !ch.ZTAPIManaged || strings.TrimRight(ch.GetBaseURL(), "/") != origin ||
		(encrypted && ch.ZTAPIKeyCiphertext == "") {
		return ""
	}
	for _, key := range ch.GetKeys() {
		if hash, err := model.FingerprintZTAPICredential(key); err == nil && hash.String() == a.CredentialVersion {
			return key
		}
	}
	return ""
}

func reconcileSupportXcloud(ctx context.Context, row model.ZTAPIRequestSettlement, a model.ZTAPIRequestAttempt, client *http.Client, now time.Time) bool {
	t, err := model.InspectZTAPIPendingTriage(model.DB.WithContext(ctx), row, now)
	if err != nil || !t.XcloudSampleVerified || t.Reason == "finalization_intent" ||
		(t.XcloudVerifiedBillID == "" && t.Reason != "xcloud_zero_charge_unverified") {
		return false
	}
	switch row.MissingDimensionsJSON {
	case model.ZTAPIMissingUpstreamBillingUnconfirmed, `["usage_zero_unconfirmed"]`, `["upstream_usage_missing"]`:
	default:
		return false
	}
	key := supportManagedCredential(a, ztapiXcloudAutoReconcileOrigin, false)
	if key == "" {
		return false
	}
	entries, err := fetchXcloudTokenLogRows(ctx, client, ztapiXcloudAutoReconcileOrigin, key)
	if err != nil {
		return false
	}
	var matches []xcloudTokenLogRow
	for _, e := range entries {
		if e.RequestID == a.UpstreamRequestID {
			matches = append(matches, e)
		}
	}
	if len(matches) != 1 {
		return false
	}
	e := matches[0]
	if t.Reason == "xcloud_zero_charge_unverified" && e.ID > 0 && e.Type == ztapiXcloudLogTypeError && e.ExplicitQuota && e.Quota == 0 {
		_, err := model.ReleaseZTAPITriagedXcloudPending(row.ID, now, model.ZTAPIXcloudZeroReceipt{
			LogID: e.ID, WireID: e.RequestID, Source: e.ModelName, Group: e.Group, CreatedAt: e.CreatedAt,
		})
		return err == nil
	}
	// A sampled route requires agreement with the collector's independent
	// debit record. Never create/modify a supplier sample from a chat request.
	digest := sha256.Sum256([]byte("xcloud/token-debit/v1\x00" + a.CredentialVersion + "\x00" + e.RequestID))
	if t.XcloudVerifiedBillID != hex.EncodeToString(digest[:]) || t.CashMicroU != e.Quota ||
		!verifiedXcloudBilledRow(row, a, e, now) || !unambiguousSupportXcloudStatement(e) {
		return false
	}
	return settleSupportXcloudStatement(row, a, e, t, now)
}

// Chat-triggered finalization accepts only the counters it can price. The
// collector's cash debit proves that a charge exists, not which client
// buckets were used.
func unambiguousSupportXcloudStatement(e xcloudTokenLogRow) bool {
	var other map[string]json.RawMessage
	if common.RejectDuplicateJsonObjectMembers(strings.NewReader(e.Other)) != nil ||
		common.UnmarshalJsonStr(e.Other, &other) != nil || other == nil {
		return false
	}
	count := func(key string) (int64, bool) {
		raw, exists := other[key]
		var n *int64
		returnCounter := json.Unmarshal(raw, &n) == nil && n != nil && *n >= 0 && *n <= 1<<31-1
		if !exists || !returnCounter {
			return 0, false
		}
		return *n, true
	}
	if _, ok := count("cache_tokens"); !ok {
		return false
	}
	creation, ok := count("cache_creation_tokens")
	if !ok {
		return false
	}
	writes := int64(0)
	for _, key := range []string{"claude_cache_creation_5_m_tokens", "claude_cache_creation_1_h_tokens"} {
		if _, exists := other[key]; exists {
			n, ok := count(key)
			if !ok {
				return false
			}
			writes += n
		}
	}
	if creation != writes {
		return false
	}
	for key, raw := range other {
		lower := strings.ToLower(key)
		switch lower {
		case "cache_tokens", "cache_creation_tokens", "claude_cache_creation_5_m_tokens", "claude_cache_creation_1_h_tokens", "usage_semantic":
		case "billing_usage":
			// Redundant native usage must be checked for equality before it
			// can override top-level counters. Leave it to assisted review.
			if string(raw) != "null" {
				return false
			}
		default:
			if strings.Contains(lower, "cache") || strings.Contains(lower, "billing") || strings.Contains(lower, "token") ||
				strings.Contains(lower, "tool_use") || strings.Contains(lower, "audio") || strings.Contains(lower, "image") {
				if n, ok := count(key); !ok || n != 0 {
					return false
				}
			}
		}
	}
	return e.PromptTokens >= 0 && e.PromptTokens <= 1<<31-1 && e.CompletionTokens >= 0 && e.CompletionTokens <= 1<<31-1
}

func settleSupportXcloudStatement(row model.ZTAPIRequestSettlement, a model.ZTAPIRequestAttempt, e xcloudTokenLogRow, t model.ZTAPIPendingTriage, now time.Time) bool {
	quantities, semantic, ok := extractXcloudQuantities(row, e)
	if !ok {
		return false
	}
	nonzero := quantities[:0]
	for _, q := range quantities {
		if q.Quantity > 0 {
			nonzero = append(nonzero, q)
		}
	}
	sub := model.ZTAPIAttemptBillingSubmission{
		RequestID: row.RequestID, UserID: row.UserID, Attempt: a.Attempt, ChannelID: a.ChannelID,
		Kind: "billed", UsageSemantic: semantic, Usage: nonzero,
	}
	priced, err := PriceZTAPIAttemptBilling(row, sub)
	actual := int64(priced.ConsumeLog.Quota)
	if err != nil || actual <= 0 || actual > row.ReservedQuota {
		return false
	}
	dims, err := common.Marshal(priced.Dimensions)
	if err != nil {
		return false
	}
	usage, err := common.Marshal(map[string]any{
		"prompt_tokens": priced.ConsumeLog.PromptTokens, "completion_tokens": priced.ConsumeLog.CompletionTokens,
		"total_tokens":   priced.ConsumeLog.PromptTokens + priced.ConsumeLog.CompletionTokens,
		"usage_semantic": semantic, "usage_source": "xcloud_support_reconciled", "supplier_log_id": e.ID,
	})
	if err != nil {
		return false
	}
	priced.ConsumeLog.UpstreamRequestId = a.UpstreamRequestID
	_, err = model.FinalizeZTAPISupportSampledBilling(row, a, t.XcloudVerifiedBillID, t.CashMicroU, actual, string(usage), string(dims),
		model.ZTAPISettlementEvidence{FinalAttempt: a.Attempt, ConsumeLog: priced.ConsumeLog}, now)
	if err != nil {
		return false
	}
	_, _ = model.ProcessPendingZTAPISettlementLogs(1)
	return true
}
