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
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
)

func newLegacyUserAuthEngine() *gin.Engine {
	engine := gin.New()
	engine.Use(sessions.Sessions("session", cookie.NewStore([]byte("legacy-auth-test"))))
	engine.GET("/protected", UserAuth(), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"success": true})
	})
	return engine
}

// The console only refreshes its session when a request answers 401. An
// expired bearer token that answered 200 left pages showing a load failure the
// visitor could not clear without signing in again.
func TestLegacyUserAuthAnswers401ForAnUnusableBearerToken(t *testing.T) {
	setupZTAPIUserAuthTest(t)
	engine := newLegacyUserAuthEngine()

	request := httptest.NewRequest(http.MethodGet, "/protected", nil)
	request.Header.Set("Authorization", "Bearer expired.or.rotated.token")
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("expired bearer status = %d, want 401; body=%s", recorder.Code, recorder.Body.String())
	}
}

func TestLegacyUserAuthRevokedManagementCredentialsReturn401(t *testing.T) {
	db, user := setupZTAPIUserAuthTest(t)
	if err := db.AutoMigrate(&model.AuthSession{}); err != nil {
		t.Fatal(err)
	}
	engine := newLegacyUserAuthEngine()
	const managementToken = "legacy-access-token-value"
	if err := model.SetManagementAccessToken(user.Id, user.SessionVersion, managementToken); err != nil {
		t.Fatal(err)
	}
	probe := func(token string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodGet, "/protected", nil)
		request.Header.Set("Authorization", token)
		request.Header.Set("New-Api-User", fmt.Sprint(user.Id))
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, request)
		return recorder
	}
	if before := probe(managementToken); before.Code != http.StatusOK || !strings.Contains(before.Body.String(), `"success":true`) {
		t.Fatalf("valid raw credential status = %d; body=%s", before.Code, before.Body.String())
	}
	if _, err := model.ResetZTAPIUserPasswordByAdmin(user.Id, user.Id+1, common.RoleRootUser, "new-encoded", time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{managementToken, "Bearer " + managementToken} {
		after := probe(token)
		if after.Code != http.StatusUnauthorized || !strings.Contains(after.Body.String(), "AUTH_REAUTH_REQUIRED") {
			t.Fatalf("revoked management credential status = %d, want 401; body=%s", after.Code, after.Body.String())
		}
	}
	if err := model.SetManagementAccessToken(user.Id, user.SessionVersion+1, "active-management-token"); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(user).Update("username", "").Error; err != nil {
		t.Fatal(err)
	}
	if bad := probe("active-management-token"); bad.Code != http.StatusOK || !strings.Contains(bad.Body.String(), `"success":false`) {
		t.Fatalf("invalid account record status = %d, want legacy 200; body=%s", bad.Code, bad.Body.String())
	}

	missing := httptest.NewRequest(http.MethodGet, "/protected", nil)
	missingRecorder := httptest.NewRecorder()
	engine.ServeHTTP(missingRecorder, missing)
	if missingRecorder.Code != http.StatusUnauthorized {
		t.Fatalf("missing credential status = %d, want 401; body=%s", missingRecorder.Code, missingRecorder.Body.String())
	}
}
