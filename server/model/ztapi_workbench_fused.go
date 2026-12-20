package model

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const ZTAPIWorkbenchMaxRetryCap = int64(10 * 500000)
const workbenchRecoveryMaxOutstanding = 4
const workbenchRecoveryMaxExposure = 2 * ZTAPIWorkbenchMaxRetryCap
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

func workbenchRecoveryTerminal(row ZTAPIRequestSettlement) bool {
	return row.Status == ZTAPISettlementSettled || row.Status == ZTAPISettlementReleased
}

func workbenchRecoverySource(db *gorm.DB, original ZTAPIRequestSettlement) (ZTAPIWorkbenchFusedAttempt, error) {
	var prior ZTAPIWorkbenchFusedAttempt
	if original.WorkbenchStage != "main" || original.Status != ZTAPISettlementPending || !original.Dispatched ||
		original.MissingDimensionsJSON != ZTAPIMissingUpstreamBillingUnconfirmed || original.ReservedQuota <= 0 {
		return prior, ErrZTAPIWorkbenchRecoveryDenied
	}
	if err := db.Where("hold = ?", original.OperationID).Take(&prior).Error; err != nil || !prior.FaultEnded ||
		prior.TaskID != original.WorkbenchTaskID || prior.RetryOf != "" {
		return prior, ErrZTAPIWorkbenchRecoveryDenied
	}
	var attempts []ZTAPIRequestAttempt
	if err := db.Where("settlement_id = ?", original.ID).Limit(2).Find(&attempts).Error; err != nil {
		return prior, err
	}
	if len(attempts) != 1 || attempts[0].SafetyOutcome {
		return prior, ErrZTAPIWorkbenchRecoveryDenied
	}
	return prior, nil
}

