package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const qianxingFixtureKey = "qianxing-transport-fixture"

func newQianxingTestDB(t *testing.T, channelID int) (*gorm.DB, *model.User, *model.Token) {
	t.Helper()
	t.Setenv("ZTAPI_UPSTREAM_MASTER_KEY", strings.Repeat("fixture", 6))
	old, oldLogs := model.DB, model.LOG_DB
	t.Cleanup(func() { model.DB, model.LOG_DB = old, oldLogs })
	db, user, token := setupServiceTokenQuotaTest(t)
	model.LOG_DB = db
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Log{}, &model.ZTAPIRequestSettlement{}, &model.ZTAPIRequestAttempt{},
		&model.ZTAPISettlementFinalizationIntent{}, &model.ZTAPISettlementLogOutbox{}, &model.ZTAPISettlementLogReceipt{},
		&model.ZTAPIPendingResolution{}))
	require.NoError(t, model.MigrateZTAPIAttemptBilling(db))
	require.NoError(t, model.MigrateZTAPIFinanceAlerts(db))
	require.NoError(t, db.Model(user).Update("quota", 100000).Error)
	require.NoError(t, db.Model(token).Update("remain_quota", 100000).Error)
	base := "https://fast.qianxing.pro"
	channel := model.Channel{Id: channelID, Type: 1, Status: 1, ZTAPIManaged: true, BaseURL: &base, Key: qianxingFixtureKey}
	require.NoError(t, db.Create(&channel).Error)
	require.Empty(t, channel.Key)
	require.NotEmpty(t, channel.ZTAPIKeyCiphertext)
	return db, user, token
}

func newQianxingPendingTestRow(t *testing.T, db *gorm.DB, user *model.User, token *model.Token, channelID int, reserve int64,
	id, wire, reason string, age time.Duration) (model.ZTAPIRequestSettlement, model.ZTAPIRequestAttempt, string) {
	t.Helper()
	source := "gpt-6.2-sol"
	if channelID == 14 {
		source = "claude-opus-5-5"
	}
	public := types.ZTAPIQianxingPublicName(source)
	snap, err := common.Marshal(relaycommon.ZTAPIPublicationSnapshot{
		PublicName: public, SourceModel: source, Version: 1, Modality: "text", PriceSourceID: 1, PriceSourceVersion: 1,
		QianxingCostSourceID: 2, AllowedChannelIDs: []int{channelID},
		BillingDimensions: []string{"input_tokens", "output_tokens", "cache_read", "cache_write_5m", "cache_write_1h"},
		SaleUSD:           map[string]string{"input_tokens": "2", "output_tokens": "4", "cache_read": "1", "cache_write_5m": "2", "cache_write_1h": "4"},
	})
	require.NoError(t, err)
	row, err := model.BeginZTAPIRequestSettlement(model.ZTAPIRequestSettlement{
		OperationID: "qianxing-op-" + id, RequestID: "qianxing-request-" + id, UserID: user.Id, TokenID: token.Id,
		PublicModel: public, TokenUnlimited: token.UnlimitedQuota, ReservedQuota: reserve, PriceSnapshotJSON: string(snap),
	})
	require.NoError(t, err)
	digest, err := model.FingerprintZTAPICredential(qianxingFixtureKey)
	require.NoError(t, err)
	a, err := model.BeginZTAPIRequestAttempt(row.OperationID, channelID, digest.String(), "/v1/chat/completions")
	require.NoError(t, err)
	require.NoError(t, model.RecordZTAPIRequestAttemptResponse(row.OperationID, a.Attempt, channelID, http.StatusOK, wire))
	_, err = model.PendZTAPIRequestSettlement(row.OperationID, "{}", reason)
	require.NoError(t, err)
	stamp := time.Now().Add(-age).UTC()
	require.NoError(t, db.Model(row).UpdateColumn("created_at", stamp).Error)
	require.NoError(t, db.Model(a).UpdateColumn("created_at", stamp).Error)
	require.NoError(t, db.Take(row, row.ID).Error)
	require.NoError(t, db.Take(a, a.ID).Error)
	return *row, *a, source
}

func qianxingFixtureReceipt(t *testing.T, a model.ZTAPIRequestAttempt, source string, id, typ, quota, p, c, cr, w5, w1 int) map[string]any {
	t.Helper()
	group, rate, semantic := qianxingStatementRoute(a.ChannelID, source)
	var other map[string]any
	require.NoError(t, common.UnmarshalJsonStr(fmt.Sprintf(`{"group_ratio":%s,"usage_semantic":%q}`, rate, semantic), &other))
	other["billing_tokens"] = map[string]int{
		"ai": 0, "ao": 0, "cc12h": 0, "img": 0, "img_cr": 0, "img_o": 0,
		"p": p, "c": c, "cr": cr, "cc": w5, "cc1h": w1, "len": p + cr + w5 + w1,
	}
	response, status := "completed", "ok"
	if typ == 5 || quota == 0 {
		response, status = "failed", "error"
	}
	other["stream_status"] = map[string]string{"response_status": response, "status": status}
	other["cache_tokens"], other["cache_creation_tokens"] = cr, w5+w1
	if w5 != 0 && w1 != 0 {
		other["billing_usage"] = map[string]any{
			"semantic": "anthropic",
			"claude_usage": map[string]any{
				"input_tokens": p, "output_tokens": c, "cache_read_input_tokens": cr, "cache_creation_input_tokens": w5 + w1,
				"cache_creation": map[string]int{"ephemeral_5m_input_tokens": w5, "ephemeral_1h_input_tokens": w1},
			},
		}
	}
	raw, err := common.Marshal(other)
	require.NoError(t, err)
	if semantic == "openai" {
		p += cr
	}
	return map[string]any{
		"id": id, "type": typ, "quota": quota, "prompt_tokens": p, "completion_tokens": c,
		"model_name": source, "request_id": a.UpstreamRequestID, "created_at": a.CreatedAt.Unix() + 3, "group": group, "other": string(raw),
	}
}

