package model

import (
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"gorm.io/gorm"
)

const ZTAPIQianxingZeroChargeSource = "qianxing_auto_reconciler_zero_20261215"

type ztapiQianxingPendingSnapshot struct {
	PublicName           string
	SourceModel          string
	AllowedChannelIDs    []int
	QianxingCostSourceID int64 `json:"qianxing_cost_source_id"`
}

func ZTAPIQianxingPendingEligible(row ZTAPIRequestSettlement, now time.Time) bool {
	if row.Status != ZTAPISettlementPending || !row.Dispatched || row.ChargedQuota != 0 ||
		row.TokenChargedQuota != 0 || row.RefundedQuota != 0 || row.ReservedQuota <= 0 ||
		row.CreatedAt.After(now.Add(-90*time.Second)) || row.CreatedAt.Before(now.Add(-48*time.Hour)) {
		return false
	}
	var reasons []string
	if common.UnmarshalJsonStr(row.MissingDimensionsJSON, &reasons) != nil || len(reasons) == 0 {
		return false
	}
	for _, reason := range reasons {
		switch reason {
		case "upstream_billing_unconfirmed", "upstream_usage_missing", "usage_zero_unconfirmed",
			"usage_incomplete", "usage_alias_conflict", "usage_missing_token_counts":
		default:
			return false
		}
	}
	return true
}

// Check again under the canonical settlement lock. Do not lock the whole
// attempts table to look for shared wire IDs: the legacy wire column is unindexed.
func validateZTAPIQianxingPendingAttemptsTx(tx *gorm.DB, row *ZTAPIRequestSettlement, attempts []ZTAPIRequestAttempt, now time.Time) error {
	if !ZTAPIQianxingPendingEligible(*row, now) || len(attempts) < 1 || len(attempts) > 2 {
		return ErrZTAPISettlementConflict
	}
	var snapshot ztapiQianxingPendingSnapshot
	if common.RejectDuplicateJsonObjectMembers(strings.NewReader(row.PriceSnapshotJSON)) != nil ||
		common.UnmarshalJsonStr(row.PriceSnapshotJSON, &snapshot) != nil || snapshot.QianxingCostSourceID <= 0 ||
		snapshot.PublicName != row.PublicModel || types.ZTAPIQianxingPublicName(snapshot.SourceModel) != row.PublicModel {
		return ErrZTAPISettlementConflict
	}
	wires := make([]string, 0, len(attempts))
	for i, a := range attempts {
		if a.SettlementID != row.ID || a.Attempt != i+1 || a.SafetyOutcome || a.UpstreamRequestID == "" ||
			a.UpstreamRequestID != strings.TrimSpace(a.UpstreamRequestID) || !validZTAPICredentialVersion(a.CredentialVersion) ||
			(a.ChannelID != 13 && a.ChannelID != 14) {
			return ErrZTAPISettlementConflict
		}
		for _, wire := range wires {
			if strings.EqualFold(wire, a.UpstreamRequestID) {
				return ErrZTAPISettlementConflict
			}
		}
		allowed := false
		for _, id := range snapshot.AllowedChannelIDs {
			allowed = allowed || id == a.ChannelID
		}
		if !allowed {
			return ErrZTAPISettlementConflict
		}
		wires = append(wires, a.UpstreamRequestID)
	}
	var overlap []uint
	if err := tx.Model(&ZTAPIRequestAttempt{}).Where("upstream_request_id IN ? AND settlement_id <> ?", wires, row.ID).
		Limit(1).Pluck("id", &overlap).Error; err != nil {
		return err
	}
	if len(overlap) != 0 {
		return ErrZTAPISettlementConflict
	}
	var proofs []uint
	if err := tx.Model(&ZTAPIAttemptBillingReview{}).Where("settlement_id = ? AND applied_proof_id <> 0", row.ID).
		Limit(1).Pluck("id", &proofs).Error; err != nil {
		return err
	}
	if len(proofs) != 0 {
		return ErrZTAPISettlementConflict
	}
	return nil
}

// FinalizeZTAPIQianxingPendingBilled uses the same wallet, review and log
// transaction as other statement reconciliations. It cannot debit above the hold.
func FinalizeZTAPIQianxingPendingBilled(expected ZTAPIRequestSettlement, attempt ZTAPIRequestAttempt, now time.Time,
	actual int64, usage, dimensions string, evidence ZTAPISettlementEvidence) (*ZTAPIRequestSettlement, error) {
	return finalizeZTAPIRequestSettlementWithOptions(expected.OperationID, actual, usage, dimensions, &evidence, false, ztapiSettlementFinalizeOptions{
		directEvidence:        true,
		allowedPendingMissing: expected.MissingDimensionsJSON,
		precondition: func(tx *gorm.DB, row *ZTAPIRequestSettlement) error {
			if row.ID != expected.ID || row.PriceSnapshotJSON != expected.PriceSnapshotJSON ||
				row.MissingDimensionsJSON != expected.MissingDimensionsJSON || actual <= 0 || actual > row.ReservedQuota {
				return ErrZTAPISettlementConflict
			}
			var attempts []ZTAPIRequestAttempt
			if err := tx.Where("settlement_id = ?", row.ID).Order("attempt").Find(&attempts).Error; err != nil {
				return err
			}
			if len(attempts) != 1 || attempts[0].ID != attempt.ID || attempts[0].UpdatedAt.UnixNano() != attempt.UpdatedAt.UnixNano() ||
				attempts[0].CredentialVersion != attempt.CredentialVersion || attempts[0].UpstreamRequestID != attempt.UpstreamRequestID {
				return ErrZTAPISettlementConflict
			}
			var snapshot ztapiQianxingPendingSnapshot
			if common.UnmarshalJsonStr(row.PriceSnapshotJSON, &snapshot) != nil ||
				len(snapshot.AllowedChannelIDs) != 1 || snapshot.AllowedChannelIDs[0] != attempts[0].ChannelID {
				return ErrZTAPISettlementConflict
			}
			if err := validateZTAPIQianxingPendingAttemptsTx(tx, row, attempts, now); err != nil {
				return err
			}
			return EnsureZTAPIAttemptBillingReviewsTx(tx, row)
		},
	})
}
