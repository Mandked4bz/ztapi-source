package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const (
	ztapiQianxingLogURL           = "https://fast.qianxing.pro/api/log/token"
	ztapiQianxingMaxStatementBody = 8 << 20
	ztapiQianxingCodexGroup       = "codex-\u7a33\u5b9a"
	ztapiQianxingCodexLegacyGroup = "codex-\u7a33\u5b9a-\u514d\u8d39fast\u6a21\u5f0f"
)

var ztapiLastQianxingAutoReconcileUnix atomic.Int64

func runZTAPIQianxingAutoReconcileIfDue(ctx context.Context) {
	if !common.IsMasterNode || os.Getenv("ZTAPI_ENV") != "production" || model.DB == nil {
		return
	}
	now := time.Now()
	last := ztapiLastQianxingAutoReconcileUnix.Load()
	if now.Unix()-last < 180 || !ztapiLastQianxingAutoReconcileUnix.CompareAndSwap(last, now.Unix()) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	n, err := ReconcileZTAPIQianxingPendingOnce(ctx, model.DB, &http.Client{}, now)
	if n > 0 {
		logger.LogInfo(ctx, fmt.Sprintf("ZTAPI Qianxing auto-reconciler resolved %d pending settlements", n))
	}
	if err != nil {
		logger.LogWarn(ctx, "ZTAPI Qianxing auto-reconciliation deferred by statement or storage error")
	}
}

func fetchQianxingStatement(ctx context.Context, client *http.Client, key string) (map[string][]xcloudTokenLogRow, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ztapiQianxingLogURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	safeClient := *client
	safeClient.Timeout = 15 * time.Second
	safeClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := safeClient.Do(req)
	if err != nil {
		return nil, errors.New("Qianxing statement request failed")
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Qianxing statement HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, ztapiQianxingMaxStatementBody+1))
	if err != nil || len(raw) > ztapiQianxingMaxStatementBody || common.RejectDuplicateJsonObjectMembers(bytes.NewReader(raw)) != nil {
		return nil, errors.New("invalid Qianxing statement payload")
	}
	var env struct {
		Success bool            `json:"success"`
		Data    json.RawMessage `json:"data"`
	}
	if common.Unmarshal(raw, &env) != nil || !env.Success {
		return nil, errors.New("unsuccessful Qianxing statement")
	}
	var rows []xcloudTokenLogRow
	if common.Unmarshal(env.Data, &rows) != nil {
		var paged struct {
			Items []xcloudTokenLogRow `json:"items"`
		}
		if common.Unmarshal(env.Data, &paged) != nil {
			return nil, errors.New("invalid Qianxing statement rows")
		}
		rows = paged.Items
	}
	byWire := make(map[string][]xcloudTokenLogRow)
	for _, r := range rows {
		if wire := strings.TrimSpace(r.RequestID); wire != "" {
			byWire[wire] = append(byWire[wire], r)
		}
	}
	return byWire, nil
}

type qianxingStatementUsage struct {
	ToolSurcharges []json.RawMessage          `json:"tool_surcharges"`
	Expression     string                     `json:"expr_b64"`
	MatchedTier    string                     `json:"matched_tier"`
	BillingMode    string                     `json:"billing_mode"`
	RequestPath    string                     `json:"request_path"`
	GroupRatio     json.Number                `json:"group_ratio"`
	UserGroupRatio json.Number                `json:"user_group_ratio"`
	UsageSemantic  string                     `json:"usage_semantic"`
	BillingTokens  map[string]json.RawMessage `json:"billing_tokens"`
	CacheRead      *int64                     `json:"cache_tokens"`
	CacheCreation  *int64                     `json:"cache_creation_tokens"`
	StreamStatus   struct {
		Status         string `json:"status"`
		ResponseStatus string `json:"response_status"`
	} `json:"stream_status"`
	BillingUsage *struct {
		Semantic    string                        `json:"semantic"`
		ClaudeUsage *qianxingStatementClaudeUsage `json:"claude_usage"`
	} `json:"billing_usage"`
}

type qianxingStatementClaudeUsage struct {
	Input    *int64 `json:"input_tokens"`
	Output   *int64 `json:"output_tokens"`
	Read     *int64 `json:"cache_read_input_tokens"`
	Creation *int64 `json:"cache_creation_input_tokens"`
	Cache    *struct {
		Write5m *int64 `json:"ephemeral_5m_input_tokens"`
		Write1h *int64 `json:"ephemeral_1h_input_tokens"`
	} `json:"cache_creation"`
}

