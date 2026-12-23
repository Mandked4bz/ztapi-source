package service

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/golang-jwt/jwt/v5"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	gormlogger "gorm.io/gorm/logger"
)

const (
	ztAPIAccessTokenLifetime   = 15 * time.Minute
	ztAPIRefreshTokenLifetime  = 30 * 24 * time.Hour
	ztAPIAccessTokenExpiresIn  = 900
	ztAPISessionIssuer         = "ztapi"
	refreshFamilyVersionPrefix = "z1:"
	portalFamilyPrefix         = "p1:"
	portalSessionLifetime      = 2 * time.Hour
)

var (
	ErrZTAPIRefreshInvalid = errors.New("refresh token invalid")
	ErrZTAPIRefreshReplay  = errors.New("refresh token replay detected")
	ErrZTAPIRefreshExpired = errors.New("refresh token expired")
	ErrZTAPIRefreshRevoked = errors.New("refresh token revoked")
	errZTAPISigningKey     = errors.New("ZTAPI_SESSION_SIGNING_KEY must contain at least 32 bytes")

	ztAPISigningKeyMu sync.RWMutex
	ztAPISigningKey   []byte
)

type ZTAPIAccessClaims struct {
	jwt.RegisteredClaims
	SessionVersion *int64 `json:"session_version,omitempty"`
	PortalFamily   string `json:"portal_family,omitempty"`
}

func (c *ZTAPIAccessClaims) MatchesSessionVersion(current int64) bool {
	if c.SessionVersion == nil {
		return current == 0
	}
	return *c.SessionVersion == current
}

type ZTAPISessionTokens struct {
	UserID         int
	SessionVersion int64
	AccessToken    string
	RefreshToken   string
	ExpiresIn      int
	Ephemeral      bool
	Page           string
}

func ConfigureZTAPISessionSigningKey(raw string) error {
	if len([]byte(raw)) < 32 {
		return errZTAPISigningKey
	}
	key := append([]byte(nil), []byte(raw)...)
	ztAPISigningKeyMu.Lock()
	ztAPISigningKey = key
	ztAPISigningKeyMu.Unlock()
	return nil
}

func ConfigureZTAPISessionSigningKeyFromEnv() error {
	return ConfigureZTAPISessionSigningKey(os.Getenv("ZTAPI_SESSION_SIGNING_KEY"))
}

func IssueZTAPIAccessToken(userID int, now time.Time) (string, error) {
	return issueZTAPIAccessToken(userID, 0, now)
}

func issueZTAPIAccessToken(userID int, sessionVersion int64, now time.Time) (string, error) {
	return issueZTAPIAccessTokenUntil(userID, sessionVersion, now, now.Add(ztAPIAccessTokenLifetime), "")
}

func issueZTAPIAccessTokenUntil(userID int, sessionVersion int64, now, expires time.Time, portalFamily string) (string, error) {
	if userID <= 0 || sessionVersion < 0 {
		return "", errors.New("invalid access-token subject")
	}
	key, err := currentZTAPISigningKey()
	if err != nil {
		return "", err
	}
	jti, err := randomBase64URL(16)
	if err != nil {
		return "", fmt.Errorf("generate access-token ID: %w", err)
	}
	now = now.UTC()
	claims := ZTAPIAccessClaims{
		SessionVersion: &sessionVersion,
		PortalFamily:   portalFamily,
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    ztAPISessionIssuer,
			Subject:   strconv.Itoa(userID),
			ID:        jti,
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(expires),
		},
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(key)
}

func ParseZTAPIAccessToken(raw string, now time.Time) (*ZTAPIAccessClaims, error) {
	key, err := currentZTAPISigningKey()
	if err != nil {
		return nil, err
	}
	claims := &ZTAPIAccessClaims{}
	token, err := jwt.ParseWithClaims(
		raw,
		claims,
		func(token *jwt.Token) (any, error) {
			if token.Method != jwt.SigningMethodHS256 {
				return nil, errors.New("invalid access-token signing algorithm")
			}
			return key, nil
		},
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(ztAPISessionIssuer),
		jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(),
		jwt.WithTimeFunc(func() time.Time { return now.UTC() }),
	)
	if err != nil || !token.Valid {
		return nil, errors.New("invalid access token")
	}
	userID, err := strconv.Atoi(claims.Subject)
	if err != nil || userID <= 0 || claims.ID == "" || claims.IssuedAt == nil || claims.ExpiresAt == nil ||
		(claims.SessionVersion != nil && *claims.SessionVersion < 0) {
		return nil, errors.New("invalid access-token claims")
	}
	if claims.PortalFamily != "" {
		version, deadline, valid := portalFamilyMetadata(claims.PortalFamily)
		if !valid || !claims.MatchesSessionVersion(version) || !deadline.After(now) || claims.ExpiresAt.After(deadline) {
			return nil, errors.New("invalid portal session")
		}
		var active model.AuthSession
		if err := silentZTAPISessionDB(model.DB).Select("id").Where(
			"family_id = ? AND user_id = ? AND used_at IS NULL AND revoked_at IS NULL AND expires_at > ?",
			claims.PortalFamily, userID, now.UTC()).Take(&active).Error; err != nil {
			return nil, errors.New("invalid portal session")
		}
	}
	return claims, nil
}

