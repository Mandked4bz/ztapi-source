package model

import (
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const noChargeSampleSource = "claude-sonnet-5-5"
const noChargeSampleChannel = 4
const noChargeSampleWire = "order-502-review"
const noChargeSampleSHA = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

func setupXcloudNoCharge(t *testing.T) (*gorm.DB, ZTAPIRequestSettlement, int) {
	t.Helper()
	db, input := sampledFixture(t)
	require.NoError(t, db.AutoMigrate(&ZTAPIPendingResolution{}))
	op := User{Username: "xcloud-finance", Role: common.RoleFinanceUser, Status: common.UserStatusEnabled, AffCode: "xcloud-finance"}
	require.NoError(t, db.Create(&op).Error)
	input.PublicModel = "zt-claude-sonnet-5.5"
	input.PriceSnapshotJSON = `{"SourceModel":"claude-sonnet-5-5","AllowedChannelIDs":[4]}`
	require.NoError(t, pollSample(db, noChargeSampleSource, noChargeSampleChannel, time.Now()))
	return db, input, op.Id
}

func pendXcloudNoCharge(t *testing.T, input ZTAPIRequestSettlement) uint {
	t.Helper()
	row, err := BeginZTAPIRequestSettlement(input)
	require.NoError(t, err)
	_, err = BeginZTAPIRequestAttempt(input.OperationID, noChargeSampleChannel, sampleTestCredential, "/v1/messages")
	require.NoError(t, err)
	require.NoError(t, RecordZTAPIRequestAttemptResponse(input.OperationID, 1, noChargeSampleChannel, 502, ""))
	_, err = PendZTAPIRequestSettlement(input.OperationID, "{}", `["upstream_billing_unconfirmed"]`)
	require.NoError(t, err)
	return row.ID
}

func xcloudNoChargeTestProof(proofID, wire, sha string) ZTAPINoChargeProof {
	ref := "xcloud:" + wire + ":sha256:" + sha
	return ZTAPINoChargeProof{Source: "xcloud_owner_reviewed_no_charge", ProofID: proofID, VerificationReference: ref,
		Attempts: []ZTAPINoChargeAttempt{{Attempt: 1, ChannelID: 4, CredentialVersion: sampleTestCredential, VerificationReference: ref}}}
}

func readXcloudNoChargeWatch(t *testing.T, db *gorm.DB, id uint) xcloudSampleRequest {
	t.Helper()
	var sample xcloudSampleRequest
	require.NoError(t, db.Take(&sample, id).Error)
	return sample
}

func TestXcloudSampleManualBoundZeroReleaseIsAtomic(t *testing.T) {
	db, input, operator := setupXcloudNoCharge(t)
	id := pendXcloudNoCharge(t, input)
	require.NoError(t, RecordXcloudSampleWireID(db, id, noChargeSampleChannel, sampleTestCredential, noChargeSampleWire))
	proof := xcloudNoChargeTestProof("reviewed-atomic-release", noChargeSampleWire, noChargeSampleSHA)
	row, err := ResolveZTAPIPendingNoCharge(id, operator, proof)
	require.NoError(t, err)
	require.Equal(t, ZTAPISettlementReleased, row.Status)
	assertZTAPISettlementBalances(t, db, *row, 1000, 1000)
	require.Equal(t, "no_charge", readXcloudNoChargeWatch(t, db, id).Status)
	require.NoError(t, db.Model(&xcloudSampleRequest{}).Where("settlement_id = ?", id).Update("created_at", time.Now().Add(-time.Hour)).Error)
	require.NoError(t, XcloudSampleRouteReady(db, noChargeSampleSource, noChargeSampleChannel))
	var audit xcloudSampleNoChargeReview
	require.NoError(t, db.Take(&audit, id).Error)
	require.NotZero(t, audit.ResolutionID)
	require.Equal(t, noChargeSampleSHA, audit.EvidenceSHA256)
}

func TestXcloudSampleManualBoundRejectsDigestAlreadyUsedByBill(t *testing.T) {
	db, input, operator := setupXcloudNoCharge(t)
	id := pendXcloudNoCharge(t, input)
	require.NoError(t, RecordXcloudSampleWireID(db, id, noChargeSampleChannel, sampleTestCredential, noChargeSampleWire))
	require.NoError(t, db.Create(&xcloudSampleBill{SettlementID: id + 1, XcloudSampleDebit: XcloudSampleDebit{
		BillID: "other", CredentialSHA256: sampleTestCredential, UpstreamRequestID: "different-wire",
		SourceModel: noChargeSampleSource, Group: "claude-max", CashMicroU: 42, EvidenceSHA256: noChargeSampleSHA,
	}}).Error)
	_, err := ResolveZTAPIPendingNoCharge(id, operator, xcloudNoChargeTestProof("reject-reused", noChargeSampleWire, noChargeSampleSHA))
	require.ErrorIs(t, err, ErrZTAPISettlementConflict)
	var row ZTAPIRequestSettlement
	require.NoError(t, db.Take(&row, id).Error)
	require.Equal(t, ZTAPISettlementPending, row.Status)
	assertZTAPISettlementBalances(t, db, row, 800, 800)
}

func TestXcloudSampleReviewedNoChargePreservesHistoryAndTripsLateDebit(t *testing.T) {
	db, input, operator := setupXcloudNoCharge(t)
	id := pendXcloudNoCharge(t, input)
	_, err := ReconcileZTAPIXcloudSampleNoCharge(id, operator, noChargeSampleWire, noChargeSampleSHA)
	require.ErrorIs(t, err, ErrZTAPISettlementConflict)
	resolved, err := ResolveZTAPIPendingNoCharge(id, operator, xcloudNoChargeTestProof("manual-502", noChargeSampleWire, noChargeSampleSHA))
	require.NoError(t, err)
	var ledgerBefore, ledgerAfter []BalanceLedger
	require.NoError(t, db.Order("id").Find(&ledgerBefore).Error)
	var before, after ZTAPIRequestAttempt
	require.NoError(t, db.Where("settlement_id = ?", id).Take(&before).Error)
	require.Empty(t, before.UpstreamRequestID)
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	require.NoError(t, db.Model(&xcloudSampleRequest{}).Where("settlement_id = ?", id).Update("created_at", old).Error)
	var routeBefore, routeAfter xcloudSampleRoute
	require.NoError(t, db.Take(&routeBefore).Error)
	require.ErrorIs(t, XcloudSampleRouteReady(db, noChargeSampleSource, 4), ErrXcloudSampleRouteUnavailable)
	for i := 0; i < 2; i++ {
		resolutionID, err := ReconcileZTAPIXcloudSampleNoCharge(id, operator, noChargeSampleWire, noChargeSampleSHA)
		require.NoError(t, err)
		require.NotZero(t, resolutionID)
	}
	var reviewed xcloudSampleNoChargeReview
	require.NoError(t, db.Take(&reviewed, id).Error)
	require.Equal(t, operator, reviewed.OperatorID)
	require.Equal(t, noChargeSampleSHA, reviewed.EvidenceSHA256)
	require.False(t, reviewed.CreatedAt.IsZero())
	watch := readXcloudNoChargeWatch(t, db, id)
	require.Equal(t, "no_charge", watch.Status)
	require.Equal(t, noChargeSampleWire, watch.WireID)
	require.Zero(t, watch.BillCount)
	match, err := XcloudSampleIsReviewedNoCharge(db, noChargeSampleSource, 4, sampleTestCredential, noChargeSampleWire)
	require.NoError(t, err)
	require.True(t, match)
	require.NoError(t, db.Take(&routeAfter).Error)
	require.Equal(t, routeBefore, routeAfter)
	require.NoError(t, XcloudSampleRouteReady(db, noChargeSampleSource, 4))
	require.NoError(t, db.Where("settlement_id = ?", id).Take(&after).Error)
	require.Equal(t, before, after)
	require.NoError(t, db.Order("id").Find(&ledgerAfter).Error)
	require.Equal(t, ledgerBefore, ledgerAfter)
	var settlement ZTAPIRequestSettlement
	require.NoError(t, db.Take(&settlement, id).Error)
	require.Equal(t, resolved.UpdatedAt.UTC(), settlement.UpdatedAt.UTC())
	require.Equal(t, resolved.LastLedgerID, settlement.LastLedgerID)
	assertZTAPISettlementBalances(t, db, *resolved, 1000, 1000)

	require.NoError(t, RecordXcloudSampleDebit(db, XcloudSampleDebit{BillID: "late-real-debit", CredentialSHA256: sampleTestCredential,
		SourceModel: noChargeSampleSource, Group: "claude-max", UpstreamRequestID: noChargeSampleWire, CashMicroU: 1, EvidenceSHA256: strings.Repeat("c", 64)}))
	require.Equal(t, "below_floor", readXcloudNoChargeWatch(t, db, id).Status)
	match, err = XcloudSampleIsReviewedNoCharge(db, noChargeSampleSource, 4, sampleTestCredential, noChargeSampleWire)
	require.NoError(t, err)
	require.False(t, match)
	require.ErrorIs(t, XcloudSampleRouteReady(db, noChargeSampleSource, 4), ErrXcloudSampleRouteUnavailable)
	_, err = ReconcileZTAPIXcloudSampleNoCharge(id, operator, noChargeSampleWire, noChargeSampleSHA)
	require.ErrorIs(t, err, ErrZTAPISettlementConflict)
	require.Equal(t, "below_floor", readXcloudNoChargeWatch(t, db, id).Status)
	var preserved xcloudSampleNoChargeReview
	require.NoError(t, db.Take(&preserved, id).Error)
	require.Equal(t, reviewed, preserved)
}

func TestXcloudSampleReviewedNoChargeFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name  string
		proof func(*ZTAPINoChargeProof)
		alter func(*testing.T, *gorm.DB, uint)
	}{
		{name: "unbound ID and digest", proof: func(p *ZTAPINoChargeProof) {
			p.VerificationReference = "mentioned " + p.VerificationReference
		}},
		{name: "wrong source", proof: func(p *ZTAPINoChargeProof) { p.Source = "other-supplier" }},
		{name: "unbound attempt", proof: func(p *ZTAPINoChargeProof) { p.Attempts[0].VerificationReference = "generic" }},
		{name: "charged settlement", alter: func(t *testing.T, db *gorm.DB, id uint) {
			require.NoError(t, db.Model(&ZTAPIRequestSettlement{}).Where("id = ?", id).Update("charged_quota", 1).Error)
		}},
		{name: "refunded settlement", alter: func(t *testing.T, db *gorm.DB, id uint) {
			require.NoError(t, db.Model(&ZTAPIRequestSettlement{}).Where("id = ?", id).Update("refunded_quota", 1).Error)
		}},
		{name: "not released", alter: func(t *testing.T, db *gorm.DB, id uint) {
			require.NoError(t, db.Model(&ZTAPIRequestSettlement{}).Where("id = ?", id).Update("status", ZTAPISettlementSettled).Error)
		}},
		{name: "undispatched settlement", alter: func(t *testing.T, db *gorm.DB, id uint) {
			require.NoError(t, db.Model(&ZTAPIRequestSettlement{}).Where("id = ?", id).Update("dispatched", false).Error)
		}},
		{name: "unbound route snapshot", alter: func(t *testing.T, db *gorm.DB, id uint) {
			require.NoError(t, db.Model(&ZTAPIRequestSettlement{}).Where("id = ?", id).Update("price_snapshot_json", `{"SourceModel":"claude-sonnet-5-5","AllowedChannelIDs":[4,7]}`).Error)
		}},
		{name: "credential mismatch", alter: func(t *testing.T, db *gorm.DB, id uint) {
			require.NoError(t, db.Model(&xcloudSampleRequest{}).Where("settlement_id = ?", id).Update("credential_sha256", strings.Repeat("e", 64)).Error)
		}},
		{name: "wrong ledger anchor", alter: func(t *testing.T, db *gorm.DB, id uint) {
			require.NoError(t, db.Model(&ZTAPIRequestSettlement{}).Where("id = ?", id).Update("last_ledger_id", 1).Error)
		}},
		{name: "missing ledger", alter: func(t *testing.T, db *gorm.DB, id uint) {
			require.NoError(t, db.Exec("DELETE FROM balance_ledgers WHERE source_type = ?", BalanceLedgerSourceBillingRefund).Error)
		}},
		{name: "extra dispatched attempt", alter: func(t *testing.T, db *gorm.DB, id uint) {
			require.NoError(t, db.Create(&ZTAPIRequestAttempt{SettlementID: id, Attempt: 2, ChannelID: 2, CredentialVersion: sampleTestCredential, Protocol: "/v1/messages"}).Error)
		}},
		{name: "positive supplier bill not reflected in counters", alter: func(t *testing.T, db *gorm.DB, id uint) {
			require.NoError(t, db.Create(&xcloudSampleBill{SettlementID: id, XcloudSampleDebit: XcloudSampleDebit{BillID: "contradiction", CashMicroU: 1,
				CredentialSHA256: sampleTestCredential, UpstreamRequestID: noChargeSampleWire, SourceModel: noChargeSampleSource, Group: "claude-max", EvidenceSHA256: noChargeSampleSHA}}).Error)
		}},
		{name: "supplier ID already seen on legacy monitor row", alter: func(t *testing.T, db *gorm.DB, id uint) {
			require.NoError(t, db.Create(&xcloudSampleRequest{SettlementID: id + 1, WireID: noChargeSampleWire, Status: "pending", SourceModel: noChargeSampleSource, ChannelID: 4, CredentialSHA256: sampleTestCredential}).Error)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, input, operator := setupXcloudNoCharge(t)
			id := pendXcloudNoCharge(t, input)
			proof := xcloudNoChargeTestProof("manual-502", noChargeSampleWire, noChargeSampleSHA)
			if tc.proof != nil {
				tc.proof(&proof)
			}
			_, err := ResolveZTAPIPendingNoCharge(id, operator, proof)
			require.NoError(t, err)
			if tc.alter != nil {
				tc.alter(t, db, id)
			}
			_, err = ReconcileZTAPIXcloudSampleNoCharge(id, operator, noChargeSampleWire, noChargeSampleSHA)
			require.ErrorIs(t, err, ErrZTAPISettlementConflict)
			watch := readXcloudNoChargeWatch(t, db, id)
			require.Equal(t, "pending", watch.Status)
			require.Empty(t, watch.WireID)
		})
	}
}

