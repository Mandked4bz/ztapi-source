package model

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

const SessionVersionKey = "session_version"

var ErrUserCredentialsChanged = errors.New("account credentials changed; sign in again")

const (
	revocationFamilyPrefix = ":ztapi-revocation-v1:"
	revocationMarkerIP     = "ztapi-revocation-marker"
)

var revocationMarkerExpiry = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

type AuthSession struct {
	ID            uint       `json:"id" gorm:"primaryKey"`
	UserID        int        `json:"user_id" gorm:"index;not null"`
	FamilyID      string     `json:"family_id" gorm:"type:varchar(64);index;not null"`
	TokenHash     string     `json:"-" gorm:"type:char(64);uniqueIndex;not null"`
	ExpiresAt     time.Time  `json:"expires_at" gorm:"index;not null"`
	UsedAt        *time.Time `json:"used_at"`
	RevokedAt     *time.Time `json:"revoked_at" gorm:"index"`
	CreatedAt     time.Time  `json:"created_at" gorm:"not null"`
	CreationIP    string     `json:"creation_ip" gorm:"type:varchar(45);not null"`
	UserAgentHash string     `json:"-" gorm:"type:char(64);not null"`
}

type credentialStoreError struct{ cause error }

func (e credentialStoreError) Error() string        { return "account credential store unavailable" }
func (e credentialStoreError) Unwrap() error        { return e.cause }
func (e credentialStoreError) Is(target error) bool { return target == ErrDatabase }

func silentCredentialDB(db *gorm.DB) *gorm.DB {
	return db.Session(&gorm.Session{Logger: db.Logger.LogMode(gormlogger.Silent)})
}

func userRevocationMarkerHash(userID int) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(revocationFamilyPrefix+strconv.Itoa(userID))))
}

func (session *AuthSession) IsRevocationMarker() bool {
	return strings.HasPrefix(session.FamilyID, revocationFamilyPrefix) ||
		session.CreationIP == revocationMarkerIP ||
		session.TokenHash == userRevocationMarkerHash(session.UserID)
}

// A missing marker is generation zero. Observe the marker before reading the
// credential-bearing user row, so a race cannot attach a new generation to
// an old password or management token.
func loadUserSessionSnapshot(query *gorm.DB, userID int) (*User, error) {
	_, version, err := readUserRevocationMarker(query, userID)
	if err != nil {
		return nil, err
	}
	var user User
	if err := query.Where("users.id = ?", userID).Take(&user).Error; err != nil {
		return nil, err
	}
	user.SessionVersion = version
	return &user, nil
}

func GetUserWithSessionVersion(userID int, selectAll bool) (*User, error) {
	query := DB
	if !selectAll {
		query = query.Omit("password")
	}
	return loadUserSessionSnapshot(query, userID)
}

func readUserRevocationMarker(tx *gorm.DB, userID int) (*AuthSession, int64, error) {
	var marker AuthSession
	query := tx.Session(&gorm.Session{NewDB: true, Logger: tx.Logger.LogMode(gormlogger.Silent)})
	err := query.Where("token_hash = ?", userRevocationMarkerHash(userID)).Take(&marker).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, credentialStoreError{err}
	}
	raw, ok := strings.CutPrefix(marker.FamilyID, revocationFamilyPrefix)
	version, err := strconv.ParseInt(raw, 10, 64)
	if !ok || err != nil || version <= 0 || strconv.FormatInt(version, 10) != raw ||
		marker.UserID != userID || marker.RevokedAt == nil || marker.CreationIP != revocationMarkerIP ||
		!marker.ExpiresAt.Equal(revocationMarkerExpiry) {
		return nil, 0, credentialStoreError{errors.New("invalid account revocation marker")}
	}
	return &marker, version, nil
}

// LockUserSessionState uses the account lock shared by refresh, management
// token issuance, and password/status revocation. Acquire it before any
// consistent reads in the transaction. The marker read needs no gap lock.
func LockUserSessionState(tx *gorm.DB, userID int) (*User, error) {
	user, err := lockZTAPIUser(tx, userID)
	if err != nil {
		return nil, err
	}
	_, user.SessionVersion, err = readUserRevocationMarker(tx, userID)
	return user, err
}

func bumpUserRevocationMarker(tx *gorm.DB, userID int, now time.Time) (int64, error) {
	marker, version, err := readUserRevocationMarker(tx, userID)
	if err != nil {
		return 0, err
	}
	if version == math.MaxInt64 {
		return 0, credentialStoreError{errors.New("account revocation marker exhausted")}
	}
	version++
	familyID := revocationFamilyPrefix + strconv.FormatInt(version, 10)
	// This row is a permanent generation record, not refresh history.
	// Any future session cleanup must exclude revocation markers.
	var result *gorm.DB
	if marker == nil {
		result = tx.Create(&AuthSession{
			UserID: userID, FamilyID: familyID, TokenHash: userRevocationMarkerHash(userID),
			ExpiresAt: revocationMarkerExpiry, RevokedAt: &now, CreatedAt: now,
			CreationIP: revocationMarkerIP, UserAgentHash: strings.Repeat("0", 64),
		})
	} else {
		result = tx.Model(&AuthSession{}).Where("id = ?", marker.ID).Update("family_id", familyID)
	}
	if result.Error != nil {
		return 0, credentialStoreError{result.Error}
	}
	if result.RowsAffected != 1 {
		return 0, credentialStoreError{errors.New("account revocation marker not written")}
	}
	return version, nil
}

// revokeUserCredentialsTx applies the caller's account mutation and revokes
// both management credentials and refresh sessions while holding the user row.
func revokeUserCredentialsTx(tx *gorm.DB, user *User, updates map[string]any, now time.Time) error {
	tx = silentCredentialDB(tx)
	now = now.UTC()
	version, err := bumpUserRevocationMarker(tx, user.Id, now)
	if err != nil {
		return err
	}
	updates["access_token"] = nil
	if err := tx.Model(&User{}).Where("id = ?", user.Id).Updates(updates).Error; err != nil {
		return credentialStoreError{err}
	}
	if err := tx.Model(&AuthSession{}).
		Where("user_id = ? AND revoked_at IS NULL", user.Id).
		Update("revoked_at", now).Error; err != nil {
		return credentialStoreError{err}
	}
	user.AccessToken = nil
	user.SessionVersion = version
	return nil
}

func invalidateUserCredentialCache(userID int) {
	if err := invalidateUserCache(userID); err != nil {
		common.SysLog(fmt.Sprintf("failed to invalidate user cache after credential change for user %d: %v", userID, err))
	}
}

// SetManagementAccessToken only writes the token column, and only for the
// account version authorized to issue it.
func SetManagementAccessToken(userID int, sessionVersion int64, token string) error {
	unlock := lockStaffRoleSQLite()
	defer unlock()
	return silentCredentialDB(DB).Transaction(func(tx *gorm.DB) error {
		user, err := LockUserSessionState(tx, userID)
		if errors.Is(err, gorm.ErrRecordNotFound) ||
			(err == nil && (user.SessionVersion != sessionVersion || user.Status != common.UserStatusEnabled)) {
			return ErrUserCredentialsChanged
		}
		if err != nil {
			return err
		}
		if err := tx.Model(&User{}).Where("id = ?", userID).Update("access_token", token).Error; err != nil {
			return credentialStoreError{err}
		}
		return nil
	})
}
