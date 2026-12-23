package controller

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func ZTAPIPortalNoStore(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
	c.Next()
}

// Accept exactly one JSON member; duplicate keys must not select a different target.
func portalJSONValue(c *gin.Context, key string) (string, bool) {
	media, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || media != "application/json" {
		return "", false
	}
	dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, 1024))
	start, err := dec.Token()
	if err != nil || start != json.Delim('{') {
		return "", false
	}
	name, err := dec.Token()
	if err != nil || name != key {
		return "", false
	}
	var value string
	if err := dec.Decode(&value); err != nil {
		return "", false
	}
	end, err := dec.Token()
	if err != nil || end != json.Delim('}') {
		return "", false
	}
	_, err = dec.Token()
	return value, err == io.EOF
}

func portalError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrPortalHandoffInvalid):
		writeZTAPIAuthError(c, http.StatusUnauthorized, "invalid portal handoff")
	case errors.Is(err, service.ErrPortalHandoffLimited):
		c.Header("Retry-After", "60")
		writeZTAPIAuthError(c, http.StatusTooManyRequests, "rate limited")
	default:
		writeZTAPIAuthError(c, http.StatusServiceUnavailable, "portal handoff unavailable")
	}
}

func ZTAPIIssuePortalHandoff(c *gin.Context) {
	userID := c.GetInt("id")
	version := c.GetInt64(model.SessionVersionKey)
	values := c.Request.Header.Values("New-Api-User")
	if userID <= 0 || c.GetInt("status") != common.UserStatusEnabled ||
		len(values) != 1 || values[0] != strconv.Itoa(userID) || c.GetBool("ztapi_portal_session") {
		writeZTAPIAuthError(c, http.StatusUnauthorized, "unauthorized")
		return
	}
	if err := service.LimitPortalHandoff(c.Request.Context(), "issue", c.ClientIP(), userID); err != nil {
		portalError(c, err)
		return
	}
	page, ok := portalJSONValue(c, "page")
	if !ok || !service.ValidPortalPage(page) {
		writeZTAPIAuthError(c, http.StatusBadRequest, "invalid page")
		return
	}
	code, err := service.IssuePortalHandoff(c.Request.Context(), service.PortalHandoff{
		UserID: userID, SessionVersion: version, Page: page,
	})
	if err != nil {
		portalError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"code": code, "expires_in": 30, "page": page}})
}

func ZTAPIExchangePortalHandoff(c *gin.Context) {
	host := strings.ToLower(c.Request.Host)
	origins := c.Request.Header.Values("Origin")
	if (host != "ztapi.vip" && host != "www.ztapi.vip") || len(origins) != 1 || origins[0] != "https://"+host {
		writeZTAPIAuthError(c, http.StatusForbidden, "invalid origin")
		return
	}
	if err := service.LimitPortalHandoff(c.Request.Context(), "exchange", c.ClientIP(), 0); err != nil {
		portalError(c, err)
		return
	}
	code, ok := portalJSONValue(c, "code")
	if !ok || !service.ValidPortalCode(code) {
		writeZTAPIAuthError(c, http.StatusBadRequest, "invalid portal handoff")
		return
	}
	handoff, err := service.ConsumePortalHandoff(c.Request.Context(), code)
	if err != nil {
		portalError(c, err)
		return
	}
	user, err := model.GetUserWithSessionVersion(handoff.UserID, false)
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && (!user.CanAccessConsoleSelfService() ||
		user.Status != common.UserStatusEnabled || user.SessionVersion != handoff.SessionVersion)) {
		writeZTAPIAuthError(c, http.StatusForbidden, "account unavailable")
		return
	}
	if err != nil {
		portalError(c, err)
		return
	}
	now := time.Now().UTC()
	// Revoke only the old browser cookie's family, never all desktop sessions.
	if old, err := c.Cookie(ztAPIRefreshCookieName); err == nil && old != "" {
		if err := service.RevokeZTAPISessionFamily(old, now); err != nil {
			portalError(c, err)
			return
		}
	}
	tokens, err := service.CreateZTAPIPortalSession(user.Id, handoff.SessionVersion, c.ClientIP(), c.Request.UserAgent(), now)
	if errors.Is(err, model.ErrUserCredentialsChanged) {
		writeZTAPIAuthError(c, http.StatusForbidden, "account unavailable")
		return
	}
	if err != nil {
		portalError(c, err)
		return
	}
	tokens.Page = handoff.Page
	setZTAPISessionCookie(c, tokens)
	writeZTAPIAuthSuccess(c, tokens, user)
}
