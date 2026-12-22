package model

import (
	"context"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const collectedSonnetExpr = `tier("long_context", p * 2 + c * 2 + cr * 0.1 + cc * 2.5 + cc1h * 4)`

func collectedLog(t *testing.T, bill XcloudSampleDebit, now time.Time) map[string]any {
	t.Helper()
	return map[string]any{"id": 7, "type": 2, "quota": bill.CashMicroU, "created_at": now.Unix(), "model_name": bill.SourceModel, "group": bill.Group, "request_id": bill.UpstreamRequestID, "prompt_tokens": 613, "completion_tokens": 1, "content": "PRIVATE_FIXTURE", "other": map[string]any{"usage_semantic": "anthropic", "billing_mode": "tiered_expr", "billing_source": "wallet", "billing_unit": "token", "matched_tier": "long_context", "expr_b64": base64.StdEncoding.EncodeToString([]byte(collectedSonnetExpr)), "group_ratio": 1, "user_group_ratio": -1, "cache_tokens": 0, "cache_creation_tokens": 0, "cache_creation_ratio": 0, "cache_ratio": 0, "completion_ratio": 0, "model_ratio": 0, "model_price": 0, "claude": true, "stream_status": map[string]any{"status": "error", "end_reason": "client_disconnected"}}}
}

func collectedParsed(t *testing.T, raw map[string]any, bill XcloudSampleDebit) (*XcloudCollectedUsage, bool) {
	t.Helper()
	b, err := common.Marshal(raw)
	require.NoError(t, err)
	return ParseXcloudCollectedUsage(b, bill)
}

func TestXcloudCollectedUsageExactSupplierExpression(t *testing.T) {
	bill := XcloudSampleDebit{BillID: "bill", UpstreamRequestID: "wire", SourceModel: "claude-sonnet-5-5", Group: "claude-max", CashMicroU: 614}
	for _, tc := range []struct {
		name   string
		mutate func(map[string]any)
		want   bool
	}{
		{"actual disconnect statement", func(map[string]any) {}, true},
		{"reused display row id", func(m map[string]any) { m["id"] = 999 }, true},
		{"no prompt counter", func(m map[string]any) { delete(m, "prompt_tokens") }, false},
		{"missing explicit cache", func(m map[string]any) { delete(m["other"].(map[string]any), "cache_tokens") }, false},
		{"missing creation TTL", func(m map[string]any) { m["other"].(map[string]any)["cache_creation_tokens"] = 5 }, false},
		{"unknown nonzero cache", func(m map[string]any) { m["other"].(map[string]any)["cache_creation_12h_tokens"] = 1 }, false},
		{"price calculation mismatch", func(m map[string]any) { m["completion_tokens"] = 2 }, false},
		{"supplier group mismatch", func(m map[string]any) { m["group"] = "gpt-plus" }, false},
		{"ambiguous request id", func(m map[string]any) { m["other"].(map[string]any)["request_id"] = "other" }, false},
		{"unknown top-level usage", func(m map[string]any) { m["audio_tokens"] = 1 }, false},
		{"extension zero", func(m map[string]any) { m["other"].(map[string]any)["cache_creation_12h_tokens"] = 0 }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := collectedLog(t, bill, time.Now())
			tc.mutate(r)
			u, ok := collectedParsed(t, r, bill)
			require.Equal(t, tc.want, ok)
			if ok {
				require.EqualValues(t, 613, u.Input)
				require.EqualValues(t, 1, u.Output)
				encoded, _ := common.Marshal(u)
				require.NotContains(t, string(encoded), "PRIVATE_FIXTURE")
			}
		})
	}
	// All five buckets are mutually exclusive, and the actual expression
	// charges 10 + 2 + 1 + 5 + 8 = 26 before the 0.5 quota conversion.
	bill.CashMicroU = 13
	r := collectedLog(t, bill, time.Now())
	r["prompt_tokens"], r["completion_tokens"] = 5, 1
	o := r["other"].(map[string]any)
	o["cache_tokens"], o["cache_creation_tokens"], o["claude_cache_creation_5_m_tokens"], o["claude_cache_creation_1_h_tokens"] = 10, 4, 2, 2
	u, ok := collectedParsed(t, r, bill)
	require.True(t, ok)
	require.Len(t, u.quantities(), 5)
}

func collectedTestPricer(row ZTAPIRequestSettlement, sub ZTAPIAttemptBillingSubmission) (ZTAPIAttemptBillingPriced, error) {
	if !strings.Contains(row.PriceSnapshotJSON, `"unit_quota":"1"`) {
		return ZTAPIAttemptBillingPriced{}, ErrZTAPIAttemptBillingInvalid
	}
	log := Log{Type: LogTypeConsume, UserId: row.UserID, TokenId: row.TokenID, RequestId: row.RequestID, ModelName: row.PublicModel, ChannelId: sub.ChannelID, CreatedAt: row.CreatedAt.Unix()}
	var dims []ZTAPISupplierRefundDimension
	for _, q := range sub.Usage {
		dims = append(dims, ZTAPISupplierRefundDimension{Dimension: q.Dimension, Units: strconv.FormatInt(q.Quantity, 10), UnitQuota: "1", ChargedQuota: q.Quantity})
		log.Quota += int(q.Quantity)
		if q.Dimension == "output_tokens" {
			log.CompletionTokens += int(q.Quantity)
		} else {
			log.PromptTokens += int(q.Quantity)
		}
	}
	return ZTAPIAttemptBillingPriced{Dimensions: dims, ConsumeLog: log}, nil
}

