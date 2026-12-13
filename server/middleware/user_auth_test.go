package middleware

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/golang-jwt/jwt/v5"
	"gorm.io/gorm"
)

func TestUserAuthSessionVersionsAcrossRevocation(t *testing.T) {
	originalDB, originalLogDB := model.DB, model.LOG_DB
	fixture := setupRelaySecurityFixture(t, "gpt-test")
	t.Cleanup(func() { model.DB, model.LOG_DB = originalDB, originalLogDB })
	if err := fixture.db.AutoMigrate(&model.AuthSession{}); err != nil {
		t.Fatal(err)
	}
	const signingKey = "local-session-version-test-signing-key"
	if err := service.ConfigureZTAPISessionSigningKey(signingKey); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	user := fixture.user
	userID := fmt.Sprint(user.Id)
	legacyJWT, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.RegisteredClaims{
		Issuer: "ztapi", Subject: userID, ID: "legacy-test-session",
		IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(now.Add(time.Minute)),
	}).SignedString([]byte(signingKey))
	if err != nil {
		t.Fatal(err)
	}
	initial, err := service.CreateZTAPISession(user.Id, 0, "192.0.2.10", "initial", now)
	if err != nil {
		t.Fatal(err)
	}

	engine := gin.New()
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("local-cookie-version-test-key"))))
	makeCookie := func(version *int64) *http.Cookie {
		t.Helper()
		cookieEngine := gin.New()
		cookieEngine.Use(sessions.Sessions("session", cookie.NewStore([]byte("local-cookie-version-test-key"))))
		cookieEngine.GET("/", func(c *gin.Context) {
			s := sessions.Default(c)
			s.Set("id", user.Id)
			s.Set("username", user.Username)
			s.Set("role", user.Role)
			s.Set("status", common.UserStatusEnabled)
			s.Set(SecureVerificationSessionKey, now.Unix())
			if version != nil {
				s.Set(model.SessionVersionKey, *version)
			}
			if err := s.Save(); err != nil {
				t.Fatal(err)
			}
		})
		rec := httptest.NewRecorder()
		cookieEngine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		return rec.Result().Cookies()[0]
	}
	endpoint := func(c *gin.Context) { c.Status(http.StatusNoContent) }
	engine.GET("/cookie-or-bearer", UserAuth(), func(c *gin.Context) {
		if c.GetBool("use_access_token") && sessions.Default(c).Get(SecureVerificationSessionKey) != nil {
			t.Fatal("bearer authentication inherited stale cookie verification")
		}
		endpoint(c)
	})
	engine.GET("/bearer", ZTAPIUserAuth(), endpoint)
	engine.GET("/api-key-or-cookie", TokenOrUserAuth(), endpoint)
	expect := func(path, bearer string, cookie *http.Cookie, status int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("New-Api-User", userID)
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatalf("%s status = %d, want %d; body=%s", path, rec.Code, status, rec.Body.String())
		}
	}
	legacyCookie, initialCookie := makeCookie(nil), makeCookie(&initial.SessionVersion)
	expect("/cookie-or-bearer", "", legacyCookie, http.StatusNoContent)
	expect("/cookie-or-bearer", "", initialCookie, http.StatusNoContent)
	for _, path := range []string{"/cookie-or-bearer", "/bearer"} {
		expect(path, legacyJWT, nil, http.StatusNoContent)
		expect(path, initial.AccessToken, nil, http.StatusNoContent)
	}

	currentUser, err := model.ResetZTAPIUserPasswordByAdmin(user.Id, user.Id+1, common.RoleRootUser, "reset-encoded", now)
	if err != nil {
		t.Fatal(err)
	}
	fresh, err := service.CreateZTAPISession(user.Id, currentUser.SessionVersion, "192.0.2.10", "fresh", now)
	if err != nil {
		t.Fatal(err)
	}
	expect("/cookie-or-bearer", "", legacyCookie, http.StatusUnauthorized)
	expect("/cookie-or-bearer", "", initialCookie, http.StatusUnauthorized)
	expect("/cookie-or-bearer", "", makeCookie(&fresh.SessionVersion), http.StatusNoContent)
	expect("/api-key-or-cookie", "", legacyCookie, http.StatusUnauthorized)
	expect("/api-key-or-cookie", fixture.plaintext, legacyCookie, http.StatusNoContent)
	for _, path := range []string{"/cookie-or-bearer", "/bearer"} {
		expect(path, legacyJWT, nil, http.StatusUnauthorized)
		expect(path, initial.AccessToken, nil, http.StatusUnauthorized)
		expect(path, fresh.AccessToken, nil, http.StatusNoContent)
	}
	expect("/cookie-or-bearer", initial.AccessToken, legacyCookie, http.StatusUnauthorized)
	expect("/cookie-or-bearer", fresh.AccessToken, legacyCookie, http.StatusNoContent)
}