func qianxingFixtureClient(t *testing.T, rows ...map[string]any) (*http.Client, *int) {
	t.Helper()
	calls := 0
	raw, err := common.Marshal(map[string]any{"success": true, "data": map[string]any{"items": rows}})
	require.NoError(t, err)
	return &http.Client{Transport: healthWorkerTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		require.Equal(t, http.MethodGet, req.Method)
		require.Equal(t, ztapiQianxingLogURL, req.URL.String())
		require.Equal(t, "Bearer "+qianxingFixtureKey, req.Header.Get("Authorization"))
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
	})}, &calls
}

func TestZTAPIQianxingReconcileBilledAndZero(t *testing.T) {
	for _, tc := range []struct {
		name                        string
		channel, p, c, cr, w5, w1   int
		supplierType, supplierQuota int
		charge                      int64
	}{
		{"GPT", 13, 18, 4, 0, 0, 0, 2, 100, 26},
		{"GPT cache read", 13, 10, 4, 8, 0, 0, 2, 100, 22},
		{"Claude 22333", 14, 10632, 130, 0, 0, 0, 2, 31590, 10892},
		{"Claude split cache", 14, 16, 4, 6, 4397, 11938, 2, 205858, 28300},
		{"zero error", 14, 0, 0, 0, 0, 0, 5, 0, 0},
		{"zero failed stream", 13, 0, 0, 0, 0, 0, 2, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, user, token := newQianxingTestDB(t, tc.channel)
			const hold = 40000
			row, a, source := newQianxingPendingTestRow(t, db, user, token, tc.channel, hold, "original", "matched-wire",
				`["upstream_usage_missing","usage_incomplete"]`, 3*time.Minute)
			unmatched, _, _ := newQianxingPendingTestRow(t, db, user, token, tc.channel, hold, "other", "missing-wire",
				`["usage_incomplete"]`, 4*time.Minute)
			client, calls := qianxingFixtureClient(t, qianxingFixtureReceipt(t, a, source, 1, tc.supplierType, tc.supplierQuota,
				tc.p, tc.c, tc.cr, tc.w5, tc.w1))
			now := time.Now()
			n, err := ReconcileZTAPIQianxingPendingOnce(context.Background(), db, client, now)
			require.NoError(t, err)
			require.Equal(t, 1, n)
			require.Equal(t, 1, *calls, "one statement per credential per cycle")
			require.NoError(t, db.Take(&row, row.ID).Error)
			require.NoError(t, db.Take(&unmatched, unmatched.ID).Error)
			require.Equal(t, model.ZTAPISettlementPending, unmatched.Status)
			require.False(t, row.CacheSyncPending)
			require.EqualValues(t, tc.charge, row.ChargedQuota)
			require.NoError(t, db.Take(user, user.Id).Error)
			require.EqualValues(t, 100000-hold-tc.charge, user.Quota)
			require.EqualValues(t, tc.charge, user.UsedQuota)
			var ledger model.BalanceLedger
			require.NoError(t, db.Where("user_id = ?", user.Id).Order("id DESC").Take(&ledger).Error)
			require.EqualValues(t, user.Quota, ledger.BalanceAfter)
			require.EqualValues(t, hold-tc.charge, ledger.Delta)
			var review model.ZTAPIAttemptBillingReview
			require.NoError(t, db.Where("settlement_id = ?", row.ID).Take(&review).Error)
			if tc.charge > 0 {
				require.Equal(t, model.ZTAPISettlementSettled, row.Status)
				require.Equal(t, "verified_billed", review.Status)
				require.Positive(t, review.ChargeID)
				var log model.Log
				require.NoError(t, db.Where("request_id = ? AND type = ?", row.RequestID, model.LogTypeConsume).Take(&log).Error)
				require.EqualValues(t, tc.charge, log.Quota)
			} else {
				require.Equal(t, model.ZTAPISettlementReleased, row.Status)
				require.Equal(t, "verified_nocharge", review.Status)
				var record model.ZTAPIPendingResolution
				require.NoError(t, db.Where("settlement_id = ?", row.ID).Take(&record).Error)
				require.Contains(t, record.ProofJSON, model.ZTAPIQianxingZeroChargeSource)
			}
			n, err = ReconcileZTAPIQianxingPendingOnce(context.Background(), db, client, now)
			require.NoError(t, err)
			require.Zero(t, n, "replay cannot post a second financial event")
		})
	}
}

