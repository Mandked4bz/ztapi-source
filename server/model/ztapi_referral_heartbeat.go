package model

// ZTAPIReferralHeartbeat is worker-owned runtime state, not a configurable
// option. In particular the legacy root option API cannot write it.
type ZTAPIReferralHeartbeat struct {
	Kind  string `gorm:"type:varchar(16);primaryKey"`
	State string `gorm:"type:varchar(512);not null"`
}

func (ZTAPIReferralHeartbeat) TableName() string { return "ztapi_referral_heartbeats" }
