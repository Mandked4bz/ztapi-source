package model

// Fused attempts carry control metadata only: never model payloads, images, or plaintext keys.
type ZTAPIWorkbenchFusedAttempt struct {
	Hold       string `gorm:"type:varchar(36);primaryKey"`
	TaskID     string `gorm:"type:varchar(36);not null;index"`
	StepID     string `gorm:"type:varchar(36);not null"`
	ResumeHash string `gorm:"type:char(64);not null"`
	RetryOf    string `gorm:"type:varchar(36);not null;default:'';index"`
	RetryCap   int64  `gorm:"type:bigint;not null;default:0"`
	RetryQuote int64  `gorm:"type:bigint;not null;default:0"`
	FaultEnded bool   `gorm:"not null;default:false"`
}

func (ZTAPIWorkbenchFusedAttempt) TableName() string { return "ztapi_workbench_fused_attempts" }

type ZTAPIWorkbenchRecoveryOwner struct {
	UserID      int    `gorm:"primaryKey;autoIncrement:false"`
	Original    string `gorm:"type:varchar(36);not null;default:''"`
	Replacement string `gorm:"type:varchar(36);not null;default:''"`
}

func (ZTAPIWorkbenchRecoveryOwner) TableName() string { return "ztapi_workbench_recovery_owners" }