// Invoked both by a SQLite unit test and the mandatory real-MySQL financial
// integration suite. Record only independent supplier costs in the collector.
func testCollectedXcloudLifecycle(t *testing.T) {
	require.NoError(t, DB.AutoMigrate(&ZTAPIHealthRequest{}, &AdminFundingTag{}, &ZTAPISupplierRefundCharge{}, &ZTAPIFinanceAlertOutbox{}, &ZTAPIMediaTask{}))
	var channel Channel
	if err := DB.First(&channel, 4).Error; err != nil {
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		require.NoError(t, DB.Create(&Channel{Id: 4, Name: "collected-sample-4", Type: 1, Status: 1}).Error)
		t.Cleanup(func() { _ = DB.Delete(&Channel{}, 4).Error })
	}
	for _, scenario := range []string{"settled", "messages_wire_recovered", "messages_wire_conflict", "messages_wire_duplicate", "missing", "ambiguous", "conflict", "over_hold", "duplicate_wire"} {
		t.Run(scenario, func(t *testing.T) {
			f := newCommercialMySQLFixture(t, DB, 1000)
			f.input.PublicModel = "zt-claude-sonnet-5.5"
			f.input.PriceSnapshotJSON = `{"SourceModel":"claude-sonnet-5-5","PublicName":"zt-claude-sonnet-5.5","AllowedChannelIDs":[4],"unit_quota":"1"}`
			f.input.ReservedQuota = 900
			if scenario == "over_hold" {
				f.input.ReservedQuota = 500
			}
			cred := ztapiSupplierRefundHash(f.input.OperationID)
			wire := "wire-" + f.input.RequestID
			bill := XcloudSampleDebit{CredentialSHA256: cred, BillID: ztapiSupplierRefundHash("xcloud/token-debit/v1\x00" + cred + "\x00" + wire), UpstreamRequestID: wire, SourceModel: "claude-sonnet-5-5", Group: "claude-max", CashMicroU: 614, EvidenceSHA256: ztapiSupplierRefundHash(wire)}
			require.NoError(t, DB.Create(&xcloudSampleRoute{SourceModel: bill.SourceModel, ChannelID: 4, CredentialSHA256: cred, ObservedAt: time.Now().Unix()}).Error)
			row, err := BeginZTAPIRequestSettlement(f.input)
			require.NoError(t, err)
			t.Cleanup(func() {
				for _, table := range []string{"ztapi_xcloud_collected_usage_receipts", "ztapi_xcloud_sample_bills", "ztapi_xcloud_sample_wire_claims", "ztapi_xcloud_sample_requests"} {
					_ = DB.Exec("DELETE FROM "+table+" WHERE settlement_id = ?", row.ID).Error
				}
				_ = DB.Where("source_model = ? AND channel_id = ?", bill.SourceModel, 4).Delete(&xcloudSampleRoute{}).Error
				_ = DB.Where("source_kind = 'settlement' AND source_record_id = ?", row.ID).Delete(&ZTAPIFinanceAlertOutbox{}).Error
				_ = DB.Where("source_settlement_id = ?", row.ID).Delete(&ZTAPIFinanceAlertOutbox{}).Error
			})
			_, err = BeginZTAPIRequestAttempt(row.OperationID, 4, cred, "/v1/messages")
			require.NoError(t, err)
			attemptWire := wire
			if strings.HasPrefix(scenario, "messages_wire_") {
				attemptWire = ""
			}
			require.NoError(t, RecordZTAPIRequestAttemptResponse(row.OperationID, 1, 4, 200, attemptWire))
			require.NoError(t, RecordXcloudSampleWireID(DB, row.ID, 4, cred, wire))
			row, err = PendZTAPIRequestSettlement(row.OperationID, `{"ztapi_metering_evidence":{"version":1,"downstream_write_state":"disconnected","downstream_bytes_written":1067,"usage_observations":0,"needs_supplier_statement":true}}`, ZTAPIMissingUpstreamBillingUnconfirmed)
			require.NoError(t, err)
			start := row.UpdatedAt
			now := start.Add(30 * time.Second)
			_, err = QueuePendingZTAPIFinanceAlerts(context.Background(), DB, now, 100)
			require.NoError(t, err)
			var alert ZTAPIFinanceAlertOutbox
			require.NoError(t, DB.Where("source_kind = 'settlement' AND source_record_id = ?", row.ID).Take(&alert).Error)
			if attemptWire != "" {
				require.Equal(t, start.Add(4*time.Minute).Unix(), alert.NextAttemptAt)
				claimed, err := ClaimZTAPIFinanceAlerts(context.Background(), DB, start.Add(3*time.Minute), 10, 60)
				require.NoError(t, err)
				for _, job := range claimed {
					require.NotEqual(t, alert.ID, job.ID)
				}
			}
			if scenario != "missing" {
				log := collectedLog(t, bill, now)
				if scenario == "ambiguous" {
					log["other"].(map[string]any)["cache_creation_tokens"] = 4
				}
				u, ok := collectedParsed(t, log, bill)
				require.Equal(t, scenario != "ambiguous", ok)
				require.NoError(t, RecordXcloudSampleDebitWithUsage(DB, bill, u))
				require.NoError(t, RecordXcloudSampleDebitWithUsage(DB, bill, u))
				if scenario == "conflict" || scenario == "messages_wire_conflict" {
					require.NoError(t, RecordXcloudSampleDebitWithUsage(DB, bill, nil))
				}
			}
			if scenario == "duplicate_wire" || scenario == "messages_wire_duplicate" {
				a := ZTAPIRequestAttempt{SettlementID: row.ID + 100000000, Attempt: 1, UpstreamRequestID: wire, ChannelID: 4, CredentialVersion: cred}
				require.NoError(t, DB.Create(&a).Error)
				t.Cleanup(func() { _ = DB.Delete(&a).Error })
			}
			if scenario == "settled" || scenario == "messages_wire_recovered" {
				before := row.ReservedQuota
				resolved, err := FinalizeZTAPICollectedXcloudBilling(context.Background(), row.ID, bill.BillID, now, collectedTestPricer)
				require.NoError(t, err)
				require.EqualValues(t, 614, resolved.ChargedQuota)
				require.Equal(t, ZTAPISettlementSettled, resolved.Status)
				var bound ZTAPIRequestAttempt
				require.NoError(t, DB.Where("settlement_id = ? AND attempt = 1", row.ID).Take(&bound).Error)
				require.Equal(t, wire, bound.UpstreamRequestID)
				require.False(t, resolved.CacheSyncPending)
				assertZTAPISettlementBalances(t, DB, *resolved, 386, 386)
				var l BalanceLedger
				require.NoError(t, DB.Take(&l, resolved.LastLedgerID).Error)
				require.EqualValues(t, before-614, l.Delta)
				require.EqualValues(t, 386, l.BalanceAfter)
				var sample xcloudSampleRequest
				require.NoError(t, DB.Take(&sample, row.ID).Error)
				require.Equal(t, "pass", sample.Status)
				require.EqualValues(t, 614, sample.CashMicroU)
				var review ZTAPIAttemptBillingReview
				require.NoError(t, DB.Where("settlement_id = ?", row.ID).Take(&review).Error)
				require.Equal(t, "verified_billed", review.Status)
				require.NotZero(t, review.AppliedProofID)
				var proof ZTAPIAttemptBillingProof
				require.NoError(t, DB.Take(&proof, review.AppliedProofID).Error)
				require.Equal(t, xcloudCollectedAutoSource, proof.Source)
				require.Contains(t, proof.SubmissionJSON, bill.EvidenceSHA256)
				require.Contains(t, proof.SubmissionJSON, bill.BillID)
				_, err = FinalizeZTAPICollectedXcloudBilling(context.Background(), row.ID, bill.BillID, now, collectedTestPricer)
				require.ErrorIs(t, err, ErrZTAPISettlementPending)
			} else {
				_, err = FinalizeZTAPICollectedXcloudBilling(context.Background(), row.ID, bill.BillID, now, collectedTestPricer)
				require.Error(t, err)
				var saved ZTAPIRequestSettlement
				require.NoError(t, DB.Take(&saved, row.ID).Error)
				require.Equal(t, ZTAPISettlementPending, saved.Status)
				assertZTAPISettlementBalances(t, DB, saved, 1000-int(row.ReservedQuota), 1000-int(row.ReservedQuota))
			}
			claimed, err := ClaimZTAPIFinanceAlerts(context.Background(), DB, start.Add(4*time.Minute+time.Second), 10, 60)
			require.NoError(t, err)
			require.NoError(t, DB.Take(&alert, alert.ID).Error)
			if scenario == "settled" || scenario == "messages_wire_recovered" {
				require.Equal(t, "cancelled", alert.Status)
				require.Equal(t, "alert_source_resolved", alert.LastReason)
			} else {
				found := false
				for _, job := range claimed {
					if job.ID == alert.ID || (job.SourceKind == "attempt_review" && job.SourceSettlementID == row.ID) {
						found = true
					}
				}
				require.True(t, found, fmt.Sprintf("overdue alert not claimed: %s", scenario))
			}
		})
	}
}

func TestXcloudCollectedUsageLifecycleSQLite(t *testing.T) {
	db, _ := setupZTAPISettlement(t)
	require.NoError(t, db.AutoMigrate(&Channel{}, &ZTAPIRequestAttempt{}, &ZTAPIPendingResolution{}, &ZTAPISettlementLogOutbox{}, &ZTAPISettlementLogReceipt{}, &Log{}))
	require.NoError(t, MigrateZTAPIAttemptBilling(db))
	require.NoError(t, MigrateZTAPIXcloudSampleMargin(db))
	testCollectedXcloudLifecycle(t)
}