func TestXcloudSampleReviewedNoChargeRejectsReusedDigestAndWire(t *testing.T) {
	db, input, operator := setupXcloudNoCharge(t)
	id := pendXcloudNoCharge(t, input)
	_, err := ResolveZTAPIPendingNoCharge(id, operator, xcloudNoChargeTestProof("one", noChargeSampleWire, noChargeSampleSHA))
	require.NoError(t, err)
	_, err = ReconcileZTAPIXcloudSampleNoCharge(id, operator, noChargeSampleWire, noChargeSampleSHA)
	require.NoError(t, err)
	input.OperationID, input.RequestID = "another-op", "another-request"
	id2 := pendXcloudNoCharge(t, input)
	require.Error(t, RecordXcloudSampleWireID(db, id2, 4, sampleTestCredential, noChargeSampleWire))
	_, err = ResolveZTAPIPendingNoCharge(id2, operator, xcloudNoChargeTestProof("two", "another-wire", noChargeSampleSHA))
	require.NoError(t, err)
	_, err = ReconcileZTAPIXcloudSampleNoCharge(id2, operator, "another-wire", noChargeSampleSHA)
	require.ErrorIs(t, err, ErrZTAPISettlementConflict)
	require.Empty(t, readXcloudNoChargeWatch(t, db, id2).WireID)
}

