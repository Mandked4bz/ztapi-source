package model

import (
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestZTAPILegacyOrphanWriteoffKeepsLedgerAndToken(t *testing.T) {
	db, input := setupZTAPISettlement(t)
	require.NoError(t, db.AutoMigrate(&ZTAPIRequestAttempt{}, &ZTAPIPendingResolution{}))
	require.NoError(t, MigrateZTAPIXcloudSampleMargin(db))
	require.NoError(t, MigrateZTAPIAttemptBilling(db))
	admin := User{Username: "legacy-finance", Role: common.RoleFinanceUser, Status: common.UserStatusEnabled, AffCode: "legacy-finance"}
	require.NoError(t, db.Create(&admin).Error)
	row, err := BeginZTAPIRequestSettlement(input)
	require.NoError(t, err)
	cred := strings.Repeat("a", 64)
	_, err = BeginZTAPIRequestAttempt(input.OperationID, 1, cred, "/hub/v1/responses")
	require.NoError(t, err)
	require.NoError(t, RecordZTAPIRequestAttemptResponse(input.OperationID, 1, 1, 503, "legacy-receipt"))
	row, err = PendZTAPIRequestSettlement(input.OperationID, "{}", `["orphan_deleted_user_review"]`)
	require.NoError(t, err)
	proof := ZTAPINoChargeProof{Source: ZTAPILegacyOrphanWriteoffSource, ProofID: "orphan-one", VerificationReference: "approved orphan administrative close",
		Attempts: []ZTAPINoChargeAttempt{{Attempt: 1, ChannelID: 1, CredentialVersion: cred, UpstreamRequestID: "legacy-receipt", VerificationReference: "upstream 503"}}}
	_, err = ResolveZTAPIPendingNoChargeSystem(row.ID, proof)
	require.ErrorIs(t, err, ErrZTAPISupplierRefundUnauthorized)
	_, err = ResolveZTAPIPendingNoCharge(row.ID, admin.Id, proof)
	require.ErrorIs(t, err, ErrZTAPISettlementConflict)
	require.NoError(t, db.Unscoped().Delete(&User{}, row.UserID).Error)
	var token Token
	require.NoError(t, db.Unscoped().Take(&token, row.TokenID).Error)
	var before []BalanceLedger
	require.NoError(t, db.Where("request_id = ?", row.RequestID).Find(&before).Error)
	for range 2 {
		resolved, err := ResolveZTAPIPendingNoCharge(row.ID, admin.Id, proof)
		require.NoError(t, err)
		require.Equal(t, ZTAPISettlementReleased, resolved.Status)
		require.Equal(t, row.LastLedgerID, resolved.LastLedgerID)
		require.False(t, resolved.CacheSyncPending)
	}
	var saved ZTAPIPendingResolution
	require.NoError(t, db.Where("settlement_id = ?", row.ID).Take(&saved).Error)
	require.Zero(t, saved.LedgerID)
	var after []BalanceLedger
	require.NoError(t, db.Where("request_id = ?", row.RequestID).Find(&after).Error)
	require.Equal(t, before, after)
	var tokenAfter Token
	require.NoError(t, db.Unscoped().Take(&tokenAfter, row.TokenID).Error)
	require.Equal(t, token.RemainQuota, tokenAfter.RemainQuota)
}

func TestZTAPIReviewedXcloudWireChangesOnlySampleLineage(t *testing.T) {
	db, input, operator := setupXcloudNoCharge(t)
	input.PriceSnapshotJSON = `{"PricePolicy":"xcloud_token_quota_guard_v1","SourceModel":"claude-sonnet-5-5","AllowedChannelIDs":[4]}`
	// The normal live guard needs a full priced snapshot at dispatch. This
	// fixture tests the sealed pending row and the admin lineage transaction.
	input.PriceSnapshotJSON = strings.Replace(input.PriceSnapshotJSON, `"xcloud_token_quota_guard_v1"`, `"legacy"`, 1)
	row, err := BeginZTAPIRequestSettlement(input)
	require.NoError(t, err)
	attempt, err := BeginZTAPIRequestAttempt(input.OperationID, 4, sampleTestCredential, "/v1/messages")
	require.NoError(t, err)
	row, err = PendZTAPIRequestSettlement(input.OperationID, "{}", ZTAPIMissingUpstreamBillingUnconfirmed)
	require.NoError(t, err)
	frozen := strings.Replace(input.PriceSnapshotJSON, `"legacy"`, `"xcloud_token_quota_guard_v1"`, 1)
	require.NoError(t, db.Model(row).Update("price_snapshot_json", frozen).Error)
	stamp := func(tm time.Time) string {
		return strings.ReplaceAll(tm.UTC().Format("20060102150405.000"), ".", "") + "xcloud"
	}
	wrongTime := stamp(attempt.CreatedAt.Add(2 * time.Second))
	require.ErrorIs(t, BindZTAPIReviewedXcloudWire(row.ID, operator, wrongTime, noChargeSampleSHA), ErrZTAPISettlementConflict)
	wire := stamp(attempt.CreatedAt)
	require.NoError(t, BindZTAPIReviewedXcloudWire(row.ID, operator, wire, noChargeSampleSHA))
	require.NoError(t, BindZTAPIReviewedXcloudWire(row.ID, operator, wire, noChargeSampleSHA))
	sample := readXcloudNoChargeWatch(t, db, row.ID)
	require.Equal(t, wire, sample.WireID)
	require.Equal(t, "pending", sample.Status)
	require.Zero(t, sample.CashMicroU)
	var after ZTAPIRequestAttempt
	require.NoError(t, db.Where("settlement_id = ?", row.ID).Take(&after).Error)
	require.Empty(t, after.UpstreamRequestID)
	var state ZTAPIRequestSettlement
	require.NoError(t, db.Take(&state, row.ID).Error)
	require.Equal(t, ZTAPISettlementPending, state.Status)
	require.Equal(t, row.LastLedgerID, state.LastLedgerID)
}