func TestZTAPIQianxingReconcileLeavesAmbiguityPending(t *testing.T) {
	for _, name := range []string{
		"not on page", "unpriced cc12h", "over hold", "cross-settlement wire", "duplicate supplier rows",
		"missing explicit quota", "safety outcome", "wrong multiplier", "retry intent", "duplicate embedded key",
		"recent", "expired", "wrong credential", "ambiguous Claude TTL", "cross-settlement zero proof",
	} {
		t.Run(name, func(t *testing.T) {
			channel, age := 13, 3*time.Minute
			switch name {
			case "recent":
				age = 45 * time.Second
			case "expired":
				age = 49 * time.Hour
			case "ambiguous Claude TTL":
				channel = 14
			}
			db, user, token := newQianxingTestDB(t, channel)
			reason := `["usage_incomplete"]`
			if name == "retry intent" {
				reason = `["usage_incomplete","settlement_retry_required"]`
			}
			reserve := int64(100)
			if name == "over hold" {
				reserve = 10
			}
			row, a, source := newQianxingPendingTestRow(t, db, user, token, channel, reserve, "target", "shared-wire", reason, age)
			r := qianxingFixtureReceipt(t, a, source, 1, 2, 100, 18, 4, 0, 0, 0)
			rows := []map[string]any{r}
			switch name {
			case "not on page":
				rows = nil
			case "unpriced cc12h":
				r["other"] = strings.Replace(r["other"].(string), `"cc12h":0`, `"cc12h":5`, 1)
			case "cross-settlement wire":
				newQianxingPendingTestRow(t, db, user, token, 13, 50, "conflict", "shared-wire", reason, 2*time.Minute)
			case "cross-settlement zero proof":
				newQianxingPendingTestRow(t, db, user, token, 13, 50, "conflict", "shared-wire", reason, 2*time.Minute)
				rows[0] = qianxingFixtureReceipt(t, a, source, 1, 5, 0, 0, 0, 0, 0, 0)
			case "duplicate supplier rows":
				rows = append(rows, qianxingFixtureReceipt(t, a, source, 2, 5, 0, 0, 0, 0, 0, 0))
			case "missing explicit quota":
				rows[0] = qianxingFixtureReceipt(t, a, source, 1, 5, 0, 0, 0, 0, 0, 0)
				delete(rows[0], "quota")
			case "safety outcome":
				require.NoError(t, model.MarkZTAPIRequestSafetyOutcome(row.OperationID))
				rows[0] = qianxingFixtureReceipt(t, a, source, 1, 5, 0, 0, 0, 0, 0, 0)
			case "wrong multiplier":
				r["other"] = strings.Replace(r["other"].(string), `"group_ratio":0.2`, `"group_ratio":0.25`, 1)
			case "duplicate embedded key":
				r["other"] = strings.Replace(r["other"].(string), `"cc12h":0`, `"cc12h":5,"cc12h":0`, 1)
			case "wrong credential":
				require.NoError(t, db.Model(&a).Update("credential_version", strings.Repeat("a", 64)).Error)
			case "ambiguous Claude TTL":
				rows[0] = qianxingFixtureReceipt(t, a, source, 1, 2, 100, 18, 4, 2, 3, 4)
				var altered map[string]any
				require.NoError(t, common.UnmarshalJsonStr(rows[0]["other"].(string), &altered))
				delete(altered, "billing_usage")
				raw, err := common.Marshal(altered)
				require.NoError(t, err)
				rows[0]["other"] = string(raw)
			}
			client, calls := qianxingFixtureClient(t, rows...)
			n, err := ReconcileZTAPIQianxingPendingOnce(context.Background(), db, client, time.Now())
			require.NoError(t, err)
			require.Zero(t, n)
			require.NoError(t, db.Take(&row, row.ID).Error)
			require.Equal(t, model.ZTAPISettlementPending, row.Status)
			require.Zero(t, row.ChargedQuota)
			switch name {
			case "safety outcome", "recent", "expired", "wrong credential", "retry intent":
				require.Zero(t, *calls)
			}
		})
	}
}