func qianxingStatementRoute(channel int, source string) (group, ratio, semantic string) {
	switch {
	case channel == types.QianxingGeminiChannel && types.IsQianxingGemini(source):
		return types.QianxingGeminiGroup, "0.8", "openai"
	case channel == 13 && types.IsZTAPIQianxingCodexModel(source):
		return ztapiQianxingCodexGroup, "0.2", "openai"
	case channel == 14 && types.IsZTAPIQianxingClaudeModel(source):
		return "claude-max", "1.4", "anthropic"
	default:
		return "", "", ""
	}
}

func qianxingStatementGroupMatches(expected, actual string) bool {
	if expected == "" || actual == "" {
		return false
	}
	if actual == expected {
		return true
	}
	return expected == ztapiQianxingCodexGroup && actual == ztapiQianxingCodexLegacyGroup
}

func decodeQianxingStatementUsage(s string) (qianxingStatementUsage, bool) {
	var out qianxingStatementUsage
	if len(s) == 0 || common.RejectDuplicateJsonObjectMembers(strings.NewReader(s)) != nil ||
		common.UnmarshalJsonStr(s, &out) != nil {
		return out, false
	}
	return out, true
}

func qianxingStatRatio(other qianxingStatementUsage, expected string) bool {
	ratio, err := decimal.NewFromString(other.GroupRatio.String())
	if err != nil || !ratio.Equal(decimal.RequireFromString(expected)) {
		return false
	}
	if other.UserGroupRatio != "" {
		user, err := decimal.NewFromString(other.UserGroupRatio.String())
		return err == nil && (user.Equal(decimal.NewFromInt(-1)) || user.Equal(ratio))
	}
	return true
}

func qianxingZeroReceipt(r xcloudTokenLogRow, other qianxingStatementUsage) bool {
	if !r.ExplicitQuota || r.Quota != 0 {
		return false
	}
	status, response := other.StreamStatus.Status, other.StreamStatus.ResponseStatus
	if response == "completed" || r.CompletionTokens != 0 {
		return false
	}
	return r.Type == 5 || (r.Type == 2 && (status == "error" || status == "failed" || response == "error" || response == "failed"))
}

func qianxingBilledQuantities(r xcloudTokenLogRow, other qianxingStatementUsage, semantic string) ([]model.ZTAPIAttemptBillingQuantity, bool) {
	if !r.ExplicitTokens || r.PromptTokens < 0 || r.CompletionTokens < 0 ||
		r.PromptTokens > math.MaxInt32 || r.CompletionTokens > math.MaxInt32 ||
		(other.UsageSemantic != "" && other.UsageSemantic != semantic) {
		return nil, false
	}
	counts := make(map[string]int64, len(other.BillingTokens))
	for dim, raw := range other.BillingTokens {
		var count *int64
		if common.Unmarshal(raw, &count) != nil || count == nil || *count < 0 || *count > math.MaxInt32 {
			return nil, false
		}
		switch dim {
		case "p", "c", "cr", "cc", "cc1h", "len":
		default:
			if *count != 0 {
				return nil, false
			}
		}
		counts[dim] = *count
	}
	for _, dim := range []string{"p", "c", "cr", "cc", "cc1h", "ai", "ao", "cc12h", "img", "img_cr", "img_o"} {
		if _, found := counts[dim]; !found {
			return nil, false
		}
	}
	p, c, cr, w5, w1 := counts["p"], counts["c"], counts["cr"], counts["cc"], counts["cc1h"]
	if c != r.CompletionTokens || p+c+cr+w5+w1 > math.MaxInt32 ||
		!qianxingCompatibleCounter(other.CacheRead, cr) || !qianxingCompatibleCounter(other.CacheCreation, w5+w1) {
		return nil, false
	}
	switch semantic {
	case "openai":
		if p+cr != r.PromptTokens || w5 != 0 || w1 != 0 || other.BillingUsage != nil {
			return nil, false
		}
	case "anthropic":
		if p != r.PromptTokens || (cr > 0 && other.CacheRead == nil) || (w5+w1 > 0 && other.CacheCreation == nil) {
			return nil, false
		}
		if other.BillingUsage != nil {
			cu := other.BillingUsage.ClaudeUsage
			if other.BillingUsage.Semantic != "anthropic" || cu == nil ||
				!qianxingRequiredCounter(cu.Input, p) || !qianxingRequiredCounter(cu.Output, c) ||
				!qianxingRequiredCounter(cu.Read, cr) || !qianxingRequiredCounter(cu.Creation, w5+w1) ||
				(cu.Cache == nil && w5+w1 != 0) || (cu.Cache != nil &&
				(!qianxingOptionalZeroCounter(cu.Cache.Write5m, w5) || !qianxingOptionalZeroCounter(cu.Cache.Write1h, w1))) {
				return nil, false
			}
		} else if w5 != 0 && w1 != 0 {
			return nil, false
		}
	default:
		return nil, false
	}
	all := []model.ZTAPIAttemptBillingQuantity{
		{Dimension: "input_tokens", Quantity: p},
		{Dimension: "output_tokens", Quantity: c},
		{Dimension: "cache_read", Quantity: cr},
		{Dimension: "cache_write_5m", Quantity: w5},
		{Dimension: "cache_write_1h", Quantity: w1},
	}
	quantities := make([]model.ZTAPIAttemptBillingQuantity, 0, len(all))
	for _, q := range all {
		if q.Quantity != 0 {
			quantities = append(quantities, q)
		}
	}
	return quantities, len(quantities) != 0
}

