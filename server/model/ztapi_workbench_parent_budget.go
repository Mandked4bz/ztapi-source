package model

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	ErrZTAPIWorkbenchParentBudget = fmt.Errorf("workbench parent budget unavailable: %w", ErrZTAPIWorkbenchBudget)
	ErrZTAPIWorkbenchParentLimit  = fmt.Errorf("fixed parent budget limit reached: %w", ErrZTAPIWorkbenchTaskLimit)
)

type ZTAPIWorkbenchParentBudget struct {
	ID         string    `gorm:"type:varchar(36);primaryKey"`
	UserID     int       `gorm:"not null;index"`
	LimitQuota int64     `gorm:"type:bigint;not null"`
	CreatedAt  time.Time `gorm:"not null"`
	UpdatedAt  time.Time
}

func (ZTAPIWorkbenchParentBudget) TableName() string { return "ztapi_workbench_parent_budgets" }

type ZTAPIWorkbenchParentTaskLink struct {
	TaskID    string    `gorm:"type:varchar(36);primaryKey"`
	ParentID  string    `gorm:"type:varchar(36);not null;index"`
	UserID    int       `gorm:"not null;index"`
	Model     string    `gorm:"type:varchar(200);not null"`
	CreatedAt time.Time `gorm:"not null"`
}

func (ZTAPIWorkbenchParentTaskLink) TableName() string { return "ztapi_workbench_parent_task_links" }

// The manifest must not advertise a parent budget against a stale schema or
// read-only DB account. Cache a rolled-back metadata exercise, not a paid
// reservation or a durable production row, and bind the cache to the DB.
var workbenchParentReadiness struct {
	sync.Mutex
	db    *gorm.DB
	until time.Time
	ready bool
}

func ZTAPIWorkbenchParentBudgetReady() bool {
	workbenchParentReadiness.Lock()
	defer workbenchParentReadiness.Unlock()
	db := DB
	if db == nil {
		return false
	}
	if workbenchParentReadiness.db == db && time.Now().Before(workbenchParentReadiness.until) {
		return workbenchParentReadiness.ready
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	tx := db.WithContext(ctx).Begin()
	ready := false
	if tx.Error == nil {
		p := ZTAPIWorkbenchParentScope{ID: uuid.NewString(), LimitQuota: 1}
		task := uuid.NewString()
		limit, err := lockZTAPIWorkbenchParentTx(tx, p, -1)
		ready = err == nil && limit == 1 &&
			bindZTAPIWorkbenchParentTaskTx(tx, p, task, -1, "readiness") == nil &&
			checkZTAPIWorkbenchParentRoomTx(tx, p.ID, limit, nil) == nil
		ready = tx.Rollback().Error == nil && ready
	}
	lifetime := 5 * time.Second
	if ready {
		lifetime = 30 * time.Second
	}
	workbenchParentReadiness.db, workbenchParentReadiness.ready = db, ready
	workbenchParentReadiness.until = time.Now().Add(lifetime)
	return ready
}

type ZTAPIWorkbenchParentScope struct {
	ID         string
	LimitQuota int64
}

func (s ZTAPIWorkbenchParentScope) Valid() bool {
	if s.ID == "" && s.LimitQuota == 0 {
		return true
	}
	return workbenchTaskPattern.MatchString(s.ID) && s.LimitQuota >= 1 && s.LimitQuota <= maxBalanceLedgerQuota
}

// lockZTAPIWorkbenchParentTx MUST run as the very first lock in
// ztapiSettlementTransaction (ParentBudget -> WorkbenchTask -> Settlement -> User -> Token)
// with zero external I/O while SQL locks are held.
func lockZTAPIWorkbenchParentTx(tx *gorm.DB, parent ZTAPIWorkbenchParentScope, userID int) (int64, error) {
	if parent.ID == "" {
		return 0, nil
	}
	if !tx.Migrator().HasTable(&ZTAPIWorkbenchParentBudget{}) || !tx.Migrator().HasTable(&ZTAPIWorkbenchParentTaskLink{}) {
		return 0, ErrZTAPISettlementInvalid
	}
	now := time.Now().UTC()
	seed := ZTAPIWorkbenchParentBudget{
		ID:         parent.ID,
		UserID:     userID,
		LimitQuota: parent.LimitQuota,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&seed).Error; err != nil {
		return 0, err
	}
	var locked ZTAPIWorkbenchParentBudget
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", parent.ID).Take(&locked).Error; err != nil {
		return 0, err
	}
	if locked.UserID != userID || locked.LimitQuota < 1 {
		return 0, ErrZTAPISettlementConflict
	}
	return min(parent.LimitQuota, locked.LimitQuota), nil
}

