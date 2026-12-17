package model

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const ZTAPIWorkbenchMaxRetryCap = int64(10 * 500000)
const workbenchUndispatchedFence = "undispatched-v1"
const workbenchUndispatchedFencesPerKey = 8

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

func (a ZTAPIWorkbenchFusedAttempt) IsUndispatchedFence() bool {
	return a.StepID == workbenchUndispatchedFence
}

// A fence occupies the same primary key that every single-v1 admission must
// insert before reserving. Keep it durable, including across a blue/green rollback.
func FenceZTAPIWorkbenchUndispatched(ctx context.Context, key *Token, task, hold, proof string, messages bool) (bool, error) {
	if key == nil || !key.WorkbenchOnly || key.Id < 1 || key.UserId < 1 ||
		!workbenchTaskPattern.MatchString(task) || !workbenchTaskPattern.MatchString(hold) ||
		!workbenchHashPattern.MatchString(proof) {
		return false, ErrZTAPISettlementInvalid
	}
	marker := ZTAPIWorkbenchFusedAttempt{Hold: hold, StepID: workbenchUndispatchedFence,
		TaskID: fmt.Sprintf("undispatched-key/%d", key.Id),
		ResumeHash: common.HashZTAPIKey(fmt.Sprintf("workbench/undispatched/v1/%d/%d/%t/%s/%s/%s",
			key.UserId, key.Id, messages, task, hold, proof))}
	sealed := false
	err := ztapiSettlementTransaction(func(tx *gorm.DB) error {
		tx = tx.WithContext(ctx)
		// Same lock order as paid recovery. Limit new markers for a live task key,
		// but never throttle an idempotent readback of a committed fence.
		if _, err := lockWorkbenchRecoveryOwner(tx, key.UserId); err != nil {
			return err
		}
		var actual ZTAPIWorkbenchFusedAttempt
		if err := tx.Where("hold = ?", hold).Take(&actual).Error; errors.Is(err, gorm.ErrRecordNotFound) {
			var count int64
			if err := tx.Model(&ZTAPIWorkbenchFusedAttempt{}).Where("task_id = ? AND step_id = ?", marker.TaskID, marker.StepID).Count(&count).Error; err != nil {
				return err
			}
			if count >= workbenchUndispatchedFencesPerKey {
				return nil
			}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&marker).Error; err != nil {
				return err
			}
			// Use a current read, not the snapshot that missed a concurrent admission.
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("hold = ?", hold).Take(&actual).Error; err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		if actual.StepID != marker.StepID || actual.TaskID != marker.TaskID ||
			subtle.ConstantTimeCompare([]byte(actual.ResumeHash), []byte(marker.ResumeHash)) != 1 {
			return nil
		}
		// Never contradict a settlement, even one made by an older protocol or a
		// different owner. A collision rolls back the prospective marker.
		if _, err := ztapiSettlementLock(tx, hold); !errors.Is(err, gorm.ErrRecordNotFound) {
			if err == nil {
				return ErrZTAPISettlementConflict
			}
			return err
		}
		sealed = true
		return nil
	})
	if errors.Is(err, ErrZTAPISettlementConflict) {
		return false, nil
	}
	return sealed && err == nil, err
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