// Verify exact supplier evidence before projecting the inline image subset
// into the legacy OpenAI reader. Never infer a cache price from a zero sample.
func verifiedGeminiStatement(r xcloudTokenLogRow, u *qianxingStatementUsage) bool {
	if !types.IsQianxingGemini(r.ModelName) || r.Group != types.QianxingGeminiGroup || u.RequestPath != "/v1/chat/completions" || !qianxingStatRatio(*u, "0.8") || u.UserGroupRatio.String() != "-1" || u.BillingMode != "tiered_expr" || u.MatchedTier != "base" || u.BillingUsage != nil || len(u.ToolSurcharges) != 0 || len(u.BillingTokens) != 12 || r.Quota <= 0 || !r.ExplicitQuota || !r.ExplicitTokens || r.PromptTokens <= 0 || r.CompletionTokens <= 0 || r.PromptTokens > math.MaxInt32 || r.CompletionTokens > math.MaxInt32 {
		return false
	}
	expr := `tier("base", p * 1.5 + c * 7.5 + cr * 0.075 + cc * 1.875)`
	rate := int64(6)
	if r.ModelName == "gemini-4-neon" {
		rate = 12
		expr = `tier("base", p * 3 + c * 15 + cr * 0.15 + cc * 3.75)`
	}
	if u.Expression != base64.StdEncoding.EncodeToString([]byte(expr)) || (rate*(r.PromptTokens+5*r.CompletionTokens)+5)/10 != r.Quota {
		return false
	}
	for _, k := range []string{"cr", "cc", "cc1h", "cc12h", "img_cr", "img_o", "ao", "ai"} {
		if string(u.BillingTokens[k]) != "0" {
			return false
		}
	}
	var pixels, length *int64
	if common.Unmarshal(u.BillingTokens["img"], &pixels) != nil || pixels == nil || *pixels < 0 || *pixels > r.PromptTokens || common.Unmarshal(u.BillingTokens["len"], &length) != nil || length == nil || *length != r.PromptTokens {
		return false
	}
	// Mutate a private map, not the stored JSON from the supplier.
	normalized := make(map[string]json.RawMessage, 12)
	for k, x := range u.BillingTokens {
		normalized[k] = x
	}
	normalized["img"] = json.RawMessage("0")
	u.BillingTokens = normalized
	return true
}

func qianxingCompatibleCounter(counter *int64, count int64) bool {
	return counter == nil || *counter == count
}

func qianxingRequiredCounter(counter *int64, count int64) bool {
	return counter != nil && *counter == count
}

func qianxingOptionalZeroCounter(counter *int64, count int64) bool {
	return (counter == nil && count == 0) || qianxingRequiredCounter(counter, count)
}