func TestXcloudSampleReviewedNoChargeLeavesOtherPendingAndStaleGuardClosed(t *testing.T) {
	db, input, operator := setupXcloudNoCharge(t)
	id := pendXcloudNoCharge(t, input)
	input.OperationID, input.RequestID = "still-pending", "still-pending"
	unresolved := pendXcloudNoCharge(t, input)
	_, err := ResolveZTAPIPendingNoCharge(id, operator, xcloudNoChargeTestProof("one", noChargeSampleWire, noChargeSampleSHA))
	require.NoError(t, err)
	_, err = ReconcileZTAPIXcloudSampleNoCharge(id, input.UserID, noChargeSampleWire, noChargeSampleSHA)
	require.ErrorIs(t, err, ErrZTAPISupplierRefundUnauthorized)
	for _, pair := range [][2]string{{"unapproved-wire", noChargeSampleSHA}, {noChargeSampleWire, strings.Repeat("c", 64)}} {
		_, err = ReconcileZTAPIXcloudSampleNoCharge(id, operator, pair[0], pair[1])
		require.ErrorIs(t, err, ErrZTAPISettlementConflict)
	}
	old := time.Now().Add(-time.Hour)
	require.NoError(t, db.Model(&xcloudSampleRequest{}).Where("settlement_id = ?", unresolved).Update("created_at", old).Error)
	require.NoError(t, db.Model(&xcloudSampleRoute{}).Where("channel_id = ?", 4).Update("observed_at", old.Unix()).Error)
	_, err = ReconcileZTAPIXcloudSampleNoCharge(id, operator, noChargeSampleWire, noChargeSampleSHA)
	require.NoError(t, err)
	require.ErrorIs(t, XcloudSampleRouteReady(db, noChargeSampleSource, 4), ErrXcloudSampleRouteUnavailable)
	require.NoError(t, pollSample(db, noChargeSampleSource, 4, time.Now()))
	require.ErrorIs(t, XcloudSampleRouteReady(db, noChargeSampleSource, 4), ErrXcloudSampleRouteUnavailable)
	require.Equal(t, "pending", readXcloudNoChargeWatch(t, db, unresolved).Status)
}

