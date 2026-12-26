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