// ReconcileZTAPIQianxingPendingOnce only treats an explicitly matched supplier
// statement as evidence. An absent row (including a truncated page) proves nothing.
func ReconcileZTAPIQianxingPendingOnce(ctx context.Context, db *gorm.DB, client *http.Client, now time.Time) (int, error) {
	if ctx == nil || db == nil || db != model.DB || client == nil {
		return 0, errors.New("invalid Qianxing reconciliation arguments")
	}
	db = db.WithContext(ctx)
	keys := make(map[int]map[string]string, 2)
	statements := make(map[string]map[string][]xcloudTokenLogRow, 2)
	var errs []error
	loadStatement := func(a model.ZTAPIRequestAttempt) map[string][]xcloudTokenLogRow {
		byHash, found := keys[a.ChannelID]
		if !found {
			byHash = make(map[string]string)
			ch, err := model.GetChannelById(a.ChannelID, true)
			if err == nil && ch.ZTAPIManaged && ch.ZTAPIKeyCiphertext != "" &&
				strings.TrimRight(ch.GetBaseURL(), "/") == "https://fast.qianxing.pro" {
				for _, key := range ch.GetKeys() {
					if hash, err := model.FingerprintZTAPICredential(key); err == nil {
						byHash[hash.String()] = key
					}
				}
			} else if err != nil {
				errs = append(errs, errors.New("Qianxing reconciliation could not load managed channel"))
			}
			keys[a.ChannelID] = byHash
		}
		key := byHash[a.CredentialVersion]
		if key == "" {
			return nil
		}
		rows, found := statements[a.CredentialVersion]
		if !found {
			var err error
			rows, err = fetchQianxingStatement(ctx, client, key)
			if err != nil {
				errs = append(errs, err)
			}
			statements[a.CredentialVersion] = rows
		}
		return rows
	}

	resolved, last := 0, uint(0)
	const pageSize = 100
	for ctx.Err() == nil {
		var rows []model.ZTAPIRequestSettlement
		qianxing := db.Model(&model.ZTAPIRequestAttempt{}).Select("1").
			Where("settlement_id = ztapi_request_settlements.id AND channel_id IN ?", []int{13, 14, types.QianxingGeminiChannel})
		if err := db.Where("status = ? AND created_at BETWEEN ? AND ? AND id > ? AND dispatched = ?",
			model.ZTAPISettlementPending, now.Add(-48*time.Hour), now.Add(-90*time.Second), last, true).
			Where("EXISTS (?)", qianxing).Order("id").Limit(pageSize).Find(&rows).Error; err != nil {
			return resolved, err
		}
		for _, row := range rows {
			last = row.ID
			if ctx.Err() != nil {
				break
			}
			if !model.ZTAPIQianxingPendingEligible(row, now) {
				continue
			}
			var snap relaycommon.ZTAPIPublicationSnapshot
			if common.RejectDuplicateJsonObjectMembers(strings.NewReader(row.PriceSnapshotJSON)) != nil ||
				common.UnmarshalJsonStr(row.PriceSnapshotJSON, &snap) != nil || snap.QianxingCostSourceID <= 0 ||
				types.ZTAPIQianxingPublicName(snap.SourceModel) != row.PublicModel {
				continue
			}
			var attempts []model.ZTAPIRequestAttempt
			if err := db.Where("settlement_id = ?", row.ID).Order("attempt").Limit(3).Find(&attempts).Error; err != nil {
				return resolved, err
			}
			if len(attempts) < 1 || len(attempts) > 2 {
				continue
			}
			n, err := reconcileQianxingStatementRow(row, snap, attempts, loadStatement, now, false)
			resolved += n
			if err != nil && !errors.Is(err, model.ErrZTAPISettlementConflict) && !errors.Is(err, model.ErrZTAPISettlementPending) {
				errs = append(errs, err)
			}
		}
		if len(rows) < pageSize {
			break
		}
	}
	if db.Migrator().HasTable(&model.NanoReceipt{}) {
		if e := reconcileNanoLosses(db, loadStatement, now); e != nil {
			errs = append(errs, e)
		}
	}
	return resolved, errors.Join(append(errs, ctx.Err())...)
}

