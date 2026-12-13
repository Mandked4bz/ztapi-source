package controller

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func TestZTAPISelfPasswordChangeKeepsAccountLoginCompatible(t *testing.T) {
	db := setupZTAPIAuthControllerTest(t)
	engine := newZTAPIUserPasswordEngine()
	currentPassword := "current-password-12345678901234567890"
	user := createZTAPIPasswordUser(t, db, "self-password", currentPassword, common.RoleCommonUser)
	managementToken := seedUserManagementCredential(t, db, user.Id)
	login := loginZTAPIPasswordUser(t, engine, user.Username, currentPassword)
	assertManagementCredentialStatus(t, engine, user.Id, managementToken, http.StatusNoContent)

	response := performZTAPIUserPasswordRequest(
		engine,
		http.MethodPut,
		"/user/self",
		login.Data.AccessToken,
		login.Data.User.ID,
		fmt.Sprintf(`{"username":"self-password","display_name":"Self Password","original_password":%q,"password":"replacement-password-456"}`, currentPassword),
	)
	assertZTAPIPasswordUpdateSucceeded(t, response)
	assertZTAPIStoredPassword(t, db, user.Id, "replacement-password-456")
	assertUserCredentialsRevoked(t, db, user.Id, managementToken)
	assertManagementCredentialStatus(t, engine, user.Id, managementToken, http.StatusUnauthorized)
	assertManagementCredentialStatus(t, engine, user.Id, login.Data.AccessToken, http.StatusUnauthorized)
	assertZTAPIPasswordLoginRejected(t, engine, user.Username, currentPassword)
	loginZTAPIPasswordUser(t, engine, user.Username, "replacement-password-456")
}

func TestManagementTokenIssuanceRejectsOlderAuthenticatedSnapshot(t *testing.T) {
	db := setupZTAPIAuthControllerTest(t)
	engine := newZTAPIUserPasswordEngine()
	user := createZTAPIPasswordUser(t, db, "management-version", "original-password", common.RoleCommonUser)
	login := loginZTAPIPasswordUser(t, engine, user.Username, "original-password")
	replacementHash, err := service.HashZTAPIPassword("replacement-password")
	if err != nil {
		t.Fatal(err)
	}
	const newToken = "test-current-management-token"
	engine.GET("/management-token-during-reset", middleware.UserAuth(), func(c *gin.Context) {
		current, err := model.ResetZTAPIUserPasswordByAdmin(user.Id, user.Id+1, common.RoleRootUser, replacementHash, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if err := model.SetManagementAccessToken(user.Id, current.SessionVersion, newToken); err != nil {
			t.Fatal(err)
		}
	}, GenerateAccessToken)
	engine.GET("/management-token", middleware.UserAuth(), GenerateAccessToken)

	response := performZTAPIUserPasswordRequest(engine, http.MethodGet, "/management-token-during-reset", login.Data.AccessToken, user.Id, "")
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("issuance from pre-reset identity = %d, want 401", response.Code)
	}
	var stored model.User
	if err := db.First(&stored, user.Id).Error; err != nil {
		t.Fatal(err)
	}
	if stored.GetAccessToken() != newToken || stored.Password != replacementHash {
		t.Fatal("issuance from stale identity overwrote a current credential")
	}
	currentLogin := loginZTAPIPasswordUser(t, engine, user.Username, "replacement-password")
	response = performZTAPIUserPasswordRequest(engine, http.MethodGet, "/management-token", currentLogin.Data.AccessToken, user.Id, "")
	assertZTAPIPasswordUpdateSucceeded(t, response)
}

func TestZTAPIAdministratorPasswordChangeKeepsTargetLoginCompatible(t *testing.T) {
	db := setupZTAPIAuthControllerTest(t)
	if err := db.AutoMigrate(&model.Log{}); err != nil {
		t.Fatal(err)
	}
	engine := newZTAPIUserPasswordEngine()
	root := createZTAPIPasswordUser(t, db, "password-root", "root-password-123", common.RoleRootUser)
	target := createZTAPIPasswordUser(t, db, "password-target", "target-password-123", common.RoleCommonUser)
	managementToken := seedUserManagementCredential(t, db, target.Id)
	loginZTAPIPasswordUser(t, engine, target.Username, "target-password-123")
	login := loginZTAPIPasswordUser(t, engine, root.Username, "root-password-123")
	body := fmt.Sprintf(
		`{"id":%d,"username":"password-target","display_name":"Password Target","role":%d,"group":"default","password":"target-replacement-456"}`,
		target.Id,
		common.RoleCommonUser,
	)
	response := performZTAPIUserPasswordRequest(
		engine,
		http.MethodPut,
		"/user/",
		login.Data.AccessToken,
		login.Data.User.ID,
		body,
	)
	assertZTAPIPasswordUpdateSucceeded(t, response)
	assertZTAPIStoredPassword(t, db, target.Id, "target-replacement-456")
	assertUserCredentialsRevoked(t, db, target.Id, managementToken)
	assertZTAPIPasswordLoginRejected(t, engine, target.Username, "target-password-123")
	loginZTAPIPasswordUser(t, engine, target.Username, "target-replacement-456")
}