func TestUserAuthAcceptsLoginJWTWithoutLegacyHeadersAndLoadsCurrentUser(t *testing.T) {
	db, user := setupZTAPIUserAuthTest(t)
	token, err := service.IssueZTAPIAccessToken(user.Id, time.Now().UTC())
	if err != nil {
		t.Fatalf("issue access token: %v", err)
	}
	if err := db.Model(user).Updates(map[string]any{
		"role":   common.RoleAdminUser,
		"group":  "updated-group",
		"status": common.UserStatusEnabled,
	}).Error; err != nil {
		t.Fatalf("update current user: %v", err)
	}

	var contextValues map[string]any
	engine := gin.New()
	engine.GET("/protected", ZTAPIUserAuth(), func(c *gin.Context) {
		contextValues = make(map[string]any)
		for _, key := range []string{
			"id",
			"username",
			"role",
			"status",
			"group",
			"user_group",
			"use_access_token",
		} {
			value, exists := c.Get(key)
			if !exists {
				t.Fatalf("context key %q is missing", key)
			}
			contextValues[key] = value
		}
		c.Status(http.StatusNoContent)
	})

	request := httptest.NewRequest(http.MethodGet, "/protected", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204; body=%s", recorder.Code, recorder.Body.String())
	}
	if got := contextValues["id"]; got != user.Id {
		t.Fatalf("context id = %#v, want %d", got, user.Id)
	}
	if got := contextValues["username"]; got != user.Username {
		t.Fatalf("context username = %#v, want %q", got, user.Username)
	}
	if got := contextValues["role"]; got != common.RoleAdminUser {
		t.Fatalf("context role = %#v, want %d", got, common.RoleAdminUser)
	}
	if got := contextValues["status"]; got != common.UserStatusEnabled {
		t.Fatalf("context status = %#v, want %d", got, common.UserStatusEnabled)
	}
	if got := contextValues["group"]; got != "updated-group" {
		t.Fatalf("context group = %#v, want updated-group", got)
	}
	if got := contextValues["user_group"]; got != "updated-group" {
		t.Fatalf("context user_group = %#v, want updated-group", got)
	}
	if got := contextValues["use_access_token"]; got != true {
		t.Fatalf("context use_access_token = %#v, want true", got)
	}
}

func TestUserAuthJWTLoadsCurrentUserGroupForPlaygroundDistribution(t *testing.T) {
	db, user := setupZTAPIUserAuthTest(t)
	token, err := service.IssueZTAPIAccessToken(user.Id, time.Now().UTC())
	if err != nil {
		t.Fatalf("issue access token: %v", err)
	}
	if err := db.Model(user).Update("group", "updated-group").Error; err != nil {
		t.Fatalf("update current user group: %v", err)
	}

	var usingGroup string
	engine := gin.New()
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("playground-group-test"))))
	engine.GET("/playground", UserAuth(), func(c *gin.Context) {
		usingGroup = c.GetString("group")
		c.Status(http.StatusNoContent)
	})

	request := httptest.NewRequest(http.MethodGet, "/playground", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("New-Api-User", fmt.Sprint(user.Id))
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204; body=%s", recorder.Code, recorder.Body.String())
	}
	if usingGroup != "updated-group" {
		t.Fatalf("playground distribution group = %q, want updated-group", usingGroup)
	}
}