func TestXcloudSampleReviewedNoChargeLegacy10260(t *testing.T) {
	const legacyWire = "Legacy-502-Supplier-Request"
	const rootRef = "Owner signed off 2026-12-02 on Xcloud gateway no-charge record for ZTAPI settlement 10260; XCLOUD-10260-READBACK-20261202.json sha256:" + noChargeSampleSHA
	const attemptRef = "Owner-linked supplier request " + legacyWire + "; claude-max / claude-sonnet-5-5; HTTP 502 and zero fee; exact all-type query yielded one error and no debit through 2026-12-02 16:17 Asia/Shanghai."
	for _, tc := range []struct {
		name    string
		alter   func(*ZTAPINoChargeProof)
		otherID bool
		http200 bool
	}{
		{name: "exact reviewed legacy format"},
		{name: "wrong proof ID", alter: func(p *ZTAPINoChargeProof) { p.ProofID += "-other" }},
		{name: "root prefix", alter: func(p *ZTAPINoChargeProof) { p.VerificationReference = "unverified: " + rootRef }},
		{name: "digest suffix", alter: func(p *ZTAPINoChargeProof) { p.VerificationReference += "f" }},
		{name: "supplier ID suffix", alter: func(p *ZTAPINoChargeProof) {
			p.Attempts[0].VerificationReference = strings.Replace(attemptRef, legacyWire, legacyWire+"-other", 1)
		}},
		{name: "wrong group", alter: func(p *ZTAPINoChargeProof) {
			p.Attempts[0].VerificationReference = strings.Replace(attemptRef, "claude-max", "claude-kiro", 1)
		}},
		{name: "wrong source model", alter: func(p *ZTAPINoChargeProof) {
			p.Attempts[0].VerificationReference = strings.Replace(attemptRef, "claude-sonnet-5-5", "claude-haiku-5-5", 1)
		}},
		{name: "wrong settlement", otherID: true},
		{name: "wrong recorded HTTP status", http200: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, input, operator := setupXcloudNoCharge(t)
			input.ReservedQuota = 105070
			require.NoError(t, db.Model(&User{}).Where("id = ?", input.UserID).Update("quota", 200000).Error)
			require.NoError(t, db.Model(&Token{}).Where("id = ?", input.TokenID).Update("remain_quota", 200000).Error)
			if !tc.otherID {
				require.NoError(t, db.Create(&ZTAPIRequestSettlement{ID: 10259, OperationID: "fixture-predecessor", RequestID: "fixture-predecessor"}).Error)
			}
			id := pendXcloudNoCharge(t, input)
			if !tc.otherID {
				require.EqualValues(t, 10260, id)
			}
			if tc.http200 {
				require.NoError(t, RecordZTAPIRequestAttemptResponse(input.OperationID, 1, noChargeSampleChannel, 200, ""))
			}
			proof := ZTAPINoChargeProof{Source: "xcloud_owner_reviewed_no_charge", ProofID: legacyWire, VerificationReference: rootRef,
				Attempts: []ZTAPINoChargeAttempt{{Attempt: 1, ChannelID: 4, CredentialVersion: sampleTestCredential, VerificationReference: attemptRef}}}
			if tc.alter != nil {
				tc.alter(&proof)
			}
			row, err := ResolveZTAPIPendingNoCharge(id, operator, proof)
			require.NoError(t, err)
			require.EqualValues(t, 105070, row.InitialReservedQuota)
			require.Zero(t, row.FinalAttempt)
			_, err = ReconcileZTAPIXcloudSampleNoCharge(id, operator, legacyWire, noChargeSampleSHA)
			watch := readXcloudNoChargeWatch(t, db, id)
			if tc.alter != nil || tc.otherID || tc.http200 {
				require.ErrorIs(t, err, ErrZTAPISettlementConflict)
				require.Equal(t, "pending", watch.Status)
				return
			}
			require.NoError(t, err)
			require.Equal(t, "no_charge", watch.Status)
			require.Equal(t, legacyWire, watch.WireID)
			var attempt ZTAPIRequestAttempt
			require.NoError(t, db.Where("settlement_id = ?", id).Take(&attempt).Error)
			require.Empty(t, attempt.UpstreamRequestID)
			assertZTAPISettlementBalances(t, db, *row, 200000, 200000)
		})
	}
}