// bindZTAPIWorkbenchParentTaskTx runs immediately after locking ZTAPIWorkbenchTask.
// Once a child task is bound to a parent budget, it can never switch parents or
// omit parent_task to escape parent cumulative accounting.
func bindZTAPIWorkbenchParentTaskTx(tx *gorm.DB, parent ZTAPIWorkbenchParentScope, taskID string, userID int, publicModel string) error {
	if parent.ID == "" {
		if !tx.Migrator().HasTable(&ZTAPIWorkbenchParentTaskLink{}) {
			return nil
		}
		var existing ZTAPIWorkbenchParentTaskLink
		err := tx.Where("task_id = ?", taskID).Take(&existing).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		return ErrZTAPISettlementConflict
	}
	link := ZTAPIWorkbenchParentTaskLink{
		TaskID:    taskID,
		ParentID:  parent.ID,
		UserID:    userID,
		Model:     publicModel,
		CreatedAt: time.Now().UTC(),
	}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&link).Error; err != nil {
		return err
	}
	var saved ZTAPIWorkbenchParentTaskLink
	if err := tx.Where("task_id = ?", taskID).Take(&saved).Error; err != nil {
		return err
	}
	if saved.ParentID != parent.ID || saved.UserID != userID || saved.Model != publicModel {
		return ErrZTAPISettlementConflict
	}
	return nil
}

func checkZTAPIWorkbenchParentRoomTx(tx *gorm.DB, parentID string, activeParentLimit int64, inputs []ZTAPIRequestSettlement) error {
	if parentID == "" {
		return nil
	}
	// Resolve the UUIDs under the existing parent row lock, then bind them as
	// parameters against the settlement index. Comparing two text columns
	// directly fails on MySQL when old and new tables have different collations.
	// Bounded pages avoid a full scan, an unbounded IN list, or a live DDL change.
	const pageSize = 256
	var spent int64
	var cursor string
	for {
		var tasks []string
		query := tx.Model(&ZTAPIWorkbenchParentTaskLink{}).Where("parent_id = ?", parentID)
		if cursor != "" {
			query = query.Where("task_id > ?", cursor)
		}
		if err := query.Order("task_id").Limit(pageSize).Pluck("task_id", &tasks).Error; err != nil {
			return err
		}
		if len(tasks) == 0 {
			break
		}
		var usage struct {
			SpentQuota   int64
			OverrunCount int64
		}
		if err := tx.Model(&ZTAPIRequestSettlement{}).
			Select(`COALESCE(SUM(CASE WHEN status = ? THEN charged_quota ELSE reserved_quota END), 0) AS spent_quota,
				COUNT(CASE WHEN status = ? AND charged_quota > reserved_quota THEN 1 END) AS overrun_count`,
				ZTAPISettlementSettled, ZTAPISettlementSettled).
			Where("workbench_task_id IN ? AND status <> ?", tasks, ZTAPISettlementReleased).
			Scan(&usage).Error; err != nil {
			return err
		}
		if usage.OverrunCount != 0 || usage.SpentQuota < 0 || usage.SpentQuota > activeParentLimit-spent {
			return ErrZTAPIWorkbenchParentBudget
		}
		spent += usage.SpentQuota
		if len(tasks) < pageSize {
			break
		}
		cursor = tasks[len(tasks)-1]
	}
	maxBatch := activeParentLimit
	for _, input := range inputs {
		if input.ReservedQuota > maxBatch {
			return ErrZTAPIWorkbenchParentLimit
		}
		maxBatch -= input.ReservedQuota
	}
	remaining := activeParentLimit - spent
	for _, input := range inputs {
		if input.ReservedQuota > remaining {
			return ErrZTAPIWorkbenchParentBudget
		}
		remaining -= input.ReservedQuota
	}
	return nil
}
