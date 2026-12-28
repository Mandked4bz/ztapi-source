package model

import (
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

var claimUsernamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{2,23}$`)
var claimUsernameDigits = regexp.MustCompile(`^[0-9]+$`)

func ValidZTAPIClaimUsername(name string) bool {
	lower := strings.ToLower(name)
	if !claimUsernamePattern.MatchString(name) || claimUsernameDigits.MatchString(name) || hasInternalFundingPrefix(name) {
		return false
	}
	for _, reserved := range []string{"admin", "root", "system", "ztapi", "support", "service", "official", "staff", "finance", "owner", "billing", "bot", "trial"} {
		if strings.Contains(lower, reserved) {
			return false
		}
	}
	return true
}

func (u User) FundingIdentityUsername() string {
	if u.PreviousUsername != "" {
		return u.PreviousUsername
	}
	return u.Username
}

func (u User) CanClaimUsername() bool {
	return u.Id > 0 && u.Role == common.RoleCommonUser && u.Status == common.UserStatusEnabled &&
		u.UsernameChangedAt == 0 && u.PreviousUsername == "" && ResolveAdminFundingTag(u.Id, u.Username, "", u.Role, "") != FundingInternalTest
}

// The caller verifies the password against the previous credential snapshot.
// Revocation and the once-only name change are committed under the same lock.
func ClaimZTAPIUsername(previous *User, name string, now time.Time) error {
	if previous == nil || !ValidZTAPIClaimUsername(name) || strings.EqualFold(previous.Username, name) {
		return errors.New("invalid or unchanged username")
	}
	name = strings.ToLower(name)
	unlock := lockStaffRoleSQLite()
	defer unlock()
	err := silentCredentialDB(DB).Transaction(func(tx *gorm.DB) error {
		u, err := LockUserSessionState(tx, previous.Id)
		if err != nil {
			return err
		}
		if u.Password != previous.Password || u.SessionVersion != previous.SessionVersion || u.Username != previous.Username || !u.CanClaimUsername() {
			return ErrUserCredentialsChanged
		}
		if tx.Migrator().HasTable(&AdminFundingTag{}) {
			tag, err := loadAdminFundingTag(tx, u.Id)
			if err != nil {
				return err
			}
			if tag == FundingInternalTest {
				return ErrUserCredentialsChanged
			}
		}
		var count int64
		if err = tx.Unscoped().Model(&User{}).Where("LOWER(username) = ? OR LOWER(previous_username) = ?", name, name).Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return errors.New("username unavailable")
		}
		return revokeUserCredentialsTx(tx, u, map[string]any{"username": name, "previous_username": u.Username, "username_changed_at": now.Unix()}, now)
	})
	if err == nil {
		invalidateUserCredentialCache(previous.Id)
	}
	return err
}

type ZTAPITrialIdentity struct {
	Slot             int        `json:"slot"`
	State            string     `json:"state"`
	StartsOnDelivery bool       `json:"starts_on_delivery,omitempty"`
	ActivatedAt      *time.Time `json:"activated_at,omitempty"`
	ExpiresAt        *time.Time `json:"expires_at,omitempty"`
}

func ReadZTAPITrialIdentity(userID int) (*ZTAPITrialIdentity, error) {
	if !DB.Migrator().HasTable(&ZTAPIClientTrial{}) {
		return nil, nil
	}
	var p ZTAPIClientTrial
	if err := DB.Where("user_id = ?", userID).Take(&p).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	state := "waiting"
	if p.PromotedAt != nil {
		state = "promoted"
	} else if p.RecoveredAt != nil || p.ExpiresAt != nil && !p.ExpiresAt.After(time.Now()) {
		state = "expired"
	} else if p.ActivatedAt != nil {
		state = "active"
	}
	identity := &ZTAPITrialIdentity{Slot: p.Slot, State: state}
	identity.StartsOnDelivery = p.isResultTrial() && p.PromotedAt == nil
	if identity.StartsOnDelivery && p.ActivatedAt != nil && p.ExpiresAt != nil {
		start, end := p.ActivatedAt.UTC(), p.ExpiresAt.UTC()
		identity.ActivatedAt, identity.ExpiresAt = &start, &end
	}
	return identity, nil
}