func TestUserAuthRejectsMissingOrMalformedBearerAuthorization(t *testing.T) {
	setupZTAPIUserAuthTest(t)
	tests := []string{
		"",
		"Token abc",
		"Bearer",
		"Bearer abc extra",
		"bearer abc",
	}

	for _, authorization := range tests {
		t.Run(authorization, func(t *testing.T) {
			nextCalled := false
			engine := gin.New()
			engine.GET("/protected", ZTAPIUserAuth(), func(c *gin.Context) {
				nextCalled = true
				c.Status(http.StatusNoContent)
			})
			request := httptest.NewRequest(http.MethodGet, "/protected", nil)
			if authorization != "" {
				request.Header.Set("Authorization", authorization)
			}
			recorder := httptest.NewRecorder()

			engine.ServeHTTP(recorder, request)

			if recorder.Code != http.StatusUnauthorized {
				t.Fatalf("status = %d, want 401; body=%s", recorder.Code, recorder.Body.String())
			}
			if nextCalled {
				t.Fatal("protected handler ran for malformed authorization")
			}
			if strings.Contains(recorder.Body.String(), "abc") {
				t.Fatalf("response leaked presented credential: %s", recorder.Body.String())
			}
		})
	}
}

func TestUserAuthRejectsDisabledDeletedAndMissingUsers(t *testing.T) {
	db, user := setupZTAPIUserAuthTest(t)
	now := time.Now().UTC()
	validToken, err := service.IssueZTAPIAccessToken(user.Id, now)
	if err != nil {
		t.Fatalf("issue valid access token: %v", err)
	}
	missingToken, err := service.IssueZTAPIAccessToken(user.Id+1000, now)
	if err != nil {
		t.Fatalf("issue missing-user access token: %v", err)
	}

	assertZTAPIUserAuthStatus(t, validToken, http.StatusNoContent)
	if err := db.Model(user).Update("status", common.UserStatusDisabled).Error; err != nil {
		t.Fatalf("disable user: %v", err)
	}
	assertZTAPIUserAuthStatus(t, validToken, http.StatusUnauthorized)
	if err := db.Model(user).Update("status", common.UserStatusEnabled).Error; err != nil {
		t.Fatalf("enable user: %v", err)
	}
	if err := db.Delete(user).Error; err != nil {
		t.Fatalf("delete user: %v", err)
	}
	assertZTAPIUserAuthStatus(t, validToken, http.StatusUnauthorized)
	assertZTAPIUserAuthStatus(t, missingToken, http.StatusUnauthorized)
}

func setupZTAPIUserAuthTest(t *testing.T) (*gorm.DB, *model.User) {
	t.Helper()

	gin.SetMode(gin.TestMode)
	originalDB := model.DB
	originalLogDB := model.LOG_DB
	originalSQLite := common.UsingSQLite
	originalMySQL := common.UsingMySQL
	originalPostgreSQL := common.UsingPostgreSQL
	originalRedisEnabled := common.RedisEnabled
	originalMemoryCacheEnabled := common.MemoryCacheEnabled
	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false
	common.RedisEnabled = false
	common.MemoryCacheEnabled = false
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", strings.ReplaceAll(t.Name(), "/", "_"))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatalf("access sqlite connection: %v", err)
	}
	model.DB = db
	model.LOG_DB = db
	if err := db.AutoMigrate(&model.User{}, &model.AuthSession{}); err != nil {
		t.Fatalf("migrate users: %v", err)
	}
	t.Cleanup(func() {
		_ = sqlDB.Close()
		model.DB = originalDB
		model.LOG_DB = originalLogDB
		common.UsingSQLite = originalSQLite
		common.UsingMySQL = originalMySQL
		common.UsingPostgreSQL = originalPostgreSQL
		common.RedisEnabled = originalRedisEnabled
		common.MemoryCacheEnabled = originalMemoryCacheEnabled
	})
	if err := service.ConfigureZTAPISessionSigningKey("0123456789abcdef0123456789abcdef"); err != nil {
		t.Fatalf("configure session key: %v", err)
	}
	user := &model.User{
		Username: "auth-user-" + strings.ReplaceAll(t.Name(), "/", "-"),
		Password: "not-used",
		Role:     common.RoleCommonUser,
		Status:   common.UserStatusEnabled,
		Group:    "default",
	}
	if err := db.Create(user).Error; err != nil {
		t.Fatalf("create user: %v", err)
	}
	return db, user
}

func assertZTAPIUserAuthStatus(t *testing.T, token string, wantStatus int) {
	t.Helper()
	engine := gin.New()
	engine.GET("/protected", ZTAPIUserAuth(), func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})
	request := httptest.NewRequest(http.MethodGet, "/protected", nil)
	request.Header.Set("Authorization", "Bearer "+token)
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	if recorder.Code != wantStatus {
		t.Fatalf("status = %d, want %d; body=%s", recorder.Code, wantStatus, recorder.Body.String())
	}
}
