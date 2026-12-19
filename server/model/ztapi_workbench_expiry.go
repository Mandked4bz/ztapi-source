package model

import (
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// ReleaseZTAPIWorkbenchBeforeAttempt arbitrates against dispatch on the same
// settlement row lock. The caller must have adopted the exact authenticated wire.
func ReleaseZTAPIWorkbenchBeforeAttempt(op, task string, userID, tokenID int, bodySHA256 string) (*ZTAPIRequestSettlement, error) {
	if op == "" || len(op) > 64 || !workbenchTaskPattern.MatchString(task) || userID < 1 || tokenID < 1 || !workbenchHashPattern.MatchString(bodySHA256) {
		return nil, ErrZTAPISettlementInvalid
	}
	return releaseZTAPIRequestSettlement(op, func(tx *gorm.DB, row *ZTAPIRequestSettlement) error {
		if row.WorkbenchTaskID != task || row.UserID != userID || row.TokenID != tokenID || row.WorkbenchBodySHA256 != bodySHA256 {
			return ErrZTAPISettlementConflict
		}
		return requireUnusedWorkbenchHold(tx, row)
	})
}

// A continuation may have only a byte-budget reservation. Rejecting image
// input is not dispatch authorization; release is still fenced by ownership,
// the original hash (when bound), and absence of any attempt.
func ReleaseZTAPIWorkbenchRejectedImage(op, task string, userID, tokenID int, public, bodySHA256 string) (*ZTAPIRequestSettlement, error) {
	if op == "" || len(op) > 64 || !workbenchTaskPattern.MatchString(task) || userID < 1 || tokenID < 1 ||
		!common.ZTAPIRC70TextOnlyPublic(public) || !workbenchHashPattern.MatchString(bodySHA256) {
		return nil, ErrZTAPISettlementInvalid
	}
	return releaseZTAPIRequestSettlement(op, func(tx *gorm.DB, row *ZTAPIRequestSettlement) error {
		if row.WorkbenchTaskID != task || row.UserID != userID || row.TokenID != tokenID || row.PublicModel != public ||
			(row.WorkbenchBodySHA256 != bodySHA256 && !(row.WorkbenchBodySHA256 == "" && row.WorkbenchStage == "continuation")) {
			return ErrZTAPISettlementConflict
		}
		return requireUnusedWorkbenchHold(tx, row)
	})
}

func requireUnusedWorkbenchHold(tx *gorm.DB, row *ZTAPIRequestSettlement) error {
	if row.Status != ZTAPISettlementReserved || row.Dispatched || row.WorkbenchTaskID == "" || row.WorkbenchOutboundMax < 1 || row.FinalAttempt != 0 {
		return ErrZTAPISettlementConflict
	}
	var attempts int64
	if err := tx.Model(&ZTAPIRequestAttempt{}).Where("settlement_id = ?", row.ID).Count(&attempts).Error; err != nil {
		return err
	}
	if attempts != 0 {
		return ErrZTAPISettlementConflict
	}
	return nil
}

// Release after the revocation commits, using the same row->owner lock order
// as dispatch. A frozen attempt remains payable after its key is disabled.
func releaseZTAPIRevokedWorkbenchHolds(tokenID, userID int) error {
	const batchLimit = 100
	var operations []string
	err := DB.Model(&ZTAPIRequestSettlement{}).
		Where("token_id = ? AND user_id = ? AND status = ? AND dispatched = ? AND final_attempt = 0 AND workbench_task_id <> '' AND workbench_outbound_max > 0",
			tokenID, userID, ZTAPISettlementReserved, false).
		Where("NOT EXISTS (SELECT 1 FROM ztapi_request_attempts WHERE settlement_id = ztapi_request_settlements.id)").
		Where("NOT EXISTS (SELECT 1 FROM ztapi_settlement_finalization_intents WHERE request_id = ztapi_request_settlements.request_id)").
		Order("id").Limit(batchLimit+1).Pluck("operation_id", &operations).Error
	if err != nil {
		return err
	}
	for _, op := range operations[:min(batchLimit, len(operations))] {
		_, err := releaseZTAPIRequestSettlement(op, func(tx *gorm.DB, row *ZTAPIRequestSettlement) error {
			if row.UserID != userID || row.TokenID != tokenID {
				return ErrZTAPISettlementConflict
			}
			if err := requireUnusedWorkbenchHold(tx, row); err != nil {
				return err
			}
			_, key, err := ztapiSettlementOwners(tx, row)
			if err != nil {
				return err
			}
			if !key.WorkbenchOnly || (key.Status != common.TokenStatusDisabled && !key.DeletedAt.Valid) {
				return ErrZTAPISettlementConflict
			}
			return nil
		})
		if err != nil && !errors.Is(err, ErrZTAPISettlementConflict) && !errors.Is(err, ErrZTAPISettlementPending) {
			return err
		}
	}
	if len(operations) > batchLimit {
		return errors.New("revoked workbench key has more unused reservations to release")
	}
	return nil
}

// ReleaseZTAPIExpiredWorkbenchHolds returns unused reservations for expired or
// revoked scoped keys. It never decides whether a provider charged a request.
func ReleaseZTAPIExpiredWorkbenchHolds(now time.Time, limit int) (int, error) {
	if DB == nil || now.IsZero() || limit < 1 || limit > 100 {
		return 0, ErrZTAPISettlementInvalid
	}
	cutoff := now.UTC().Add(-time.Minute)
	var operations []string
	err := DB.Model(&ZTAPIRequestSettlement{}).
		Joins("JOIN tokens ON tokens.id = ztapi_request_settlements.token_id AND tokens.user_id = ztapi_request_settlements.user_id").
		Where("ztapi_request_settlements.status = ? AND ztapi_request_settlements.dispatched = ? AND workbench_task_id <> '' AND workbench_outbound_max > 0 AND ztapi_request_settlements.created_at <= ?", ZTAPISettlementReserved, false, cutoff).
		Where("tokens.workbench_only = ? AND ((tokens.expired_time > 0 AND tokens.expired_time <= ?) OR tokens.status = ? OR tokens.deleted_at IS NOT NULL)",
			true, cutoff.Unix(), common.TokenStatusDisabled).
		Where("NOT EXISTS (SELECT 1 FROM ztapi_request_attempts WHERE settlement_id = ztapi_request_settlements.id)").
		Where("NOT EXISTS (SELECT 1 FROM ztapi_settlement_finalization_intents WHERE request_id = ztapi_request_settlements.request_id)").
		Order("ztapi_request_settlements.id").Limit(limit).Pluck("ztapi_request_settlements.operation_id", &operations).Error
	if err != nil {
		return 0, err
	}
	var firstErr error
	released := 0
	for _, op := range operations {
		_, err := releaseZTAPIRequestSettlement(op, func(tx *gorm.DB, row *ZTAPIRequestSettlement) error {
			if row.CreatedAt.After(cutoff) {
				return ErrZTAPISettlementConflict
			}
			if err := requireUnusedWorkbenchHold(tx, row); err != nil {
				return err
			}
			_, key, err := ztapiSettlementOwners(tx, row)
			if err != nil {
				return err
			}
			if expired := key.ExpiredTime > 0 && key.ExpiredTime <= cutoff.Unix(); key.UserId != row.UserID || !key.WorkbenchOnly ||
				(!expired && key.Status != common.TokenStatusDisabled && !key.DeletedAt.Valid) {
				return ErrZTAPISettlementConflict
			}
			return nil
		})
		switch {
		case err == nil:
			released++
		case errors.Is(err, ErrZTAPISettlementConflict), errors.Is(err, ErrZTAPISettlementPending):
			// Another writer changed the hold. Never treat it as unbilled.
		default:
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return released, firstErr
}
