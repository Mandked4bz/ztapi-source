package model

import (
	"context"
	"errors"
	"fmt"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const ZTAPIWorkbenchMaxRetryCap = int64(10 * 500000)

var ErrZTAPIWorkbenchRecoveryDenied = errors.New("workbench recovery is not eligible")
var ErrZTAPIWorkbenchRecoveryCap = fmt.Errorf("workbench recovery allowance: %w", ErrZTAPIWorkbenchRecoveryDenied)

func (a ZTAPIWorkbenchFusedAttempt) valid(row ZTAPIRequestSettlement) bool {
	return a.Hold == row.OperationID && a.TaskID == row.WorkbenchTaskID &&
		workbenchTaskPattern.MatchString(a.StepID) && workbenchHashPattern.MatchString(a.ResumeHash) &&
		a.RetryQuote == 0 && !a.FaultEnded && (a.RetryOf == "" && a.RetryCap == 0 ||
		row.WorkbenchStage == "main" && a.RetryOf != a.Hold && workbenchTaskPattern.MatchString(a.RetryOf) &&
			a.RetryCap > 0 && a.RetryCap <= ZTAPIWorkbenchMaxRetryCap)
}

func (a ZTAPIWorkbenchFusedAttempt) matches(saved ZTAPIWorkbenchFusedAttempt) bool {
	return a.Hold == saved.Hold && a.TaskID == saved.TaskID && a.StepID == saved.StepID &&
		a.ResumeHash == saved.ResumeHash && a.RetryOf == saved.RetryOf && a.RetryCap == saved.RetryCap
}

func ZTAPIWorkbenchFusedReady() bool {
	return DB != nil && DB.Migrator().HasTable(&ZTAPIWorkbenchFusedAttempt{}) &&
		DB.Migrator().HasTable(&ZTAPIWorkbenchRecoveryOwner{})
}

func GetZTAPIWorkbenchFusedAttempt(ctx context.Context, hold string) (ZTAPIWorkbenchFusedAttempt, error) {
	var a ZTAPIWorkbenchFusedAttempt
	err := DB.WithContext(ctx).Where("hold = ?", hold).Take(&a).Error
	return a, err
}

func MarkZTAPIWorkbenchFusedFault(ctx context.Context, row ZTAPIRequestSettlement) error {
	if row.Status != ZTAPISettlementPending || !row.Dispatched ||
		row.MissingDimensionsJSON != ZTAPIMissingUpstreamBillingUnconfirmed {
		return nil
	}
	return DB.WithContext(ctx).Model(&ZTAPIWorkbenchFusedAttempt{}).
		Where("hold = ? AND task_id = ?", row.OperationID, row.WorkbenchTaskID).Update("fault_ended", true).Error
}

func lockWorkbenchRecoveryOwner(tx *gorm.DB, id int) (ZTAPIWorkbenchRecoveryOwner, error) {
	owner := ZTAPIWorkbenchRecoveryOwner{UserID: id}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&owner).Error; err != nil {
		return owner, err
	}
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("user_id = ?", id).Take(&owner).Error
	return owner, err
}

// The recovery owner is locked before the task. It serializes ambiguous retries
// across tasks and processes, without locking unrelated normal generation.
func authorizeWorkbenchRecoveryTx(tx *gorm.DB, a *ZTAPIWorkbenchFusedAttempt, owner ZTAPIWorkbenchRecoveryOwner, row ZTAPIRequestSettlement) error {
	original, err := ztapiSettlementLock(tx, a.RetryOf)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrZTAPIWorkbenchRecoveryDenied
	}
	if err != nil {
		return err
	}
	if original.UserID != row.UserID || original.TokenID != row.TokenID || original.PublicModel != row.PublicModel ||
		original.WorkbenchTaskID != row.WorkbenchTaskID || original.WorkbenchStage != "main" ||
		original.WorkbenchMessages != row.WorkbenchMessages || original.WorkbenchBodySHA256 != row.WorkbenchBodySHA256 ||
		original.Status != ZTAPISettlementPending || !original.Dispatched ||
		original.MissingDimensionsJSON != ZTAPIMissingUpstreamBillingUnconfirmed {
		return ErrZTAPIWorkbenchRecoveryDenied
	}
	var prior ZTAPIWorkbenchFusedAttempt
	if err := tx.Where("hold = ?", a.RetryOf).Take(&prior).Error; err != nil || !prior.FaultEnded ||
		prior.TaskID != a.TaskID || prior.StepID != a.StepID || prior.RetryOf != "" {
		return ErrZTAPIWorkbenchRecoveryDenied
	}
	var attempts []ZTAPIRequestAttempt
	if err := tx.Where("settlement_id = ?", original.ID).Limit(2).Find(&attempts).Error; err != nil {
		return err
	}
	if len(attempts) != 1 || attempts[0].SafetyOutcome {
		return ErrZTAPIWorkbenchRecoveryDenied
	}
	for _, hold := range []string{owner.Original, owner.Replacement} {
		if hold == "" {
			continue
		}
		old, err := ztapiSettlementLock(tx, hold)
		if err != nil {
			return err
		}
		if old.Status != ZTAPISettlementSettled && old.Status != ZTAPISettlementReleased {
			return ErrZTAPIWorkbenchRecoveryDenied
		}
	}
	var priorRetries []ZTAPIWorkbenchFusedAttempt
	if err := tx.Where("task_id = ? AND retry_of <> ''", a.TaskID).Limit(2).Find(&priorRetries).Error; err != nil {
		return err
	}
	if len(priorRetries) >= 2 {
		return ErrZTAPIWorkbenchRecoveryCap
	}
	room := a.RetryCap
	for _, previous := range priorRetries {
		if previous.RetryOf == a.RetryOf {
			return ErrZTAPIWorkbenchRecoveryDenied
		}
		if a.RetryCap > previous.RetryCap {
			return ErrZTAPIWorkbenchRecoveryCap
		}
		room -= previous.RetryQuote
	}
	if row.ReservedQuota > room {
		return ErrZTAPIWorkbenchRecoveryCap
	}
	a.RetryQuote = row.ReservedQuota
	return tx.Model(&ZTAPIWorkbenchRecoveryOwner{}).Where("user_id = ?", owner.UserID).
		Updates(map[string]any{"original": a.RetryOf, "replacement": a.Hold}).Error
}