func TestXcloudSamplePendingZeroErrorDoesNotChangeSampleOrWallet(t *testing.T) {
	db, input, _ := setupXcloudNoCharge(t)
	id := pendXcloudNoCharge(t, input)
	require.NoError(t, RecordXcloudSampleWireID(db, id, noChargeSampleChannel, sampleTestCredential, noChargeSampleWire))
	before := readXcloudNoChargeWatch(t, db, id)
	var row ZTAPIRequestSettlement
	require.NoError(t, db.Take(&row, id).Error)
	userRemaining, tokenRemaining := 1000-int(row.ReservedQuota), 1000-int(row.TokenReservedQuota)
	assertZTAPISettlementBalances(t, db, row, userRemaining, tokenRemaining)

	readState := func() XcloudZeroErrorState {
		state, err := XcloudSampleZeroErrorState(db, noChargeSampleSource, noChargeSampleChannel, sampleTestCredential, noChargeSampleWire)
		require.NoError(t, err)
		return state
	}
	require.Equal(t, XcloudZeroErrorPending, readState())
	reviewed, err := XcloudSampleIsReviewedNoCharge(db, noChargeSampleSource, noChargeSampleChannel, sampleTestCredential, noChargeSampleWire)
	require.NoError(t, err)
	require.False(t, reviewed)
	require.Equal(t, before, readXcloudNoChargeWatch(t, db, id))
	var after ZTAPIRequestSettlement
	require.NoError(t, db.Take(&after, id).Error)
	require.Equal(t, row, after)
	assertZTAPISettlementBalances(t, db, after, userRemaining, tokenRemaining)

	require.NoError(t, db.Model(&row).Update("dispatched", false).Error)
	require.Equal(t, XcloudZeroErrorUnverified, readState())
	require.NoError(t, db.Model(&row).Updates(map[string]any{"dispatched": true, "token_charged_quota": 1}).Error)
	require.Equal(t, XcloudZeroErrorUnverified, readState())
}