func TestZTAPIQianxingStatementNeverFollowsRedirectOrReadsMalformedJSON(t *testing.T) {
	for _, tc := range []struct {
		name, raw string
		status    int
	}{
		{"redirect", "", http.StatusTemporaryRedirect},
		{"duplicate quota", `{"success":true,"data":[{"id":1,"quota":1,"quota":0}]}`, http.StatusOK},
		{"oversize", strings.Repeat(" ", ztapiQianxingMaxStatementBody+1), http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &http.Client{Transport: healthWorkerTransport(func(r *http.Request) (*http.Response, error) {
				require.Equal(t, ztapiQianxingLogURL, r.URL.String())
				return &http.Response{StatusCode: tc.status, Header: http.Header{"Location": []string{"https://example.invalid/"}},
					Body: io.NopCloser(strings.NewReader(tc.raw))}, nil
			})}
			_, err := fetchQianxingStatement(context.Background(), client, qianxingFixtureKey)
			require.Error(t, err)
			require.NotContains(t, err.Error(), qianxingFixtureKey)
		})
	}
}
func TestZTAPIClaude56SpontaneousSearch(t *testing.T) {
	for _, kind := range []string{"valid", "custom_tools_41", "real_28747", "no_proof", "bad_tool_metering", "multiple", "low_margin", "wrong_price", "wrong_quota", "wrong_expr", "wrong_count", "zero", "wrong_usage", "duplicate"} {
		t.Run(kind, func(t *testing.T) {
			db, u, token := newQianxingTestDB(t, 14)
			r, a, source := newQianxingPendingTestRow(t, db, u, token, 14, 10000, "search", "wire-search", `["web_search"]`, 3*time.Minute)
			require.NoError(t, db.Model(&a).UpdateColumn("protocol", "/v1/messages").Error)
			var snap relaycommon.ZTAPIPublicationSnapshot
			require.NoError(t, common.UnmarshalJsonStr(r.PriceSnapshotJSON, &snap))
			snap.SaleUSD["output_tokens"] = "15.6"
			if kind == "real_28747" {
				source = "claude-sonnet-4-6"
				snap.SaleUSD["output_tokens"] = "11.7"
				snap.SaleUSD["input_tokens"] = "2.34"
				snap.SourceModel = source
				snap.PublicName = types.ZTAPIQianxingPublicName(source)
				r.PublicModel = snap.PublicName
				require.NoError(t, db.Model(&r).UpdateColumn("public_model", r.PublicModel).Error)
			}
			if kind == "low_margin" {
				snap.SaleUSD["output_tokens"] = "4"
			}
			raw := `{"input_tokens":343,"output_tokens":1046}`
			meter := map[string]any{"version": 1, "outbound_body_bytes": 100, "qianxing_no_tools_wire_sha256": strings.Repeat("a", 64), "qianxing_server_search_calls": 1, "usage_observations": 1, "raw_numeric_usage": json.RawMessage(raw), "raw_numeric_usage_sha256": fmt.Sprintf("%x", sha256.Sum256([]byte(raw)))}
			if kind == "no_proof" {
				delete(meter, "qianxing_no_tools_wire_sha256")
			}
			if kind == "custom_tools_41" {
				meter["tool_count"] = 41
				meter["tool_definition_json_bytes"] = 23973
				meter["tools_missing_from_entry_estimate"] = true
			}
			if kind == "bad_tool_metering" {
				meter["tool_count"] = 1
				meter["tool_definition_json_bytes"] = 0
			}
			d := []map[string]any{{"dimension": "input_tokens", "quantity": 343, "unit": "token", "quote_state": "quoted"}, {"dimension": "output_tokens", "quantity": 1046, "unit": "token", "quote_state": "quoted"}, {"dimension": "web_search", "quantity": 1, "unit": "call", "quote_state": "missing"}}
			if kind == "wrong_usage" {
				d[0]["quantity"] = 344
			}
			usage := common.MapToJsonStr(map[string]any{"ztapi_metering_evidence": meter, "ztapi_billing_dimension_evidence": map[string]any{"version": 1, "managed": true, "pending": true, "usage_semantic": "anthropic", "missing_dimensions": []string{"web_search"}, "dimensions": d}})
			price, err := common.Marshal(snap)
			require.NoError(t, err)
			require.NoError(t, db.Model(&r).UpdateColumns(map[string]any{"usage_json": usage, "price_snapshot_json": string(price)}).Error)
			receipt := qianxingFixtureReceipt(t, a, source, 464, 2, 22604, 343, 1046, 0, 0, 0)
			var other map[string]any
			require.NoError(t, common.UnmarshalJsonStr(receipt["other"].(string), &other))
			other["expr_b64"] = "dGllcigiYmFzZSIsIHAgKiA0ICsgYyAqIDIwICsgY3IgKiAwLjIgKyBjYyAqIDUgKyBjYzFoICogOCk="
			if kind == "real_28747" {
				receipt["quota"] = 18703
				other["expr_b64"] = "dGllcigiYmFzZSIsIHAgKiAzICsgYyAqIDE1ICsgY3IgKiAwLjMgKyBjYyAqIDMuNzUgKyBjYzFoICogNik="
			}
			other["user_group_ratio"] = -1
			other["billing_mode"] = "tiered_expr"
			other["matched_tier"] = "base"
			other["request_path"] = "/v1/messages"
			tool := map[string]any{"name": "web_search", "price": 10, "count": 1}
			other["tool_surcharges"] = []any{tool}
			switch kind {
			case "multiple":
				other["tool_surcharges"] = []any{tool, tool}
			case "wrong_price":
				tool["price"] = 11
			case "wrong_quota":
				receipt["quota"] = 22605
			case "wrong_expr":
				other["expr_b64"] = "bad"
			case "wrong_count":
				tool["count"] = 2
			case "zero":
				receipt["type"], receipt["quota"] = 5, 0
			}
			receipt["other"] = common.MapToJsonStr(other)
			rows := []map[string]any{receipt}
			if kind == "duplicate" {
				rows = append(rows, receipt)
			}
			client, _ := qianxingFixtureClient(t, rows...)
			count, err := ReconcileZTAPIQianxingPendingOnce(context.Background(), db, client, time.Now())
			require.NoError(t, err)
			require.NoError(t, db.Take(&r, r.ID).Error)
			if kind != "valid" && kind != "custom_tools_41" && kind != "real_28747" {
				require.Zero(t, count)
				require.Equal(t, model.ZTAPISettlementPending, r.Status)
				return
			}
			require.Equal(t, 1, count)
			require.Equal(t, model.ZTAPISettlementSettled, r.Status)
			require.Contains(t, r.UsageJSON, model.ZTAPIUnsolicitedSearch)
			require.NotContains(t, r.ChargeDimensionsJSON, "web_search")
			require.NoError(t, db.First(&u, u.Id).Error)
			var ledger model.BalanceLedger
			require.NoError(t, db.Where("user_id=?", u.Id).Last(&ledger).Error)
			require.EqualValues(t, u.Quota, ledger.BalanceAfter)
		})
	}
}

