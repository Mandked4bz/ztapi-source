package service

import (
	"bytes"
	"context"
	"crypto/sha256"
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
	"gorm.io/gorm"
)

const (
	ztapiXcloudAutoReconcileInterval  = 3 * time.Minute
	ztapiXcloudAutoReconcileMinAge    = 90 * time.Second
	ztapiXcloudAutoReconcileAbsentAge = 15 * time.Minute
	ztapiXcloudAutoReconcileLookback  = 48 * time.Hour
	ztapiXcloudAutoReconcileMaxBody   = 8 << 20
	ztapiXcloudAutoReconcileOrigin    = "https://www.xcloudtoken.com"
	ztapiXcloudLogTypeConsume         = 2
	ztapiXcloudLogTypeError           = 5
)

var ztapiLastXcloudAutoReconcileUnix atomic.Int64

func runZTAPIXcloudAutoReconcileIfDue(ctx context.Context) {
	if os.Getenv("ZTAPI_ENV") != "production" || model.DB == nil {
		return
	}
	now := time.Now()
	last := ztapiLastXcloudAutoReconcileUnix.Load()
	if last > 0 && now.Unix()-last < int64(ztapiXcloudAutoReconcileInterval/time.Second) {
		return
	}
	if !ztapiLastXcloudAutoReconcileUnix.CompareAndSwap(last, now.Unix()) {
		return
	}
	client := &http.Client{
		Timeout: 15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resolved, err := ReconcileZTAPIXcloudPendingOnce(ctx, model.DB, client, now)
	if resolved > 0 {
		logger.LogInfo(ctx, fmt.Sprintf("ZTAPI Xcloud auto-reconciler resolved %d pending settlements", resolved))
	}
	if err != nil {
		logger.LogWarn(ctx, fmt.Sprintf("ZTAPI Xcloud auto-reconciler warning: %v", err))
	}
}

type xcloudTokenLogRow struct {
	ID               int64  `json:"id"`
	Type             int    `json:"type"`
	Quota            int64  `json:"quota"`
	PromptTokens     int64  `json:"prompt_tokens"`
	CompletionTokens int64  `json:"completion_tokens"`
	ModelName        string `json:"model_name"`
	RequestID        string `json:"request_id"`
	CreatedAt        int64  `json:"created_at"`
	Other            string `json:"other"`
	Group            string `json:"group"`
	ExplicitQuota    bool   `json:"-"`
	ExplicitTokens   bool   `json:"-"`
}

func (r *xcloudTokenLogRow) UnmarshalJSON(raw []byte) error {
	type alias xcloudTokenLogRow
	var parsed alias
	if err := common.Unmarshal(raw, &parsed); err != nil {
		return err
	}
	var fields struct {
		Quota      *int64 `json:"quota"`
		Prompt     *int64 `json:"prompt_tokens"`
		Completion *int64 `json:"completion_tokens"`
	}
	if err := common.Unmarshal(raw, &fields); err != nil {
		return err
	}
	*r = xcloudTokenLogRow(parsed)
	r.ExplicitQuota = fields.Quota != nil
	r.ExplicitTokens = fields.Prompt != nil && fields.Completion != nil
	return nil
}

func fetchXcloudTokenLogRows(ctx context.Context, client *http.Client, baseURL, apiKey string) ([]xcloudTokenLogRow, error) {
	if strings.TrimRight(strings.TrimSpace(baseURL), "/") != ztapiXcloudAutoReconcileOrigin || strings.TrimSpace(apiKey) == "" {
		return nil, errors.New("not an eligible Xcloud channel credential")
	}
	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, ztapiXcloudAutoReconcileOrigin+"/api/log/token", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(apiKey))
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("xcloud /api/log/token returned HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, ztapiXcloudAutoReconcileMaxBody+1))
	if err != nil || len(raw) > ztapiXcloudAutoReconcileMaxBody || common.RejectDuplicateJsonObjectMembers(bytes.NewReader(raw)) != nil {
		return nil, errors.New("invalid Xcloud token log payload")
	}
	var env struct {
		Success bool            `json:"success"`
		Data    json.RawMessage `json:"data"`
	}
	if common.Unmarshal(raw, &env) != nil || !env.Success {
		return nil, errors.New("unsuccessful Xcloud token log response")
	}
	var rows []xcloudTokenLogRow
	if common.Unmarshal(env.Data, &rows) != nil {
		var paged struct {
			Items []xcloudTokenLogRow `json:"items"`
		}
		if common.Unmarshal(env.Data, &paged) != nil {
			return nil, errors.New("unrecognized Xcloud token log items shape")
		}
		rows = paged.Items
	}
	return rows, nil
}

func isXcloudZeroChargeLogRow(r xcloudTokenLogRow) bool {
	if !r.ExplicitQuota || r.Quota != 0 {
		return false
	}
	if r.Type == ztapiXcloudLogTypeError {
		return true
	}
	if r.Type != ztapiXcloudLogTypeConsume || strings.TrimSpace(r.Other) == "" {
		return false
	}
	var other struct {
		StreamStatus struct {
			Status         string `json:"status"`
			ResponseStatus string `json:"response_status"`
		} `json:"stream_status"`
	}
	if common.UnmarshalJsonStr(r.Other, &other) != nil {
		return false
	}
	return other.StreamStatus.Status == "error" || other.StreamStatus.ResponseStatus == "failed"
}

func verifiedXcloudBilledRow(parent model.ZTAPIRequestSettlement, attempt model.ZTAPIRequestAttempt, r xcloudTokenLogRow, now time.Time) bool {
	var snapshot relaycommon.ZTAPIPublicationSnapshot
	group, known := model.ZTAPIXcloudChannelGroup20261128(attempt.ChannelID)
	return r.ID > 0 && r.Type == ztapiXcloudLogTypeConsume && r.ExplicitQuota && r.Quota > 0 && r.ExplicitTokens &&
		r.RequestID == attempt.UpstreamRequestID && r.RequestID != "" &&
		known && r.Group == group &&
		r.CreatedAt >= attempt.CreatedAt.Add(-3*time.Second).Unix() && r.CreatedAt <= now.Add(3*time.Second).Unix() &&
		common.UnmarshalJsonStr(parent.PriceSnapshotJSON, &snapshot) == nil &&
		snapshot.SourceModel != "" && r.ModelName == snapshot.SourceModel
}

func extractXcloudQuantities(parent model.ZTAPIRequestSettlement, r xcloudTokenLogRow) ([]model.ZTAPIAttemptBillingQuantity, string, bool) {
	var other struct {
		UsageSemantic         string `json:"usage_semantic"`
		CacheTokens           int64  `json:"cache_tokens"`
		CacheCreationTokens   int64  `json:"cache_creation_tokens"`
		CacheCreation5mTokens int64  `json:"claude_cache_creation_5_m_tokens"`
		CacheCreation1hTokens int64  `json:"claude_cache_creation_1_h_tokens"`
		BillingUsage          *struct {
			Semantic    string `json:"semantic"`
			ClaudeUsage *struct {
				InputTokens              int64 `json:"input_tokens"`
				OutputTokens             int64 `json:"output_tokens"`
				CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
				CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
				CacheCreation            *struct {
					Ephemeral5m int64 `json:"ephemeral_5m_input_tokens"`
					Ephemeral1h int64 `json:"ephemeral_1h_input_tokens"`
				} `json:"cache_creation"`
			} `json:"claude_usage"`
		} `json:"billing_usage"`
	}
	if strings.TrimSpace(r.Other) != "" && r.Other != "null" {
		if common.UnmarshalJsonStr(r.Other, &other) != nil {
			return nil, "", false
		}
	}
	if other.BillingUsage != nil && other.BillingUsage.ClaudeUsage != nil {
		cu := other.BillingUsage.ClaudeUsage
		w5, w1 := int64(0), int64(0)
		if cu.CacheCreation != nil {
			w5, w1 = cu.CacheCreation.Ephemeral5m, cu.CacheCreation.Ephemeral1h
		}
		if cu.InputTokens < 0 || cu.OutputTokens < 0 || cu.CacheReadInputTokens < 0 || w5 < 0 || w1 < 0 ||
			w5 > math.MaxInt64-w1 || cu.CacheCreationInputTokens != w5+w1 {
			return nil, "", false
		}
		qs := []model.ZTAPIAttemptBillingQuantity{
			{Dimension: "input_tokens", Quantity: cu.InputTokens},
			{Dimension: "output_tokens", Quantity: cu.OutputTokens},
		}
		if cu.CacheReadInputTokens > 0 {
			qs = append(qs, model.ZTAPIAttemptBillingQuantity{Dimension: "cache_read", Quantity: cu.CacheReadInputTokens})
		}
		if w5 > 0 {
			qs = append(qs, model.ZTAPIAttemptBillingQuantity{Dimension: "cache_write_5m", Quantity: w5})
		}
		if w1 > 0 {
			qs = append(qs, model.ZTAPIAttemptBillingQuantity{Dimension: "cache_write_1h", Quantity: w1})
		}
		return qs, "anthropic", true
	}
	if r.PromptTokens < 0 || r.CompletionTokens < 0 || other.CacheTokens < 0 || other.CacheCreationTokens < 0 || other.CacheCreation5mTokens < 0 || other.CacheCreation1hTokens < 0 {
		return nil, "", false
	}
	if other.CacheCreation5mTokens > math.MaxInt64-other.CacheCreation1hTokens {
		return nil, "", false
	}
	creation := other.CacheCreation5mTokens + other.CacheCreation1hTokens
	if other.CacheCreationTokens > 0 && other.CacheCreationTokens != creation {
		// A missing or inconsistent cache creation TTL split cannot be guessed.
		return nil, "", false
	}
	uncachedInput := r.PromptTokens
	semantic := other.UsageSemantic
	switch semantic {
	case "anthropic":
		// Anthropic prompt_tokens already excludes the cache buckets.
	case "openai", "":
		if semantic == "" && strings.HasPrefix(r.ModelName, "claude-") && (other.CacheTokens != 0 || creation != 0) {
			return nil, "", false
		}
		if uncachedInput < other.CacheTokens || uncachedInput-other.CacheTokens < creation {
			return nil, "", false
		}
		uncachedInput -= other.CacheTokens + creation
		semantic = "openai"
	default:
		return nil, "", false
	}
	qs := []model.ZTAPIAttemptBillingQuantity{
		{Dimension: "input_tokens", Quantity: uncachedInput},
		{Dimension: "output_tokens", Quantity: r.CompletionTokens},
	}
	if other.CacheTokens > 0 {
		qs = append(qs, model.ZTAPIAttemptBillingQuantity{Dimension: "cache_read", Quantity: other.CacheTokens})
	}
	if other.CacheCreation5mTokens > 0 {
		qs = append(qs, model.ZTAPIAttemptBillingQuantity{Dimension: "cache_write_5m", Quantity: other.CacheCreation5mTokens})
	}
	if other.CacheCreation1hTokens > 0 {
		qs = append(qs, model.ZTAPIAttemptBillingQuantity{Dimension: "cache_write_1h", Quantity: other.CacheCreation1hTokens})
	}
	_ = parent
	return qs, semantic, true
}

// ReconcileZTAPIXcloudPendingOnce reconciles pending Xcloud settlements aged >= 90s
// using read-only /api/log/token statements. Yunxin (#2) or non-Xcloud channels
// are never touched here and remain parked for next-day statement review.
func ReconcileZTAPIXcloudPendingOnce(ctx context.Context, db *gorm.DB, client *http.Client, now time.Time) (int, error) {
	if ctx == nil || db == nil || client == nil {
		return 0, errors.New("invalid auto-reconcile arguments")
	}
	const (
		reconcilePageSize   = 100
		maxXcloudEvaluated  = 100
		maxPendingScanPages = 50
	)
	minCreatedAt := now.Add(-ztapiXcloudAutoReconcileLookback)
	maxCreatedAt := now.Add(-ztapiXcloudAutoReconcileMinAge)

	type channelCred struct {
		baseURL string
		key     string
		keyHash string
	}
	channelCache := map[int]map[string]*channelCred{}
	getChannelCred := func(channelID int, credVersion string) *channelCred {
		byVer, ok := channelCache[channelID]
		if !ok {
			byVer = map[string]*channelCred{}
			if ch, err := model.GetChannelById(channelID, true); err == nil && ch != nil {
				base := strings.TrimRight(strings.TrimSpace(ch.GetBaseURL()), "/")
				if base == ztapiXcloudAutoReconcileOrigin {
					for _, rawKey := range strings.Split(ch.Key, "\n") {
						k := strings.TrimSpace(rawKey)
						if k == "" {
							continue
						}
						h := fmt.Sprintf("%x", sha256.Sum256([]byte(k)))
						byVer[h] = &channelCred{baseURL: base, key: k, keyHash: h}
					}
				}
			}
			channelCache[channelID] = byVer
		}
		return byVer[credVersion]
	}

	type statementCacheEntry struct {
		byRequestID map[string][]xcloudTokenLogRow
		oldestUnix  int64
		newestUnix  int64
		err         error
	}
	statements := map[string]*statementCacheEntry{}
	getStatement := func(cred *channelCred) *statementCacheEntry {
		if entry, ok := statements[cred.keyHash]; ok {
			return entry
		}
		rows, err := fetchXcloudTokenLogRows(ctx, client, cred.baseURL, cred.key)
		entry := &statementCacheEntry{byRequestID: map[string][]xcloudTokenLogRow{}, err: err}
		if err == nil {
			for _, r := range rows {
				reqID := strings.TrimSpace(r.RequestID)
				if reqID != "" {
					entry.byRequestID[reqID] = append(entry.byRequestID[reqID], r)
				}
				if r.CreatedAt > 0 {
					if entry.oldestUnix == 0 || r.CreatedAt < entry.oldestUnix {
						entry.oldestUnix = r.CreatedAt
					}
					if r.CreatedAt > entry.newestUnix {
						entry.newestUnix = r.CreatedAt
					}
				}
			}
		}
		statements[cred.keyHash] = entry
		return entry
	}

	resolved := 0
	xcloudEvaluated := 0
	var errs []error
	lastID := uint(0)
	for page := 0; page < maxPendingScanPages && xcloudEvaluated < maxXcloudEvaluated; page++ {
		var candidates []model.ZTAPIRequestSettlement
		if err := db.WithContext(ctx).
			Where("status = ? AND created_at <= ? AND created_at >= ? AND id > ?",
				model.ZTAPISettlementPending,
				maxCreatedAt,
				minCreatedAt,
				lastID).
			Order("id ASC").Limit(reconcilePageSize).Find(&candidates).Error; err != nil {
			return resolved, err
		}
		if len(candidates) == 0 {
			break
		}
		for _, row := range candidates {
			lastID = row.ID
			if xcloudEvaluated >= maxXcloudEvaluated {
				break
			}
			if row.MissingDimensionsJSON != model.ZTAPIMissingUpstreamBillingUnconfirmed &&
				row.MissingDimensionsJSON != `["usage_zero_unconfirmed"]` &&
				row.MissingDimensionsJSON != `["upstream_usage_missing"]` {
				continue
			}
			var attempts []model.ZTAPIRequestAttempt
			if err := db.WithContext(ctx).Where("settlement_id = ?", row.ID).Order("attempt ASC").Find(&attempts).Error; err != nil || len(attempts) == 0 || len(attempts) > 2 {
				continue
			}

			allXcloud := true
			allNoCharge := true
			var noChargeAttempts []model.ZTAPINoChargeAttempt
			var billedAttempt *model.ZTAPIRequestAttempt
			var billedRow *xcloudTokenLogRow

			for i := range attempts {
				a := &attempts[i]
				if a.SafetyOutcome || strings.TrimSpace(a.UpstreamRequestID) == "" {
					allXcloud = false
					break
				}
				cred := getChannelCred(a.ChannelID, a.CredentialVersion)
				if cred == nil {
					allXcloud = false
					break
				}
				stmt := getStatement(cred)
				if stmt.err != nil {
					allXcloud = false
					break
				}
				matches := stmt.byRequestID[a.UpstreamRequestID]
				if len(matches) > 1 {
					allXcloud = false
					break
				}
				if len(matches) == 1 {
					m := matches[0]
					if isXcloudZeroChargeLogRow(m) {
						noChargeAttempts = append(noChargeAttempts, model.ZTAPINoChargeAttempt{
							Attempt:               a.Attempt,
							ChannelID:             a.ChannelID,
							CredentialVersion:     a.CredentialVersion,
							UpstreamRequestID:     a.UpstreamRequestID,
							VerificationReference: fmt.Sprintf("xcloud:/api/log/token:id=%d:type=%d:quota=0", m.ID, m.Type),
						})
						continue
					}
					if len(attempts) == 1 && verifiedXcloudBilledRow(row, *a, m, now) {
						allNoCharge = false
						billedAttempt = a
						billedRow = &m
						continue
					}
					allXcloud = false
					break
				}
				// A missing log row is neither a zero debit nor proof of zero delivery.
				allXcloud = false
				break
			}

			if !allXcloud {
				continue
			}
			xcloudEvaluated++

			if allNoCharge && len(noChargeAttempts) == len(attempts) {
				// The legacy statement scan does not establish delivery or
				// atomically check sampled cost. Only tiered reconciliation can release.
				continue
			}

			if billedAttempt != nil && billedRow != nil {
				quantities, semantic, ok := extractXcloudQuantities(row, *billedRow)
				if !ok {
					continue
				}
				sub := model.ZTAPIAttemptBillingSubmission{
					Source:            "xcloud-auto-reconciler",
					ProofID:           fmt.Sprintf("xcloud-auto-billed:%s:%d", row.OperationID, billedRow.ID),
					RequestID:         row.RequestID,
					UserID:            row.UserID,
					Attempt:           billedAttempt.Attempt,
					ChannelID:         billedAttempt.ChannelID,
					CredentialVersion: billedAttempt.CredentialVersion,
					UpstreamRequestID: billedAttempt.UpstreamRequestID,
					UpstreamBillID:    fmt.Sprintf("xcloud-log-%d", billedRow.ID),
					Kind:              "billed",
					UsageSemantic:     semantic,
					Usage:             quantities,
					EvidenceReference: fmt.Sprintf("xcloud:/api/log/token:id=%d:quota=%d", billedRow.ID, billedRow.Quota),
				}
				priced, err := PriceZTAPIAttemptBilling(row, sub)
				if err != nil {
					continue
				}
				dimsRaw, dimsErr := common.Marshal(priced.Dimensions)
				usageRaw, usageErr := common.Marshal(map[string]any{
					"prompt_tokens":     priced.ConsumeLog.PromptTokens,
					"completion_tokens": priced.ConsumeLog.CompletionTokens,
					"total_tokens":      priced.ConsumeLog.PromptTokens + priced.ConsumeLog.CompletionTokens,
					"usage_semantic":    semantic,
					"usage_source":      "xcloud_reconciled",
				})
				if dimsErr != nil || usageErr != nil {
					continue
				}
				if _, err := model.FinalizeZTAPIPendingReconciledSettlement(
					row.OperationID,
					row.MissingDimensionsJSON,
					int64(priced.ConsumeLog.Quota),
					string(usageRaw),
					string(dimsRaw),
					model.ZTAPISettlementEvidence{
						FinalAttempt: billedAttempt.Attempt,
						ConsumeLog:   priced.ConsumeLog,
					},
				); err != nil {
					if !errors.Is(err, model.ErrZTAPISettlementPending) && !errors.Is(err, model.ErrZTAPISettlementConflict) {
						errs = append(errs, err)
					}
				} else {
					_, _ = model.ProcessPendingZTAPISettlementLogs(1)
					resolved++
				}
			}
		}
		if len(candidates) < reconcilePageSize {
			break
		}
	}
	return resolved, errors.Join(errs...)
}