func reconcileQianxingStatementRow(row model.ZTAPIRequestSettlement, snap relaycommon.ZTAPIPublicationSnapshot,
	attempts []model.ZTAPIRequestAttempt, statement func(model.ZTAPIRequestAttempt) map[string][]xcloudTokenLogRow,
	now time.Time, immediate bool) (int, error) {
	zero := make([]model.ZTAPINoChargeAttempt, 0, len(attempts))
	for _, a := range attempts {
		group, ratio, semantic := qianxingStatementRoute(a.ChannelID, snap.SourceModel)
		if group == "" || a.SafetyOutcome || a.UpstreamRequestID == "" || a.UpstreamRequestID != strings.TrimSpace(a.UpstreamRequestID) {
			return 0, nil
		}
		gemini := a.ChannelID == types.QianxingGeminiChannel
		if gemini && (immediate || len(attempts) != 1 || a.Protocol != "/v1/chat/completions" || !types.QianxingGeminiBinding(snap.SourceModel, snap.PublicName, snap.AllowedChannelIDs) || snap.PublicName != row.PublicModel || snap.QianxingCostSourceID <= 0 || snap.PriceSourceID <= 0 || snap.PriceSourceID == snap.QianxingCostSourceID || snap.XcloudCostSourceID != 0) {
			return 0, nil
		}
		matches := statement(a)[a.UpstreamRequestID]
		if len(matches) != 1 {
			return 0, nil
		}
		r := matches[0]
		if r.ID <= 0 || r.RequestID != a.UpstreamRequestID || !qianxingStatementGroupMatches(group, r.Group) || r.ModelName != snap.SourceModel ||
			r.CreatedAt < a.CreatedAt.Add(-3*time.Second).Unix() || r.CreatedAt > now.Add(3*time.Second).Unix() {
			return 0, nil
		}
		other, ok := decodeQianxingStatementUsage(r.Other)
		// Error rows may omit pricing metadata; if present it must agree.
		if (!ok && (r.Type != 5 || strings.TrimSpace(r.Other) != "")) ||
			(other.GroupRatio != "" && !qianxingStatRatio(other, ratio)) {
			return 0, nil
		}
		search := row.MissingDimensionsJSON == `["web_search"]`
		if !search && len(other.ToolSurcharges) != 0 {
			return 0, nil
		}
		if gemini && (other.RequestPath != "/v1/chat/completions" || !qianxingStatRatio(other, ratio) || other.UserGroupRatio.String() != "-1" || !r.ExplicitTokens || r.PromptTokens < 0 || other.BillingUsage != nil || search) {
			return 0, nil
		}
		if qianxingZeroReceipt(r, other) {
			if gemini && (r.Type != 5 || len(other.BillingTokens) > 0 || other.CacheRead != nil && *other.CacheRead != 0 || other.CacheCreation != nil && *other.CacheCreation != 0) {
				return 0, nil
			}
			if search {
				return 0, nil
			}
			zero = append(zero, model.ZTAPINoChargeAttempt{
				Attempt: a.Attempt, ChannelID: a.ChannelID, CredentialVersion: a.CredentialVersion, UpstreamRequestID: a.UpstreamRequestID,
				VerificationReference: fmt.Sprintf("qianxing:/api/log/token:id=%d:type=%d:quota=0", r.ID, r.Type),
			})
			continue
		}
		if len(attempts) != 1 || len(snap.AllowedChannelIDs) != 1 || snap.AllowedChannelIDs[0] != a.ChannelID ||
			r.Type != 2 || !r.ExplicitQuota || r.Quota <= 0 || !qianxingStatRatio(other, ratio) {
			return 0, nil
		}
		if gemini && !verifiedGeminiStatement(r, &other) {
			return 0, nil
		}
		quantities, ok := qianxingBilledQuantities(r, other, semantic)
		if !ok {
			return 0, nil
		}
		var proof *model.ZTAPIUnsolicitedSearchProof
		if search {
			if immediate || a.ChannelID != 14 || a.Protocol != "/v1/messages" || a.HTTPStatus != 200 || other.RequestPath != "/v1/messages" ||
				other.StreamStatus.Status != "ok" || other.StreamStatus.ResponseStatus != "completed" || other.UsageSemantic != "anthropic" ||
				other.BillingMode != "tiered_expr" || other.MatchedTier != "base" || len(other.ToolSurcharges) != 1 || other.UserGroupRatio.String() != "-1" {
				return 0, nil
			}
			var tool struct {
				Name  string `json:"name"`
				Count int64  `json:"count"`
				Price int64  `json:"price"`
			}
			if common.DecodeJsonStrict(bytes.NewReader(other.ToolSurcharges[0]), &tool) != nil || tool.Name != "web_search" || tool.Price != 10 {
				return 0, nil
			}
			counts, wire := model.ZTAPIQianxingUnsolicitedSearch(row)
			if counts == nil || counts["web_search"] != tool.Count || len(counts) != len(quantities)+1 {
				return 0, nil
			}
			for _, q := range quantities {
				if counts[q.Dimension] != q.Quantity {
					return 0, nil
				}
			}
			proof = &model.ZTAPIUnsolicitedSearchProof{Source: model.ZTAPIUnsolicitedSearch, LogID: int64(r.ID), Quota: int64(r.Quota), Count: tool.Count, RequestID: r.RequestID, WireSHA256: wire, Expression: other.Expression}
		}
		return finalizeQianxingBilled(row, a, r, quantities, semantic, now, immediate, proof)
	}
	if len(zero) == 0 {
		return 0, nil
	}
	source := model.ZTAPIQianxingZeroChargeSource
	if immediate {
		source = model.ZTAPIQianxingSupportZeroChargeSource
	}
	proof := model.ZTAPINoChargeProof{
		Source: source, ProofID: "qianxing-zero:" + row.OperationID,
		VerificationReference: zero[0].VerificationReference, Attempts: zero,
	}
	var err error
	if immediate {
		_, err = model.ResolveZTAPIQianxingSupportNoCharge(row.ID, now, proof)
	} else {
		_, err = model.ResolveZTAPIPendingNoChargeSystem(row.ID, proof)
	}
	if err != nil {
		return 0, err
	}
	return 1, nil
}