func TestZTAPIQianxingCodexGroupLineageAllowlist(t *testing.T) {
	for _, tc := range []struct {
		name     string
		channel  int
		group    string
		ratio    string
		resolved int
	}{
		{"ch13 current codex-stable", 13, "codex-\u7a33\u5b9a", "0.2", 1},
		{"ch13 legacy codex-stable-free-fast", 13, "codex-\u7a33\u5b9a-\u514d\u8d39fast\u6a21\u5f0f", "0.2", 1},
		{"ch13 rejects codex-discount", 13, "codex-\u7279\u4ef7", "0.2", 0},
		{"ch13 rejects default group", 13, "default", "0.2", 0},
		{"ch13 rejects auto group", 13, "auto", "0.2", 0},
		{"ch13 rejects empty group", 13, "", "0.2", 0},
		{"ch13 rejects claude-max group", 13, "claude-max", "0.2", 0},
		{"ch13 rejects trailing whitespace group", 13, "codex-\u7a33\u5b9a ", "0.2", 0},
		{"ch13 rejects public 0.25 multiplier", 13, "codex-\u7a33\u5b9a", "0.25", 0},
		{"ch14 rejects codex-stable group", 14, "codex-\u7a33\u5b9a", "1.4", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, user, token := newQianxingTestDB(t, tc.channel)
			row, a, source := newQianxingPendingTestRow(t, db, user, token, tc.channel, 40000, "grp", "wire-grp",
				`["usage_zero_unconfirmed"]`, 3*time.Minute)
			receipt := qianxingFixtureReceipt(t, a, source, 91, 2, 100, 18, 4, 0, 0, 0)
			receipt["group"] = tc.group
			if tc.ratio != "" {
				expectedRatio := "0.2"
				if tc.channel == 14 {
					expectedRatio = "1.4"
				}
				receipt["other"] = strings.Replace(receipt["other"].(string), `"group_ratio":`+expectedRatio, `"group_ratio":`+tc.ratio, 1)
			}
			client, _ := qianxingFixtureClient(t, receipt)
			n, err := ReconcileZTAPIQianxingPendingOnce(context.Background(), db, client, time.Now())
			require.NoError(t, err)
			require.Equal(t, tc.resolved, n)
			require.NoError(t, db.Take(&row, row.ID).Error)
			if tc.resolved == 1 {
				require.Equal(t, model.ZTAPISettlementSettled, row.Status)
				require.EqualValues(t, 26, row.ChargedQuota)
			} else {
				require.Equal(t, model.ZTAPISettlementPending, row.Status)
				require.Zero(t, row.ChargedQuota)
			}
		})
	}
}

