package model

import (
	"errors"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// The production writer is WB. Seed its sealed envelope only in the fixture;
// never let a Main writer mint a private receipt.
func TestZTAPIPrivateWBIntent(t *testing.T) {
	db, row, ev := setupZTAPISettlementEvidence(t)
	require.NoError(t, db.Exec("ALTER TABLE ztapi_request_settlements ADD COLUMN workbench_task_id varchar(36)").Error)
	require.NoError(t, db.Exec("UPDATE ztapi_request_settlements SET workbench_task_id=? WHERE id=?", "synthetic-wb", row.ID).Error)
	require.NoError(t, db.Model(&Token{}).Where("id=?", row.TokenID).UpdateColumn("workbench_only", true).Error)
	ev.PrivateUpstreamRequestID = true
	raw, err := common.Marshal(ev)
	require.NoError(t, err)
	dims, err := normalizeZTAPIChargeDimensions(settlementReplayDimensions, 100, 0)
	require.NoError(t, err)
	in := ZTAPISettlementFinalizationIntent{OperationID: row.OperationID, RequestID: row.RequestID, ActualQuota: 100, UsageJSON: settlementReplayUsage, ChargeDimensionsJSON: dims, EvidenceJSON: string(raw), CreatedAt: 1700000000}
	in.PayloadSHA256 = ztapiSettlementIntentDigest(&in)
	require.NoError(t, db.Create(&in).Error)
	_, err = PendZTAPIRequestSettlement(row.OperationID, in.UsageJSON, `["settlement_retry_required"]`)
	require.NoError(t, err)
	require.NoError(t, db.First(&row, row.ID).Error)
	testPrivateWBRejections(t, db, row)
	require.NoError(t, RetryZTAPISettlementFinalizations(10))
	var original ZTAPISettlementLogOutbox
	require.NoError(t, db.Where("operation_id=?", row.OperationID).Take(&original).Error)
	require.False(t, strings.Contains(original.PayloadJSON, "wire-final"))
	testPrivateWBNoop(t, db, row)
	assertZTAPISettlementReplayUnchanged(t, db, row, original)
}

// Also run against a real WB-created intent in the isolated MySQL harness.
// Roll each mutation back so all cases start from exactly the same hold.
func testPrivateWBRejections(t *testing.T, db *gorm.DB, row ZTAPIRequestSettlement) {
	t.Helper()
	in, ev, err := loadZTAPISettlementFinalizationIntentTx(db, &row)
	require.NoError(t, err)
	require.True(t, ev.PrivateUpstreamRequestID && ev.ConsumeLog.UpstreamRequestId == "")
	var a ZTAPIRequestAttempt
	require.NoError(t, db.Where("settlement_id=? AND attempt=?", row.ID, ev.FinalAttempt).Take(&a).Error)
	require.True(t, a.UpstreamRequestID != "")
	// Compare all monetary side effects, including the token and the log queue.
	fingerprint := func(t *testing.T) string {
		var u User
		var k Token
		var r ZTAPIRequestSettlement
		require.NoError(t, DB.Unscoped().First(&u, row.UserID).Error)
		require.NoError(t, DB.Unscoped().First(&k, row.TokenID).Error)
		require.NoError(t, DB.First(&r, row.ID).Error)
		v := []any{u.Quota, u.UsedQuota, u.RequestCount, k.RemainQuota, k.UsedQuota, r.Status, r.ChargedQuota, r.ReservedQuota, r.LastLedgerID}
		for _, m := range []any{&BalanceLedger{}, &ZTAPISupplierRefundCharge{}, &ZTAPISettlementLogOutbox{}, &ZTAPISettlementFinalizationIntent{}} {
			var n int64
			require.NoError(t, DB.Model(m).Count(&n).Error)
			v = append(v, n)
		}
		data, err := common.Marshal(v)
		require.NoError(t, err)
		return string(data)
	}
	names := []string{"digest", "no_task", "regular_token", "empty_attempt_id", "nonempty_log_id", "other_request", "wrong_attempt", "wrong_channel", "wrong_user", "wrong_token", "wrong_model", "wrong_quota", "main_save", "main_direct", "main_supplied", "conflicting_flag", "diagnostic_leak"}
	if db.Dialector.Name() == "sqlite" {
		names = append(names, "oversize_id")
	}
	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			tx := db.Begin()
			require.NoError(t, tx.Error)
			original := DB
			DB = tx
			defer func() { DB = original; require.NoError(t, tx.Rollback().Error) }()
			before := fingerprint(t)
			chk := *in
			bad := ev
			want := ErrZTAPISettlementConflict
			var got error
			switch name {
			case "main_save":
				want = ErrZTAPISettlementInvalid
				got = saveZTAPISettlementFinalizationIntent(row.OperationID, in.ActualQuota, in.UsageJSON, in.ChargeDimensionsJSON, bad)
			case "main_direct":
				want = ErrZTAPISettlementInvalid
				_, got = FinalizeZTAPIPendingReconciledSettlement(row.OperationID, row.MissingDimensionsJSON, in.ActualQuota, in.UsageJSON, in.ChargeDimensionsJSON, bad)
			case "main_supplied":
				want = ErrZTAPISettlementInvalid
				_, got = FinalizeZTAPIRequestSettlementWithEvidence(row.OperationID, in.ActualQuota, in.UsageJSON, in.ChargeDimensionsJSON, bad)
			case "conflicting_flag":
				bad.PrivateUpstreamRequestID = false
				got = saveZTAPISettlementFinalizationIntent(row.OperationID, in.ActualQuota, in.UsageJSON, in.ChargeDimensionsJSON, bad)
			default:
				switch name {
				case "no_task":
					require.NoError(t, tx.Exec("UPDATE ztapi_request_settlements SET workbench_task_id='' WHERE id=?", row.ID).Error)
				case "regular_token":
					require.NoError(t, tx.Model(&Token{}).Where("id=?", row.TokenID).UpdateColumn("workbench_only", false).Error)
				case "empty_attempt_id", "oversize_id":
					id := ""
					if name == "oversize_id" {
						id = strings.Repeat("x", 201)
					}
					require.NoError(t, tx.Model(&ZTAPIRequestAttempt{}).Where("id=?", a.ID).UpdateColumn("upstream_request_id", id).Error)
				case "nonempty_log_id":
					bad.ConsumeLog.UpstreamRequestId = a.UpstreamRequestID
				case "other_request":
					chk.RequestID = "different-request"
					bad.ConsumeLog.RequestId = chk.RequestID
				case "wrong_attempt":
					bad.FinalAttempt = 3 - bad.FinalAttempt
				case "wrong_channel":
					bad.ConsumeLog.ChannelId++
				case "wrong_user":
					bad.ConsumeLog.UserId++
				case "wrong_token":
					bad.ConsumeLog.TokenId++
				case "wrong_model":
					bad.ConsumeLog.ModelName += "x"
				case "wrong_quota":
					bad.ConsumeLog.Quota++
				case "diagnostic_leak":
					bad.ConsumeLog.TokenName = a.UpstreamRequestID
					want = ErrZTAPISettlementLogConflict
				}
				raw, err := common.Marshal(bad)
				require.NoError(t, err)
				chk.EvidenceJSON = string(raw)
				if name == "digest" {
					chk.EvidenceJSON += " "
				} else {
					chk.PayloadSHA256 = ztapiSettlementIntentDigest(&chk)
				}
				require.NoError(t, tx.Save(&chk).Error)
				_, got = finalizeZTAPIRequestSettlement(row.OperationID, 0, "{}", "[]", nil, true)
			}
			require.True(t, errors.Is(got, want), "unexpected private settlement decision: %v", got)
			require.False(t, strings.Contains(got.Error(), a.UpstreamRequestID))
			require.Equal(t, before, fingerprint(t))
			var left ZTAPISettlementFinalizationIntent
			require.NoError(t, tx.Where("operation_id=?", row.OperationID).Take(&left).Error)
			require.Zero(t, left.CompletedAt)
		})
	}
}