func TestZTAPIAdministratorCreatedUserCanLogin(t *testing.T) {
	db := setupZTAPIAuthControllerTest(t)
	if err := db.AutoMigrate(&model.Log{}); err != nil {
		t.Fatal(err)
	}
	engine := newZTAPIUserPasswordEngine()
	root := createZTAPIPasswordUser(t, db, "create-root", "root-password-123", common.RoleRootUser)
	rootLogin := loginZTAPIPasswordUser(t, engine, root.Username, "root-password-123")
	password := "managed-password-12345678901234567890"

	response := performZTAPIUserPasswordRequest(
		engine,
		http.MethodPost,
		"/user/",
		rootLogin.Data.AccessToken,
		rootLogin.Data.User.ID,
		fmt.Sprintf(`{"username":"managed-user","display_name":"Managed User","role":%d,"password":%q}`, common.RoleCommonUser, password),
	)
	assertZTAPIPasswordUpdateSucceeded(t, response)

	var created model.User
	if err := db.Where("username = ?", "managed-user").First(&created).Error; err != nil {
		t.Fatal(err)
	}
	if created.DisplayName != "Managed User" || created.Role != common.RoleCommonUser {
		t.Fatalf("created user fields = display_name %q role %d", created.DisplayName, created.Role)
	}
	if created.Status != common.UserStatusEnabled || created.Group != "default" {
		t.Fatalf("created user defaults = status %d group %q", created.Status, created.Group)
	}
	if created.GetSetting().SidebarModules == "" {
		t.Fatal("created user is missing the role-based sidebar configuration")
	}
	assertZTAPIStoredPassword(t, db, created.Id, password)
	loginZTAPIPasswordUser(t, engine, created.Username, password)
}

func TestLegacyPasswordChangeMigratesToArgon2id(t *testing.T) {
	currentHash, err := common.Password2Hash("legacy-password")
	if err != nil {
		t.Fatal(err)
	}
	updatedHash, err := encodeUpdatedPassword(currentHash, "legacy-replacement")
	if err != nil {
		t.Fatal(err)
	}
	if !service.VerifyZTAPIPassword("legacy-replacement", updatedHash) {
		t.Fatal("legacy password update did not generate a verifiable Argon2id hash")
	}
}

func TestZTAPIFirstPasswordPreservesProfileAndEnablesLogin(t *testing.T) {
	db := setupZTAPIAuthControllerTest(t)
	engine := newZTAPIUserPasswordEngine()
	user := model.User{Username: "first-password-username", DisplayName: "Original profile", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, Group: "default", AffCode: "first-password"}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	managementToken := seedUserManagementCredential(t, db, user.Id)
	assertHasPassword := func(token string, expected bool) {
		t.Helper()
		res := performZTAPIUserPasswordRequest(engine, http.MethodGet, "/user/self", token, user.Id, "")
		var body struct {
			Success bool           `json:"success"`
			Data    map[string]any `json:"data"`
		}
		if err := common.Unmarshal(res.Body.Bytes(), &body); err != nil || !body.Success || body.Data["has_password"] != expected {
			t.Fatalf("expected has_password=%v with a successful profile response", expected)
		}
		if _, present := body.Data["password"]; present {
			t.Fatal("self profile exposed password data")
		}
	}
	assertHasPassword(managementToken, false)
	short := performZTAPIUserPasswordRequest(engine, http.MethodPut, "/user/self", managementToken, user.Id, `{"password":"too short"}`)
	if bytes.Contains(short.Body.Bytes(), []byte(`"success":true`)) {
		t.Fatal("first password accepted a value rejected by registration")
	}
	assertHasPassword(managementToken, false)
	const password = "new-sign-in-password"
	res := performZTAPIUserPasswordRequest(engine, http.MethodPut, "/user/self", managementToken, user.Id,
		fmt.Sprintf(`{"password":%q}`, password))
	assertZTAPIPasswordUpdateSucceeded(t, res)
	assertZTAPIStoredPassword(t, db, user.Id, password)
	assertUserCredentialsRevoked(t, db, user.Id, managementToken)
	login := loginZTAPIPasswordUser(t, engine, user.Username, password)
	assertHasPassword(login.Data.AccessToken, true)
	var saved model.User
	if err := db.First(&saved, user.Id).Error; err != nil || saved.Username != user.Username || saved.DisplayName != user.DisplayName {
		t.Fatal("password-only form modified profile fields")
	}
}