func TestZTAPIQianxingTenProductionOrders20270101ExactPricingAndClosure(t *testing.T) {
	const frozenProdSnapshot = `{"PricePolicy":"reduction_15_12_20261107","PublicationID":137,"Version":7,"PublicName":"zt-gpt-6.1-sol","SourceModel":"gpt-6.1-sol","Modality":"text","PriceSourceID":1875,"qianxing_cost_source_id":1980,"PriceSourceVersion":2,"sale_multiplier":"1.0000000000","BillingDimensions":["cache_read","cache_write","input_tokens","output_tokens"],"SaleUSD":{"cache_read":"0.0702000000","cache_write":"1.7531000000","input_tokens":"1.4025000000","output_tokens":"5.2593000000"},"TokenPriceRulesJSON":"[{\"conditions\":[\"输入长度≤272K\"],\"sale\":{\"cache_read\":\"0.0351000000\",\"cache_write\":\"0.8766000000\",\"input_tokens\":\"0.7013000000\",\"output_tokens\":\"3.5062000000\"},\"retail_basis_id\":1404},{\"conditions\":[\"输入长度\\u003e272K\"],\"sale\":{\"cache_read\":\"0.0702000000\",\"cache_write\":\"1.7531000000\",\"input_tokens\":\"1.4025000000\",\"output_tokens\":\"5.2593000000\"},\"retail_basis_id\":1404}]","MediaPriceContractJSON":"","ImageSaleContractJSON":"","AllowedGroups":["default"],"AllowedChannelIDs":[13],"vision_inline_input_channel_ids":[13],"AuthorizedGroup":"default","InputPricePerMillion":1.4025,"OutputPricePerMillion":5.2593,"CacheReadRatio":0.05,"CacheCreationRatio":1.25,"CacheCreation5mRatio":1.25,"CacheCreation1hRatio":2,"ImageRatio":1,"AudioRatio":1,"AudioCompletionRatio":1}`
	require.Equal(t, "7437b3b66e88490ff42cb63425e37b8d2312b9cafed040dc244a20c92bfbf7f0",
		fmt.Sprintf("%x", sha256.Sum256([]byte(frozenProdSnapshot))))

	orders := []struct {
		id                            int
		reqID, opID, wire             string
		reserved, expectedChg, expectRel int64
		p, cr, c, supQuota            int
		completed                     bool
	}{
		{35432, "3c9e4e96-8e4b-4746-ab5d-97ff251f0c8d", "cc60c89e9f9d47678c7caaad96573e47", "202701010940559438819328268d9d6Wz2JlDQV", 44157, 27554, 16603, 78581, 0, 0, 15716, false},
		{35435, "913d2f03-499a-4322-bfbc-ac14a992800e", "86cb437b982f40309e75c82452379791", "202701010942157951439718268d9d6XHdrVAQ6", 44328, 27562, 16766, 78603, 0, 0, 15721, false},
		{35442, "4b4ff3de-b15c-4f07-a1e4-0fab63ba874a", "30b1b423d41547ab81e3c28da2dc1844", "202701010944014393068608268d9d6ycRtnIsp", 45251, 27954, 17297, 79406, 0, 63, 15944, false},
		{35454, "21457dc7-be22-491a-ab9e-eec35c3cd70b", "250a9c1779fd44b192ae94169dca4d00", "202701010947544807543608268d9d6x4KOnNYN", 49760, 8864, 40896, 13998, 91532, 1340, 5970, true},
		{35461, "4dbcceb0-5495-4cd7-9d34-466f9ac85297", "e310c628cd3b4a79bc7ed6ce7cf0354b", "202701010949482517120678268d9d6jyppeqLn", 50653, 31809, 18844, 90714, 0, 0, 18143, false},
		{35464, "e253420f-8ac8-443e-954f-d48c96d9c008", "3c9cf9122bbe4871adb75e9ae9cd6db6", "202701010950410085646188268d9d6JD7CJC7P", 50774, 31817, 18957, 90737, 0, 0, 18147, false},
		{35475, "58c9be54-464c-44d4-b0fe-d8eb2ca04df9", "79cf512a753c460a8bcd8c2d8e14ca9b", "202701010954584972337488268d9d65HoKX10n", 53236, 33627, 19609, 95900, 0, 0, 19180, false},
		{35487, "5f58d519-4e66-4cd7-928b-59528c6102b2", "5422d666a417484e9d0dae6fadce7e42", "202701010959452265092258268d9d6Sd4Hi3p9", 58984, 36792, 22192, 104925, 0, 0, 20985, false},
		{35490, "b83e204b-685a-460e-84d0-72dbe5147de4", "5da51d5dd0d24a059007dfcc779e9c0c", "202701011000370879427488268d9d6l3m7JFdi", 59231, 36807, 22424, 104969, 0, 0, 20994, false},
		{35511, "cc79627e-1041-4b22-b714-9e1fef3aecd5", "d7e9f00291c84e07aab9d0add9de9882", "202701011009165005461738268d9d621iaHeo3", 64221, 40150, 24071, 114501, 0, 0, 22900, false},
	}

	t.Run("auto_reconcile_codex_stable_10_orders", func(t *testing.T) {
		db, user, token := newQianxingTestDB(t, 13)
		const initialQuota = int64(2000000)
		require.NoError(t, db.Model(user).Update("quota", initialQuota).Error)
		require.NoError(t, db.Model(token).Updates(map[string]any{"unlimited_quota": true, "remain_quota": initialQuota}).Error)
		token.UnlimitedQuota = true
		digest, err := model.FingerprintZTAPICredential(qianxingFixtureKey)
		require.NoError(t, err)

		var rowIDs []uint
		var receipts []map[string]any
		stamp := time.Now().Add(-10 * time.Minute).UTC()
		for i, o := range orders {
			row, err := model.BeginZTAPIRequestSettlement(model.ZTAPIRequestSettlement{
				OperationID: o.opID, RequestID: o.reqID, UserID: user.Id, TokenID: token.Id,
				PublicModel: "zt-gpt-6.1-sol", TokenUnlimited: true, ReservedQuota: o.reserved, PriceSnapshotJSON: frozenProdSnapshot,
			})
			require.NoError(t, err)
			a, err := model.BeginZTAPIRequestAttempt(row.OperationID, 13, digest.String(), "/v1/responses")
			require.NoError(t, err)
			require.NoError(t, model.RecordZTAPIRequestAttemptResponse(row.OperationID, a.Attempt, 13, http.StatusOK, o.wire))
			_, err = model.PendZTAPIRequestSettlement(row.OperationID, "{}", `["usage_zero_unconfirmed"]`)
			require.NoError(t, err)
			require.NoError(t, db.Model(row).UpdateColumn("created_at", stamp).Error)
			require.NoError(t, db.Model(a).UpdateColumn("created_at", stamp).Error)
			require.NoError(t, db.Take(a, a.ID).Error)
			rowIDs = append(rowIDs, row.ID)

			rec := qianxingFixtureReceipt(t, *a, "gpt-6.1-sol", 1000+i, 2, o.supQuota, o.p, o.c, o.cr, 0, 0)
			rec["group"] = "codex-\u7a33\u5b9a"
			if !o.completed {
				var other map[string]any
				require.NoError(t, common.UnmarshalJsonStr(rec["other"].(string), &other))
				other["stream_status"] = map[string]string{"status": "error", "response_status": "in_progress"}
				rec["other"] = common.MapToJsonStr(other)
			}
			receipts = append(receipts, rec)
		}

		client, _ := qianxingFixtureClient(t, receipts...)
		resolved, err := ReconcileZTAPIQianxingPendingOnce(context.Background(), db, client, time.Now())
		require.NoError(t, err)
		require.Equal(t, 10, resolved)

		var totalCharged, totalReleased int64
		for i, o := range orders {
			var settled model.ZTAPIRequestSettlement
			require.NoError(t, db.Take(&settled, rowIDs[i]).Error)
			require.Equal(t, model.ZTAPISettlementSettled, settled.Status)
			require.EqualValues(t, o.expectedChg, settled.ChargedQuota)
			released := o.reserved - settled.ChargedQuota
			require.EqualValues(t, o.expectRel, released)
			totalCharged += settled.ChargedQuota
			totalReleased += released
		}
		require.EqualValues(t, 302936, totalCharged)
		require.EqualValues(t, 217659, totalReleased)
		require.NoError(t, db.Take(user, user.Id).Error)
		require.EqualValues(t, initialQuota-302936, user.Quota)
	})

	t.Run("covers_future_35559_profile_short_and_long_272k_tiers_and_zero_receipt", func(t *testing.T) {
		for _, tc := range []struct {
			name        string
			typ, supQ   int
			p, cr, c    int
			tier        string
			expectedChg int64
			wantStatus  string
		}{
			{"short_tier_lte_272k", 2, 45000, 125000, 100000, 0, "\u6807\u51c6", 45586, model.ZTAPISettlementSettled},
			{"long_tier_gt_272k", 2, 128000, 200000, 100000, 50, "\u957f\u4e0a\u4e0b\u6587", 143891, model.ZTAPISettlementSettled},
			{"zero_charge_aborted_stream", 2, 0, 0, 0, 0, "\u6807\u51c6", 0, model.ZTAPISettlementReleased},
		} {
			t.Run(tc.name, func(t *testing.T) {
				db, user, token := newQianxingTestDB(t, 13)
				const hold35559 = int64(693014)
				const initialQuota = int64(2000000)
				require.NoError(t, db.Model(user).Update("quota", initialQuota).Error)
				require.NoError(t, db.Model(token).Updates(map[string]any{"unlimited_quota": true, "remain_quota": initialQuota}).Error)
				digest, err := model.FingerprintZTAPICredential(qianxingFixtureKey)
				require.NoError(t, err)
				stamp := time.Now().Add(-5 * time.Minute).UTC()

				row, err := model.BeginZTAPIRequestSettlement(model.ZTAPIRequestSettlement{
					OperationID: "op-35559-" + tc.name, RequestID: "req-35559-" + tc.name, UserID: user.Id, TokenID: token.Id,
					PublicModel: "zt-gpt-6.1-sol", TokenUnlimited: true, ReservedQuota: hold35559, PriceSnapshotJSON: frozenProdSnapshot,
				})
				require.NoError(t, err)
				a, err := model.BeginZTAPIRequestAttempt(row.OperationID, 13, digest.String(), "/v1/responses")
				require.NoError(t, err)
				require.NoError(t, model.RecordZTAPIRequestAttemptResponse(row.OperationID, a.Attempt, 13, http.StatusOK, "202701011042298701183198268d9d6Yv6y4oaV"))
				_, err = model.PendZTAPIRequestSettlement(row.OperationID, "{}", `["usage_zero_unconfirmed"]`)
				require.NoError(t, err)
				require.NoError(t, db.Model(row).UpdateColumn("created_at", stamp).Error)
				require.NoError(t, db.Model(a).UpdateColumn("created_at", stamp).Error)
				require.NoError(t, db.Take(a, a.ID).Error)

				rec := qianxingFixtureReceipt(t, *a, "gpt-6.1-sol", 2059, tc.typ, tc.supQ, tc.p, tc.c, tc.cr, 0, 0)
				rec["group"] = "codex-\u7a33\u5b9a"
				var other map[string]any
				require.NoError(t, common.UnmarshalJsonStr(rec["other"].(string), &other))
				other["matched_tier"] = tc.tier
				other["request_path"] = "/v1/responses"
				other["stream_status"] = map[string]string{"status": "error", "response_status": "failed"}
				rec["other"] = common.MapToJsonStr(other)

				client, _ := qianxingFixtureClient(t, rec)
				n, err := ReconcileZTAPIQianxingPendingOnce(context.Background(), db, client, time.Now())
				require.NoError(t, err)
				require.Equal(t, 1, n)
				require.NoError(t, db.Take(row, row.ID).Error)
				require.Equal(t, tc.wantStatus, row.Status)
				require.EqualValues(t, tc.expectedChg, row.ChargedQuota)
				require.NoError(t, db.Take(user, user.Id).Error)
				require.EqualValues(t, initialQuota-tc.expectedChg, user.Quota)
			})
		}
	})

	t.Run("audited_import_dryrun_and_attempt_billing_approval_10_orders", func(t *testing.T) {
		db, user, token := newQianxingTestDB(t, 13)
		require.NoError(t, model.MigrateZTAPISupplierReconciliation(db))
		const initialQuota = int64(2000000)
		require.NoError(t, db.Model(user).Update("quota", initialQuota).Error)
		require.NoError(t, db.Model(token).Updates(map[string]any{"unlimited_quota": true, "remain_quota": initialQuota}).Error)
		admin := model.User{Username: "finance_root", Password: "hashedpassword123", AffCode: "FINROOT1", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
		require.NoError(t, db.Create(&admin).Error)
		digest, err := model.FingerprintZTAPICredential(qianxingFixtureKey)
		require.NoError(t, err)

		var rowIDs []uint
		var records []model.ZTAPISupplierLedgerRecord
		billableTrue := true
		nowUnix := time.Now().Add(-5 * time.Minute).Unix()
		for _, o := range orders {
			row, err := model.BeginZTAPIRequestSettlement(model.ZTAPIRequestSettlement{
				OperationID: o.opID, RequestID: o.reqID, UserID: user.Id, TokenID: token.Id,
				PublicModel: "zt-gpt-6.1-sol", TokenUnlimited: true, ReservedQuota: o.reserved, PriceSnapshotJSON: frozenProdSnapshot,
			})
			require.NoError(t, err)
			a, err := model.BeginZTAPIRequestAttempt(row.OperationID, 13, digest.String(), "/v1/responses")
			require.NoError(t, err)
			require.NoError(t, model.RecordZTAPIRequestAttemptResponse(row.OperationID, a.Attempt, 13, http.StatusOK, o.wire))
			_, err = model.PendZTAPIRequestSettlement(row.OperationID, "{}", `["usage_zero_unconfirmed"]`)
			require.NoError(t, err)
			rowIDs = append(rowIDs, row.ID)

			var usage []model.ZTAPIAttemptBillingQuantity
			if o.cr > 0 {
				usage = append(usage, model.ZTAPIAttemptBillingQuantity{Dimension: "cache_read", Quantity: int64(o.cr)})
			}
			if o.p > 0 {
				usage = append(usage, model.ZTAPIAttemptBillingQuantity{Dimension: "input_tokens", Quantity: int64(o.p)})
			}
			if o.c > 0 {
				usage = append(usage, model.ZTAPIAttemptBillingQuantity{Dimension: "output_tokens", Quantity: int64(o.c)})
			}
			dimsRaw, err := common.Marshal(model.ZTAPISupplierLedgerDimensions{UsageSemantic: "openai", Usage: usage})
			require.NoError(t, err)
			evHash := fmt.Sprintf("%x", sha256.Sum256([]byte("qx:"+o.wire)))
			records = append(records, model.ZTAPISupplierLedgerRecord{
				SupplierRecordID: "qx-log-" + o.wire, RequestID: o.wire, CredentialRef: digest.String(),
				ProviderModel: "gpt-6.1-sol", ResourceType: "responses_stream", OccurredAt: nowUnix,
				Billable: &billableTrue, DimensionsJSON: string(dimsRaw), DebitAmount: "0.01", Currency: "CNY", RawEvidenceHash: evHash,
			})
		}

		contentBytes, err := common.Marshal(records)
		require.NoError(t, err)
		checksum := fmt.Sprintf("%x", sha256.Sum256(contentBytes))

		// 1. Official DryRun preview: 10/10 matched, 0 DB proofs created, 0 wallet mutation
		preview, err := ImportZTAPISupplierReconciliation(context.Background(), admin.Id, ZTAPISupplierReconciliationRequest{
			Supplier: "qianxing_ch13_statement_20270101", IdempotencyKey: "qx-ch13-10orders",
			FileChecksum: checksum, Format: "json", Content: string(contentBytes), DryRun: true,
		})
		require.NoError(t, err)
		require.Equal(t, 10, preview.Matched)
		require.Zero(t, preview.Unmatched)
		var proofCount int64
		require.NoError(t, db.Model(&model.ZTAPIAttemptBillingProof{}).Count(&proofCount).Error)
		require.Zero(t, proofCount)

		// 2. Official Apply + Approve: 10/10 proofs created, approved, settled, exact receivable & hold release
		applied, err := ImportZTAPISupplierReconciliation(context.Background(), admin.Id, ZTAPISupplierReconciliationRequest{
			Supplier: "qianxing_ch13_statement_20270101", IdempotencyKey: "qx-ch13-10orders",
			FileChecksum: checksum, Format: "json", Content: string(contentBytes), DryRun: false,
		})
		require.NoError(t, err)
		require.Equal(t, 10, applied.Matched)
		require.Len(t, applied.Actions, 10)
		for _, act := range applied.Actions {
			require.Equal(t, "submitted", act.Status)
			require.Positive(t, act.BillingProofID)
			require.NoError(t, model.ApproveZTAPIAttemptBilling(act.BillingProofID, admin.Id, "manager-verified-ch13-codex-stable", PriceZTAPIAttemptBilling))
			require.NoError(t, model.ProcessZTAPIAttemptBilling(act.BillingProofID, EnqueueZTAPIAttemptBillingLogTx))
		}

		for i, o := range orders {
			var settled model.ZTAPIRequestSettlement
			require.NoError(t, db.Take(&settled, rowIDs[i]).Error)
			require.Equal(t, model.ZTAPISettlementSettled, settled.Status)
			require.EqualValues(t, o.expectedChg, settled.ChargedQuota)
			var review model.ZTAPIAttemptBillingReview
			require.NoError(t, db.Where("settlement_id = ?", settled.ID).Take(&review).Error)
			require.Equal(t, "verified_billed", review.Status)
		}
		require.NoError(t, db.Take(user, user.Id).Error)
		require.EqualValues(t, initialQuota-302936, user.Quota)
		var lastLedger model.BalanceLedger
		require.NoError(t, db.Where("user_id = ?", user.Id).Order("id DESC").Take(&lastLedger).Error)
		require.EqualValues(t, user.Quota, lastLedger.BalanceAfter)
	})
}
