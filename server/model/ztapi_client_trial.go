package model

import (
	"encoding/json"
	"errors"
	"os"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	ztapiClientTrialModels   = "zt-gpt-6.2-sol,zt-gpt-6.2-astra,zt-gpt-6.3-astra"
	ztapiClientTrialChannel  = 13
	ztapiClientTrialLifetime = 14 * 24 * time.Hour
)

var (
	ErrZTAPIClientTrialWorkbenchOnly = errors.New("此体验账号仅限在 ZTAPI 桌面客户端 https://ztapi.vip/client 内使用，完成任意真实充值后自动解锁全站模型和通用 API。")
	ErrZTAPIClientTrialModel         = errors.New("此 GPT-6.2/6.3 体验账号仅支持指定的三款 GPT 模型，完成任意真实充值后自动解锁全站模型。")
	ErrZTAPIClientTrialExpired       = errors.New("此体验账号的 14 天体验期已结束，完成任意真实充值后可继续使用。")
)

type ZTAPIClientTrial struct {
	UserID              int    `gorm:"primaryKey;autoIncrement:false"`
	Batch               string `gorm:"size:48;not null;uniqueIndex:ux_ztapi_trial_batch_slot"`
	BatchSHA256         string `gorm:"size:64;not null"`
	Slot                int    `gorm:"not null;uniqueIndex:ux_ztapi_trial_batch_slot"`
	AllowedModels       string `gorm:"size:128;not null"`
	WorkbenchClientOnly bool   `gorm:"not null"`
	GrantQuota          int64  `gorm:"not null"`
	ActivatedAt         *time.Time
	ExpiresAt           *time.Time `gorm:"index"`
	PromotedAt          *time.Time
	RecoveredAt         *time.Time
	CacheSyncPending    bool `gorm:"not null;default:false"`
}

func (ZTAPIClientTrial) TableName() string { return "ztapi_client_trials" }

func IsZTAPIClientTrialDenied(err error) bool {
	return errors.Is(err, ErrZTAPIClientTrialWorkbenchOnly) ||
		errors.Is(err, ErrZTAPIClientTrialModel) || errors.Is(err, ErrZTAPIClientTrialExpired)
}

func ztapiTrialEnabled() bool {
	return os.Getenv("ZTAPI_CLIENT_TRIAL_ENABLED") == "true"
}

func MigrateZTAPIClientTrials(db *gorm.DB) error {
	return db.AutoMigrate(&ZTAPIClientTrial{})
}

func checkZTAPIClientTrialSchema(db *gorm.DB) error {
	has := db.Migrator().HasTable(&ZTAPIClientTrial{})
	if ztapiTrialEnabled() && !has {
		return errors.New("client trial policy schema must be migrated before enabling enforcement")
	}
	if has && !ztapiTrialEnabled() {
		var restricted int64
		if err := db.Model(&ZTAPIClientTrial{}).Where("promoted_at IS NULL").Limit(1).Count(&restricted).Error; err != nil {
			return err
		}
		if restricted != 0 {
			return errors.New("client trial enforcement is required while restricted accounts exist")
		}
	}
	return nil
}

func ztapiTrialPolicy(tx *gorm.DB, userID int, lock bool) (*ZTAPIClientTrial, error) {
	if !ztapiTrialEnabled() || userID <= 0 {
		return nil, nil
	}
	var p ZTAPIClientTrial
	if lock {
		tx = tx.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	err := tx.Where("user_id = ?", userID).Take(&p).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if p.PromotedAt != nil {
		return nil, nil
	}
	return &p, nil
}

// CheckZTAPIClientTrial is an early rejection; reserve and dispatch repeat the
// check under the owner lock using the authenticated token and frozen price.
func CheckZTAPIClientTrial(userID int, workbench bool, publicModel string, newHold bool) error {
	p, err := ztapiTrialPolicy(DB, userID, false)
	if err != nil || p == nil {
		return err
	}
	return p.admit(workbench, publicModel, newHold, time.Now().UTC())
}

func (p *ZTAPIClientTrial) admit(workbench bool, publicModel string, newHold bool, now time.Time) error {
	if !p.WorkbenchClientOnly || !workbench {
		return ErrZTAPIClientTrialWorkbenchOnly
	}
	if p.RecoveredAt != nil || newHold && p.ExpiresAt != nil && !now.Before(*p.ExpiresAt) {
		return ErrZTAPIClientTrialExpired
	}
	if p.AllowedModels != ztapiClientTrialModels || !strings.Contains(","+p.AllowedModels+",", ","+publicModel+",") ||
		publicModel == "" || strings.Contains(publicModel, ",") {
		return ErrZTAPIClientTrialModel
	}
	return nil
}

func (p *ZTAPIClientTrial) checkFrozen(row *ZTAPIRequestSettlement, workbench bool, newHold bool, now time.Time) error {
	if err := p.admit(workbench, row.PublicModel, newHold, now); err != nil {
		return err
	}
	var snapshot struct {
		PublicName        string
		Modality          string
		AllowedChannelIDs []int
	}
	if json.Unmarshal([]byte(row.PriceSnapshotJSON), &snapshot) != nil ||
		snapshot.PublicName != row.PublicModel || snapshot.Modality != "text" ||
		len(snapshot.AllowedChannelIDs) != 1 || snapshot.AllowedChannelIDs[0] != ztapiClientTrialChannel {
		return ErrZTAPIClientTrialModel
	}
	return nil
}