func TestXcloudSampleReleasedZeroChargeSupplierErrorAutoResolvesAndTripsLateDebit(t *testing.T) {
	db, input, _ := setupXcloudNoCharge(t)
	row, err := BeginZTAPIRequestSettlement(input)
	require.NoError(t, err)
	_, err = BeginZTAPIRequestAttempt(input.OperationID, noChargeSampleChannel, sampleTestCredential, "/v1/messages")
	require.NoError(t, err)
	require.NoError(t, RecordXcloudSampleWireID(db, row.ID, noChargeSampleChannel, sampleTestCredential, "wire-400-released"))
	require.NoError(t, RecordZTAPIRequestAttemptResponse(input.OperationID, 1, noChargeSampleChannel, 400, ""))

	// While still reserved/pending, an unreviewed supplier error must NOT auto-close.
	ok, err := XcloudSampleIsReviewedNoCharge(db, noChargeSampleSource, noChargeSampleChannel, sampleTestCredential, "wire-400-released")
	require.NoError(t, err)
	require.False(t, ok)

	// Once ZTAPI releases the customer hold with zero charge, Xcloud's zero-charge error receipt closes it cleanly.
	_, err = ReleaseZTAPIDispatchedRejectedSettlement(input.OperationID)
	require.NoError(t, err)
	ok, err = XcloudSampleIsReviewedNoCharge(db, noChargeSampleSource, noChargeSampleChannel, sampleTestCredential, "wire-400-released")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "no_charge", readXcloudNoChargeWatch(t, db, row.ID).Status)
	require.NoError(t, XcloudSampleRouteReady(db, noChargeSampleSource, noChargeSampleChannel))

	// Any late positive supplier debit still trips below_floor and pauses the route.
	require.NoError(t, RecordXcloudSampleDebit(db, XcloudSampleDebit{
		BillID: "late-debit-on-400", CredentialSHA256: sampleTestCredential,
		SourceModel: noChargeSampleSource, Group: "claude-max",
		UpstreamRequestID: "wire-400-released", CashMicroU: 1, EvidenceSHA256: strings.Repeat("d", 64),
	}))
	require.Equal(t, "below_floor", readXcloudNoChargeWatch(t, db, row.ID).Status)
	require.ErrorIs(t, XcloudSampleRouteReady(db, noChargeSampleSource, noChargeSampleChannel), ErrXcloudSampleRouteUnavailable)
}
