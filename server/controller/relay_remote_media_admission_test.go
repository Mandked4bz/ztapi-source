package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestRelayRemoteMediaRejectedWithCountTokenDisabled(t *testing.T) {
	old := constant.CountToken
	constant.CountToken = false
	t.Cleanup(func() { constant.CountToken = old })
	const remote = `{"type":"image_url","image_url":{"url":"https://media.example.test/picture?X-Amz-Signature=fixture-value"}}`
	raw := `{"model":"claude-sonnet-4","messages":[{"role":"user","content":[` + strings.Repeat(remote+",", 16) + remote + `]}]}`
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(raw))
	c.Request.Header.Set("Content-Type", "application/json")
	defer common.CleanupBodyStorage(c)
	Relay(c, types.RelayFormatOpenAI)
	require.Equal(t, http.StatusBadRequest, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"code":"invalid_request"`)
	require.NotContains(t, w.Body.String(), "fixture-value")
}
