package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestZTAPIClientTrialOrdinaryAPIKeyGetsForbiddenUntilPayment(t *testing.T) {
	f := setupRelaySecurityFixture(t, "zt-gpt-6.2-sol")
	require.NoError(t, model.MigrateZTAPIClientTrials(f.db))
	t.Setenv("ZTAPI_CLIENT_TRIAL_ENABLED", "true")
	trial := model.ZTAPIClientTrial{UserID: f.user.Id, WorkbenchClientOnly: true, AllowedModels: "zt-gpt-6.2-sol,zt-gpt-6.2-astra,zt-gpt-6.3-astra"}
	require.NoError(t, f.db.Create(&trial).Error)
	router := gin.New()
	router.POST("/v1/*path", TokenAuth(), func(c *gin.Context) { c.Status(http.StatusNoContent) })
	call := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{"model":"zt-gpt-6.2-sol"}`))
		req.Header.Set("Authorization", "Bearer "+f.plaintext)
		req.Header.Set("X-ZTAPI-Workbench-Scope", "native-image-v1")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	for _, path := range []string{"/v1/responses", "/v1/messages", "/v1/chat/completions", "/v1/images/edits", "/v1/images/generations"} {
		rec := call(path)
		require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), "https://ztapi.vip/client")
	}
	require.NoError(t, f.db.First(&trial, f.user.Id).Error)
	require.Nil(t, trial.ActivatedAt)
	require.NoError(t, f.db.Model(&trial).Update("promoted_at", time.Now().UTC()).Error)
	require.Equal(t, http.StatusNoContent, call("/v1/responses").Code)
}