func finalizeQianxingBilled(row model.ZTAPIRequestSettlement, a model.ZTAPIRequestAttempt, r xcloudTokenLogRow,
	quantities []model.ZTAPIAttemptBillingQuantity, semantic string, now time.Time, immediate bool, proof *model.ZTAPIUnsolicitedSearchProof) (int, error) {
	sub := model.ZTAPIAttemptBillingSubmission{
		RequestID: row.RequestID, UserID: row.UserID, Attempt: a.Attempt, ChannelID: a.ChannelID,
		Kind: "billed", UsageSemantic: semantic, Usage: quantities,
	}
	priced, err := PriceZTAPIAttemptBilling(row, sub)
	actual := int64(priced.ConsumeLog.Quota)
	if err != nil || actual <= 0 || actual > row.ReservedQuota {
		return 0, nil
	}
	if a.ChannelID == types.QianxingGeminiChannel && (actual > math.MaxInt32 || actual*623*663*8 < r.Quota*735*100*10) {
		return 0, nil
	}
	dims, err := common.Marshal(priced.Dimensions)
	if err != nil {
		return 0, err
	}
	record := map[string]any{
		"prompt_tokens": priced.ConsumeLog.PromptTokens, "completion_tokens": priced.ConsumeLog.CompletionTokens,
		"total_tokens":   priced.ConsumeLog.PromptTokens + priced.ConsumeLog.CompletionTokens,
		"usage_semantic": semantic, "usage_source": "qianxing_reconciled",
		"supplier_log_id": r.ID, "supplier_quota": r.Quota,
	}
	if proof != nil {
		counts, _ := model.ZTAPIQianxingUnsolicitedSearch(row)
		if !model.ZTAPIQianxingSearchCost(r.ModelName, counts, *proof, actual) {
			return 0, nil
		}
		record[model.ZTAPIUnsolicitedSearch] = proof
		record["usage_source"] = model.ZTAPIUnsolicitedSearch
	}
	usage, err := common.Marshal(record)
	if err != nil {
		return 0, err
	}
	priced.ConsumeLog.UpstreamRequestId = a.UpstreamRequestID
	_, err = model.FinalizeZTAPIQianxingPendingBilled(row, a, now, actual, string(usage), string(dims),
		model.ZTAPISettlementEvidence{FinalAttempt: a.Attempt, ConsumeLog: priced.ConsumeLog}, immediate)
	if err != nil {
		return 0, err
	}
	_, err = model.ProcessPendingZTAPISettlementLogs(1)
	return 1, err
}