func newZTAPIUserPasswordEngine() *gin.Engine {
	engine := newZTAPIAuthControllerEngine()
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("ztapi-password-test"))))
	engine.GET("/user/self", middleware.UserAuth(), GetSelf)
	engine.PUT("/user/self", middleware.UserAuth(), UpdateSelf)
	engine.PUT("/user/", middleware.AdminAuth(), UpdateUser)
	engine.POST("/user/", middleware.AdminAuth(), CreateUser)
	engine.GET("/session-probe", middleware.UserAuth(), func(c *gin.Context) { c.Status(http.StatusNoContent) })
	return engine
}

func seedUserManagementCredential(t *testing.T, db *gorm.DB, userID int) string {
	t.Helper()
	token := fmt.Sprintf("local-management-token-%d", userID)
	if err := db.Model(&model.User{}).Where("id = ?", userID).
		Update("access_token", token).Error; err != nil {
		t.Fatal(err)
	}
	current, err := model.ValidateAccessToken("Bearer " + token)
	if err != nil || current == nil || current.Id != userID {
		t.Fatalf("management token did not authenticate before mutation: %v", err)
	}
	return token
}

func assertUserCredentialsRevoked(t *testing.T, db *gorm.DB, userID int, token string) {
	t.Helper()
	user, err := model.GetUserWithSessionVersion(userID, false)
	if err != nil {
		t.Fatal(err)
	}
	if user.AccessToken != nil || user.SessionVersion != 1 {
		t.Fatalf("management token cleared = %v, version = %d, want true and 1", user.AccessToken == nil, user.SessionVersion)
	}
	if authenticated, err := model.ValidateAccessToken("Bearer " + token); err != nil || authenticated != nil {
		t.Fatalf("old management token accepted = %v, error = %v", authenticated != nil, err)
	}
	var active int64
	if err := db.Model(&model.AuthSession{}).Where("user_id = ? AND revoked_at IS NULL", userID).Count(&active).Error; err != nil {
		t.Fatal(err)
	}
	if active != 0 {
		t.Fatalf("%d refresh sessions survived credential revocation", active)
	}
}

func assertManagementCredentialStatus(t *testing.T, engine *gin.Engine, userID int, token string, wantStatus int) {
	t.Helper()
	response := performZTAPIUserPasswordRequest(engine, http.MethodGet, "/session-probe", token, userID, "")
	if response.Code != wantStatus {
		t.Fatalf("management credential probe status = %d, want %d", response.Code, wantStatus)
	}
}

func createZTAPIPasswordUser(t *testing.T, db *gorm.DB, username, password string, role int) model.User {
	t.Helper()
	encoded, err := service.HashZTAPIPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	user, err := model.CreateZTAPIUserWithEncodedPassword(username, encoded)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&model.User{}).Where("id = ?", user.Id).Update("role", role).Error; err != nil {
		t.Fatal(err)
	}
	user.Role = role
	return *user
}

func loginZTAPIPasswordUser(t *testing.T, engine *gin.Engine, username, password string) ztAPIAuthResponse {
	t.Helper()
	response := performZTAPIAuthRequest(
		t,
		engine,
		http.MethodPost,
		"/auth/login",
		fmt.Sprintf(`{"username":%q,"password":%q}`, username, password),
		nil,
	)
	if response.Code != http.StatusOK {
		t.Fatalf("login status = %d, want 200; body=%s", response.Code, response.Body.String())
	}
	decoded := decodeZTAPIAuthResponse(t, response)
	if !decoded.Success || decoded.Data.AccessToken == "" {
		t.Fatalf("login failed: %s", response.Body.String())
	}
	return decoded
}

func assertZTAPIPasswordLoginRejected(t *testing.T, engine *gin.Engine, username, password string) {
	t.Helper()
	response := performZTAPIAuthRequest(
		t,
		engine,
		http.MethodPost,
		"/auth/login",
		fmt.Sprintf(`{"username":%q,"password":%q}`, username, password),
		nil,
	)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("old password status = %d, want 401; body=%s", response.Code, response.Body.String())
	}
}

func performZTAPIUserPasswordRequest(engine *gin.Engine, method, target, token string, userID int, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, target, bytes.NewBufferString(body))
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("New-API-User", fmt.Sprintf("%d", userID))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	return recorder
}

func assertZTAPIPasswordUpdateSucceeded(t *testing.T, recorder *httptest.ResponseRecorder) {
	t.Helper()
	var response struct {
		Success bool   `json:"success"`
		Message string `json:"message"`
	}
	if err := common.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode password response: %v; body=%s", err, recorder.Body.String())
	}
	if recorder.Code != http.StatusOK || !response.Success {
		t.Fatalf("password update failed: status=%d response=%#v", recorder.Code, response)
	}
}

func assertZTAPIStoredPassword(t *testing.T, db *gorm.DB, userID int, password string) {
	t.Helper()
	var persisted model.User
	if err := db.First(&persisted, userID).Error; err != nil {
		t.Fatal(err)
	}
	if !service.VerifyZTAPIPassword(password, persisted.Password) {
		t.Fatal("updated password is not stored as a ZTAPI-compatible Argon2id hash")
	}
}