func testPrivateWBNoop(t *testing.T, db *gorm.DB, row ZTAPIRequestSettlement) {
	t.Helper()
	in, ev, err := loadZTAPISettlementFinalizationIntentTx(db, &row)
	require.NoError(t, err)
	require.Positive(t, in.CompletedAt)
	for i := 0; i < 3; i++ {
		after, err := finalizeZTAPIRequestSettlement(row.OperationID, 0, "{}", "[]", nil, true)
		require.NoError(t, err)
		require.Equal(t, in.ActualQuota, after.ChargedQuota)
	}
	ev.PrivateUpstreamRequestID = false
	_, err = FinalizeZTAPIRequestSettlementWithEvidence(row.OperationID, in.ActualQuota, in.UsageJSON, in.ChargeDimensionsJSON, ev)
	require.ErrorIs(t, err, ErrZTAPISettlementConflict)
	_, err = FinalizeZTAPIRequestSettlement(row.OperationID, in.ActualQuota+1, in.UsageJSON, in.ChargeDimensionsJSON)
	require.ErrorIs(t, err, ErrZTAPISettlementConflict)
	var after ZTAPISettlementFinalizationIntent
	require.NoError(t, db.Where("operation_id=?", row.OperationID).Take(&after).Error)
	require.True(t, after == *in, "immutable intent or completion changed")
}
