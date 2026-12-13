package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestZTAPIWorkbenchImageTaskRouteScope(t *testing.T) {
	now := common.GetTimestamp()
	token := &model.Token{Name: model.ZTAPIWorkbenchImageKeyPrefix + "fixture", WorkbenchOnly: true, CreatedTime: now - 1, ExpiredTime: now + 100,
		RemainQuota: 500000, Group: "default", ModelLimitsEnabled: true, ModelLimits: "zt-gpt-image-2.5-sunburst"}
	engine := gin.New()
	checkScope := func(c *gin.Context) {
		if allowZTAPIWorkbenchImageTask(c, token) {
			c.Status(http.StatusNoContent)
		} else {
			c.Status(http.StatusForbidden)
		}
	}
	for _, path := range []string{"/v1/images/generations", "/v1/images/edits", "/v1/images/variations", "/v1/chat/completions"} {
		engine.POST(path, checkScope)
	}
	engine.POST("/v1/openai/v1/images/edits", func(c *gin.Context) {
		c.Request.URL.Path = "/v1/images/edits"
		checkScope(c)
	})
	engine.GET("/v1/images/generations", checkScope)
	request := func(method, path string, status int) {
		t.Helper()
		out := httptest.NewRecorder()
		engine.ServeHTTP(out, httptest.NewRequest(method, path, nil))
		require.Equal(t, status, out.Code, "%s %s", method, path)
	}
	request(http.MethodPost, "/v1/images/generations", http.StatusNoContent)
	request(http.MethodPost, "/v1/images/edits", http.StatusNoContent)
	request(http.MethodPost, "/v1/images/variations", http.StatusForbidden)
	request(http.MethodPost, "/v1/chat/completions", http.StatusForbidden)
	request(http.MethodPost, "/v1/openai/v1/images/edits", http.StatusForbidden)
	request(http.MethodPost, "/v1/images/%65dits", http.StatusForbidden)
	request(http.MethodGet, "/v1/images/generations", http.StatusForbidden)
	token.WorkbenchOnly = false
	request(http.MethodPost, "/v1/images/generations", http.StatusForbidden)
}
