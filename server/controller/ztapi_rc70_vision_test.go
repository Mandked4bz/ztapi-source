package controller

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestZTAPIRC70RelayRejectsAll15TextOnlyModels(t *testing.T) {
	aliases := []string{"zt-claude-haiku-5.5", "zt-gpt-6-luna", "zt-gpt-6.2-astra", "zt-gpt-5.6-luna",
		"zt-glm-5", "zt-glm-5.1", "zt-glm-5.2", "zt-glm-5.3", "zt-glm-5.3-flash",
		"zt-kimi-k3", "zt-kimi-k3.1-pro", "zt-kimi-k3.1-pro-highspeed",
		"zt-deepseek-v4-flash", "zt-deepseek-v4-pro", "zt-deepseek-v4.1-flash"}
	for _, alias := range aliases {
		for _, tc := range []struct {
			path   string
			format types.RelayFormat
			body   string
		}{
			{"/v1/chat/completions", types.RelayFormatOpenAI, `{"model":%q,"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.invalid/photo.png"}}]}]}`},
			{"/v1/responses", types.RelayFormatOpenAIResponses, `{"model":%q,"input":[{"role":"user","content":[{"type":"input_image","image_url":"https://example.invalid/photo.png"}]}]}`},
			{"/v1/messages", types.RelayFormatClaude, `{"model":%q,"max_tokens":1024,"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AAAA"}}]}]}`},
		} {
			t.Run(alias+tc.path, func(t *testing.T) {
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequest("POST", tc.path, strings.NewReader(fmt.Sprintf(tc.body, alias)))
				c.Request.Header.Set("Content-Type", "application/json")
				relaycommon.SetZTAPIPublicationSnapshot(c, &relaycommon.ZTAPIPublicationSnapshot{PublicName: alias, Modality: model.ZTAPIModalityText})
				defer common.CleanupBodyStorage(c)
				// There is no database or upstream here. Reaching billing or dispatch
				// would fail instead of returning the deliberate 400.
				Relay(c, tc.format)
				require.Equal(t, 400, w.Code, w.Body.String())
				require.Contains(t, w.Body.String(), "does not accept image input")
			})
		}
	}
}