func CreateZTAPISession(userID int, expectedVersion int64, clientIP string, userAgent string, now time.Time) (ZTAPISessionTokens, error) {
	return createZTAPISession(userID, expectedVersion, clientIP, userAgent, now, false)
}

func CreateZTAPIPortalSession(userID int, expectedVersion int64, clientIP string, userAgent string, now time.Time) (ZTAPISessionTokens, error) {
	return createZTAPISession(userID, expectedVersion, clientIP, userAgent, now, true)
}

func createZTAPISession(userID int, expectedVersion int64, clientIP string, userAgent string, now time.Time, ephemeral bool) (ZTAPISessionTokens, error) {
	if userID <= 0 {
		return ZTAPISessionTokens{}, errors.New("invalid session user")
	}
	if expectedVersion < 0 {
		return ZTAPISessionTokens{}, model.ErrUserCredentialsChanged
	}
	familyRandom, err := randomBase64URL(16)
	if err != nil {
		return ZTAPISessionTokens{}, fmt.Errorf("generate session family: %w", err)
	}
	familyID := refreshFamilyVersionPrefix + strconv.FormatInt(expectedVersion, 10) + ":" + familyRandom
	if ephemeral {
		familyID = portalFamilyPrefix + strconv.FormatInt(expectedVersion, 10) + ":" + strconv.FormatInt(now.Add(portalSessionLifetime).Unix(), 10) + ":" + familyRandom
	}
	return retryZTAPISessionSQLite(func() (ZTAPISessionTokens, error) {
		return withZTAPISessionTransaction(func(tx *gorm.DB) (ZTAPISessionTokens, error) {
			user, err := model.LockUserSessionState(tx, userID)
			if errors.Is(err, gorm.ErrRecordNotFound) ||
				(err == nil && (user.SessionVersion != expectedVersion || !user.CanAccessConsoleSelfService())) {
				return ZTAPISessionTokens{}, model.ErrUserCredentialsChanged
			}
			if err != nil {
				return ZTAPISessionTokens{}, err
			}
			return createZTAPISessionInFamily(tx, userID, expectedVersion, familyID, clientIP, userAgent, now.UTC())
		})
	})
}

func RotateZTAPISession(refreshToken string, clientIP string, userAgent string, now time.Time) (ZTAPISessionTokens, error) {
	return RotateZTAPISessionForBrowser(refreshToken, clientIP, userAgent, now, 0, false)
}

func RotateZTAPISessionForBrowser(refreshToken string, clientIP string, userAgent string, now time.Time, expectedUser int, requirePortal bool) (ZTAPISessionTokens, error) {
	if !validRefreshToken(refreshToken) {
		return ZTAPISessionTokens{}, ErrZTAPIRefreshInvalid
	}
	tokenHash := sha256Hex(refreshToken)
	return retryZTAPISessionSQLite(func() (ZTAPISessionTokens, error) {
		var owner model.AuthSession
		query := silentZTAPISessionDB(model.DB).Where("token_hash = ?", tokenHash)
		if requirePortal {
			query = query.Select("user_id", "family_id")
		} else {
			query = query.Select("user_id")
		}
		err := query.Take(&owner).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ZTAPISessionTokens{}, ErrZTAPIRefreshInvalid
		}
		if err != nil {
			return ZTAPISessionTokens{}, fmt.Errorf("load refresh session owner: %w", err)
		}
		if (expectedUser != 0 && owner.UserID != expectedUser) || (requirePortal && !strings.HasPrefix(owner.FamilyID, portalFamilyPrefix)) {
			return ZTAPISessionTokens{}, ErrZTAPIRefreshInvalid
		}
		return rotateZTAPISessionOnce(owner.UserID, tokenHash, clientIP, userAgent, now.UTC())
	})
}

func withZTAPISessionTransaction(operation func(*gorm.DB) (ZTAPISessionTokens, error)) (ZTAPISessionTokens, error) {
	var result ZTAPISessionTokens
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		var err error
		result, err = operation(silentZTAPISessionDB(tx))
		return err
	})
	if err != nil {
		return ZTAPISessionTokens{}, err
	}
	return result, nil
}