// The owner row serializes all paid retries by this user, including across
// tasks. Discover existing unsettled IDs after acquiring that lock, then lock
// just those primary keys for a current read. A normal reservation inserted
// concurrently cannot be a paid replacement (it would need the owner lock).
// Avoid range/gap locks on the user index while later acquiring the wallet lock.
func workbenchRecoveryOutstanding(db *gorm.DB, userID int, locked bool) ([]ZTAPIRequestSettlement, error) {
	const pageSize = 256
	var ids []uint
	if err := db.Model(&ZTAPIRequestSettlement{}).Where("user_id = ? AND status NOT IN ?", userID,
		[]string{ZTAPISettlementSettled, ZTAPISettlementReleased}).Order("id").Pluck("id", &ids).Error; err != nil {
		return nil, err
	}
	var outstanding []ZTAPIRequestSettlement
	for start := 0; start < len(ids); start += pageSize {
		batch := ids[start:min(start+pageSize, len(ids))]
		query := db.Select("id", "user_id", "operation_id", "status", "reserved_quota").Where("id IN ?", batch).Order("id")
		if locked {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		var rows []ZTAPIRequestSettlement
		if err := query.Find(&rows).Error; err != nil {
			return nil, err
		}
		if len(rows) != len(batch) {
			return nil, ErrZTAPIWorkbenchRecoveryDenied
		}
		for _, r := range rows {
			if r.UserID != userID {
				return nil, ErrZTAPIWorkbenchRecoveryDenied
			}
			if !workbenchRecoveryTerminal(r) {
				outstanding = append(outstanding, r)
			}
		}
	}
	return outstanding, nil
}

// Shared by the locked admission and advisory read-only 410 check. No joins
// between UUID columns: production tables may use different collations.
// A zero cap is the advisory case; use the largest legal remaining task cap.
func workbenchRecoveryRoom(db *gorm.DB, owner ZTAPIWorkbenchRecoveryOwner, original ZTAPIRequestSettlement, quote, cap int64, locked bool) error {
	if quote <= 0 || quote > ZTAPIWorkbenchMaxRetryCap || owner.UserID != original.UserID {
		return ErrZTAPIWorkbenchRecoveryCap
	}
	var duplicate []ZTAPIWorkbenchFusedAttempt
	if err := db.Select("hold").Where("retry_of = ?", original.OperationID).Limit(1).Find(&duplicate).Error; err != nil {
		return err
	}
	if len(duplicate) != 0 || (owner.Original == "") != (owner.Replacement == "") {
		return ErrZTAPIWorkbenchRecoveryDenied
	}
	if owner.Replacement != "" {
		// A current owner read must agree with the immutable history visible
		// to this transaction. Fail closed if an older snapshot missed its
		// latest committed retry (rather than undercount its exposure).
		var latest ZTAPIWorkbenchFusedAttempt
		if err := db.Where("hold = ?", owner.Replacement).Take(&latest).Error; err != nil || latest.RetryOf != owner.Original || latest.RetryQuote <= 0 {
			return ErrZTAPIWorkbenchRecoveryDenied
		}
		var old ZTAPIRequestSettlement
		query := db.Where("operation_id = ?", owner.Replacement)
		if locked {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := query.Take(&old).Error; err != nil || old.UserID != original.UserID || !workbenchRecoveryTerminal(old) {
			return ErrZTAPIWorkbenchRecoveryDenied
		}
	}
	rows, err := workbenchRecoveryOutstanding(db, original.UserID, locked)
	if err != nil {
		return err
	}
	byHold := make(map[string]int64, len(rows))
	holds := make([]string, 0, len(rows))
	for _, r := range rows {
		if r.ReservedQuota < 0 {
			return ErrZTAPIWorkbenchRecoveryDenied
		}
		byHold[r.OperationID] = r.ReservedQuota
		holds = append(holds, r.OperationID)
	}
	if _, ok := byHold[original.OperationID]; !ok {
		return ErrZTAPIWorkbenchRecoveryDenied
	}
	// Count the new original's actual exposure even if the fresh quote is lower.
	room := workbenchRecoveryMaxExposure - max(original.ReservedQuota, quote)
	if room < 0 {
		return ErrZTAPIWorkbenchRecoveryCap
	}
	seen := make(map[string]bool)
	const pageSize = 256
	for start := 0; start < len(holds); start += pageSize {
		batch := holds[start:min(start+pageSize, len(holds))]
		var active []ZTAPIWorkbenchFusedAttempt
		if err := db.Select("hold").Where("hold IN ? AND retry_of <> ''", batch).Limit(1).Find(&active).Error; err != nil {
			return err
		}
		if len(active) != 0 {
			return ErrZTAPIWorkbenchRecoveryDenied
		}
		var history []ZTAPIWorkbenchFusedAttempt
		if err := db.Select("hold", "retry_of", "retry_quote").Where("retry_of IN ?", batch).Find(&history).Error; err != nil {
			return err
		}
		for _, previous := range history {
			reserved, ok := byHold[previous.RetryOf]
			if !ok || seen[previous.RetryOf] || previous.RetryOf == original.OperationID || previous.RetryQuote <= 0 {
				return ErrZTAPIWorkbenchRecoveryDenied
			}
			seen[previous.RetryOf] = true
			if len(seen) >= workbenchRecoveryMaxOutstanding || max(reserved, previous.RetryQuote) > room {
				return ErrZTAPIWorkbenchRecoveryCap
			}
			room -= max(reserved, previous.RetryQuote)
			var replacement ZTAPIRequestSettlement
			query := db.Where("operation_id = ?", previous.Hold)
			if locked {
				query = query.Clauses(clause.Locking{Strength: "UPDATE"})
			}
			if err := query.Take(&replacement).Error; err != nil || replacement.UserID != original.UserID || !workbenchRecoveryTerminal(replacement) {
				return ErrZTAPIWorkbenchRecoveryDenied
			}
		}
	}
	var priorRetries []ZTAPIWorkbenchFusedAttempt
	if err := db.Where("task_id = ? AND retry_of <> ''", original.WorkbenchTaskID).Limit(2).Find(&priorRetries).Error; err != nil {
		return err
	}
	if len(priorRetries) >= 2 {
		return ErrZTAPIWorkbenchRecoveryCap
	}
	advisory := cap == 0
	if advisory {
		cap = ZTAPIWorkbenchMaxRetryCap
	}
	if cap <= 0 || cap > ZTAPIWorkbenchMaxRetryCap {
		return ErrZTAPIWorkbenchRecoveryCap
	}
	var spent int64
	for _, previous := range priorRetries {
		if previous.RetryOf == original.OperationID {
			return ErrZTAPIWorkbenchRecoveryDenied
		}
		if previous.RetryCap <= 0 || previous.RetryCap > ZTAPIWorkbenchMaxRetryCap || previous.RetryQuote <= 0 || previous.RetryQuote > previous.RetryCap {
			return ErrZTAPIWorkbenchRecoveryDenied
		}
		if advisory {
			cap = min(cap, previous.RetryCap)
		}
		if cap > previous.RetryCap {
			return ErrZTAPIWorkbenchRecoveryCap
		}
		spent += previous.RetryQuote
	}
	if quote > cap-spent {
		return ErrZTAPIWorkbenchRecoveryCap
	}
	return nil
}

// The recovery owner is locked before the task. All fused history reads are
// after that lock; immutable links cannot be inserted by another paid retry.
func authorizeWorkbenchRecoveryTx(tx *gorm.DB, a *ZTAPIWorkbenchFusedAttempt, owner ZTAPIWorkbenchRecoveryOwner, row ZTAPIRequestSettlement) error {
	original, err := ztapiSettlementLock(tx, a.RetryOf)
	if err != nil {
		return ErrZTAPIWorkbenchRecoveryDenied
	}
	if original.UserID != row.UserID || original.TokenID != row.TokenID || original.PublicModel != row.PublicModel ||
		original.WorkbenchTaskID != row.WorkbenchTaskID || original.WorkbenchMessages != row.WorkbenchMessages ||
		original.WorkbenchBodySHA256 != row.WorkbenchBodySHA256 {
		return ErrZTAPIWorkbenchRecoveryDenied
	}
	prior, err := workbenchRecoverySource(tx, *original)
	if err != nil || prior.TaskID != a.TaskID || prior.StepID != a.StepID {
		return ErrZTAPIWorkbenchRecoveryDenied
	}
	if err := workbenchRecoveryRoom(tx, owner, *original, row.ReservedQuota, a.RetryCap, true); err != nil {
		return err
	}
	a.RetryQuote = row.ReservedQuota
	return tx.Model(&ZTAPIWorkbenchRecoveryOwner{}).Where("user_id = ?", owner.UserID).
		Updates(map[string]any{"original": a.RetryOf, "replacement": a.Hold}).Error
}

// ZTAPIWorkbenchRecoveryEligible is advisory only. It never creates an owner,
// reserves funds or locks rows. Admission rechecks the actual quote and cap.
func ZTAPIWorkbenchRecoveryEligible(ctx context.Context, row ZTAPIRequestSettlement) bool {
	if DB == nil || row.UserID <= 0 || row.Status != ZTAPISettlementPending {
		return false
	}
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var original ZTAPIRequestSettlement
		if err := tx.Where("operation_id = ?", row.OperationID).Take(&original).Error; err != nil ||
			original.UserID != row.UserID || original.TokenID != row.TokenID || original.WorkbenchTaskID != row.WorkbenchTaskID {
			return ErrZTAPIWorkbenchRecoveryDenied
		}
		if _, err := workbenchRecoverySource(tx, original); err != nil {
			return err
		}
		owner := ZTAPIWorkbenchRecoveryOwner{UserID: original.UserID}
		if err := tx.Where("user_id = ?", original.UserID).Take(&owner).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		return workbenchRecoveryRoom(tx, owner, original, original.ReservedQuota, 0, false)
	}, &sql.TxOptions{ReadOnly: true}) == nil
}