func retryZTAPISessionSQLite(operation func() (ZTAPISessionTokens, error)) (ZTAPISessionTokens, error) {
	const maxSQLiteAttempts = 50
	for attempt := 0; ; attempt++ {
		tokens, err := operation()
		if err == nil || model.DB.Dialector.Name() != "sqlite" || !isSQLiteBusyError(err) || attempt >= maxSQLiteAttempts-1 {
			return tokens, err
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func RevokeZTAPISessionFamily(refreshToken string, now time.Time) error {
	if !validRefreshToken(refreshToken) {
		return nil
	}
	tokenHash := sha256Hex(refreshToken)
	return model.DB.Transaction(func(tx *gorm.DB) error {
		tx = silentZTAPISessionDB(tx)
		var session model.AuthSession
		err := tx.Where("token_hash = ?", tokenHash).First(&session).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("load session for revocation: %w", err)
		}
		if session.IsRevocationMarker() {
			return nil
		}
		return revokeZTAPISessionFamily(tx, session.FamilyID, now.UTC())
	})
}

func rotateZTAPISessionOnce(userID int, tokenHash string, clientIP string, userAgent string, now time.Time) (ZTAPISessionTokens, error) {
	var outcomeErr error
	result, err := withZTAPISessionTransaction(func(tx *gorm.DB) (ZTAPISessionTokens, error) {
		// Revocation locks the account before writing refresh rows, so rotation
		// takes the same locks in the same order.
		user, err := model.LockUserSessionState(tx, userID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ZTAPISessionTokens{}, ErrZTAPIRefreshRevoked
		}
		if err != nil {
			return ZTAPISessionTokens{}, err
		}
		var session model.AuthSession
		query := tx.Where("token_hash = ? AND user_id = ?", tokenHash, userID)
		if tx.Dialector.Name() != "sqlite" {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := query.Take(&session).Error; errors.Is(err, gorm.ErrRecordNotFound) {
			return ZTAPISessionTokens{}, ErrZTAPIRefreshInvalid
		} else if err != nil {
			return ZTAPISessionTokens{}, fmt.Errorf("load refresh session: %w", err)
		}
		if session.IsRevocationMarker() {
			return ZTAPISessionTokens{}, ErrZTAPIRefreshInvalid
		}
		version, valid := refreshFamilyVersion(session.FamilyID)
		if !valid || version != user.SessionVersion || !user.CanAccessConsoleSelfService() {
			return ZTAPISessionTokens{}, ErrZTAPIRefreshRevoked
		}
		if session.UsedAt != nil || session.RevokedAt != nil || !session.ExpiresAt.After(now) {
			return ZTAPISessionTokens{}, rejectUnclaimedZTAPIRefresh(tx, &session, now, &outcomeErr)
		}
		update := tx.Model(&model.AuthSession{}).
			Where("id = ? AND used_at IS NULL AND revoked_at IS NULL", session.ID).
			Update("used_at", now)
		if update.Error != nil {
			return ZTAPISessionTokens{}, fmt.Errorf("claim refresh session: %w", update.Error)
		}
		if update.RowsAffected != 1 {
			return ZTAPISessionTokens{}, ErrZTAPIRefreshInvalid
		}

		return createZTAPISessionInFamily(
			tx,
			session.UserID,
			version,
			session.FamilyID,
			clientIP,
			userAgent,
			now,
		)
	})
	if err != nil {
		return ZTAPISessionTokens{}, err
	}
	if outcomeErr != nil {
		return ZTAPISessionTokens{}, outcomeErr
	}
	return result, nil
}

func rejectUnclaimedZTAPIRefresh(
	tx *gorm.DB,
	session *model.AuthSession,
	now time.Time,
	outcomeErr *error,
) error {
	switch {
	case session.UsedAt != nil:
		if err := revokeZTAPISessionFamily(tx, session.FamilyID, now); err != nil {
			return err
		}
		*outcomeErr = ErrZTAPIRefreshReplay
	case session.RevokedAt != nil:
		*outcomeErr = ErrZTAPIRefreshRevoked
	case !session.ExpiresAt.After(now):
		*outcomeErr = ErrZTAPIRefreshExpired
	default:
		*outcomeErr = ErrZTAPIRefreshInvalid
	}
	return nil
}

func createZTAPISessionInFamily(
	tx *gorm.DB,
	userID int,
	sessionVersion int64,
	familyID string,
	clientIP string,
	userAgent string,
	now time.Time,
) (ZTAPISessionTokens, error) {
	refreshToken, err := randomBase64URL(32)
	if err != nil {
		return ZTAPISessionTokens{}, fmt.Errorf("generate refresh token: %w", err)
	}
	refreshExpiry := now.Add(ztAPIRefreshTokenLifetime)
	accessExpiry := now.Add(ztAPIAccessTokenLifetime)
	portalFamily := ""
	if strings.HasPrefix(familyID, portalFamilyPrefix) {
		version, deadline, ok := portalFamilyMetadata(familyID)
		if !ok || version != sessionVersion || !deadline.After(now) {
			return ZTAPISessionTokens{}, ErrZTAPIRefreshExpired
		}
		refreshExpiry = deadline
		if deadline.Before(accessExpiry) {
			accessExpiry = deadline
		}
		portalFamily = familyID
	}
	accessToken, err := issueZTAPIAccessTokenUntil(userID, sessionVersion, now, accessExpiry, portalFamily)
	if err != nil {
		return ZTAPISessionTokens{}, err
	}
	session := &model.AuthSession{
		UserID:        userID,
		FamilyID:      familyID,
		TokenHash:     sha256Hex(refreshToken),
		ExpiresAt:     refreshExpiry,
		CreatedAt:     now,
		CreationIP:    clientIP,
		UserAgentHash: sha256Hex(userAgent),
	}
	if err := tx.Create(session).Error; err != nil {
		return ZTAPISessionTokens{}, fmt.Errorf("store refresh session: %w", err)
	}
	return ZTAPISessionTokens{
		UserID:         userID,
		SessionVersion: sessionVersion,
		AccessToken:    accessToken,
		RefreshToken:   refreshToken,
		ExpiresIn:      int(accessExpiry.Unix() - now.Unix()),
		Ephemeral:      portalFamily != "",
	}, nil
}

func revokeZTAPISessionFamily(tx *gorm.DB, familyID string, now time.Time) error {
	if err := tx.Model(&model.AuthSession{}).
		Where("family_id = ? AND revoked_at IS NULL", familyID).
		Update("revoked_at", now).Error; err != nil {
		return fmt.Errorf("revoke refresh-session family: %w", err)
	}
	return nil
}

func currentZTAPISigningKey() ([]byte, error) {
	ztAPISigningKeyMu.RLock()
	defer ztAPISigningKeyMu.RUnlock()
	if len(ztAPISigningKey) < 32 {
		return nil, errZTAPISigningKey
	}
	return append([]byte(nil), ztAPISigningKey...), nil
}

func randomBase64URL(byteLength int) (string, error) {
	value := make([]byte, byteLength)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(value), nil
}

func sha256Hex(value string) string {
	digest := sha256.Sum256([]byte(value))
	return hex.EncodeToString(digest[:])
}

func validRefreshToken(raw string) bool {
	return isCanonicalSessionID(raw, 32)
}

func isCanonicalSessionID(raw string, size int) bool {
	if len(raw) != base64.RawURLEncoding.EncodedLen(size) {
		return false
	}
	decoded, err := base64.RawURLEncoding.Strict().DecodeString(raw)
	return err == nil && len(decoded) == size
}

func refreshFamilyVersion(familyID string) (int64, bool) {
	if strings.HasPrefix(familyID, portalFamilyPrefix) {
		version, _, valid := portalFamilyMetadata(familyID)
		return version, valid
	}
	raw, versioned := strings.CutPrefix(familyID, refreshFamilyVersionPrefix)
	if !versioned {
		return 0, isCanonicalSessionID(familyID, 16)
	}
	versionRaw, suffix, ok := strings.Cut(raw, ":")
	version, err := strconv.ParseInt(versionRaw, 10, 64)
	return version, ok && err == nil && version >= 0 && strconv.FormatInt(version, 10) == versionRaw &&
		isCanonicalSessionID(suffix, 16)
}

func portalFamilyMetadata(familyID string) (int64, time.Time, bool) {
	raw, ok := strings.CutPrefix(familyID, portalFamilyPrefix)
	parts := strings.Split(raw, ":")
	if !ok || len(parts) != 3 || !isCanonicalSessionID(parts[2], 16) {
		return 0, time.Time{}, false
	}
	version, vErr := strconv.ParseInt(parts[0], 10, 64)
	deadline, dErr := strconv.ParseInt(parts[1], 10, 64)
	valid := vErr == nil && dErr == nil && version >= 0 && deadline > 0 &&
		strconv.FormatInt(version, 10) == parts[0] && strconv.FormatInt(deadline, 10) == parts[1]
	return version, time.Unix(deadline, 0).UTC(), valid
}

func isSQLiteBusyError(err error) bool {
	for err != nil {
		message := strings.ToLower(err.Error())
		if strings.Contains(message, "database is locked") || strings.Contains(message, "database table is locked") ||
			strings.Contains(message, "database is busy") {
			return true
		}
		err = errors.Unwrap(err)
	}
	return false
}

func silentZTAPISessionDB(db *gorm.DB) *gorm.DB {
	return db.Session(&gorm.Session{
		Logger: db.Logger.LogMode(gormlogger.Silent),
	})
}
