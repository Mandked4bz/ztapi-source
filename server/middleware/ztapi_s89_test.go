package middleware

import (
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestS89Gate(t *testing.T) {
	origin := types.QianxingGeminiOrigin
	channel := &model.Channel{ZTAPIManaged: true, BaseURL: &origin, Type: constant.ChannelTypeOpenAI, Id: 15}
	for _, m := range []string{"gemini-4-hydrogen", "gemini-helium", "gemini-4-neon"} {
		for _, path := range []string{"/v1/chat/completions", "/v1/messages", "/v1/responses", "/v1beta/models/" + m + ":generateContent", "/v1beta/models/" + m + ":streamGenerateContent", "/v1/images/generations"} {
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", path, nil)
			if err := validateZTAPIRequestProtocol(c, channel, "zt-"+m); err == nil || err.StatusCode != 400 {
				t.Fatal("absent snapshot")
			}
			s := &relaycommon.ZTAPIPublicationSnapshot{VisionInlineInputChannelIDs: []int{15}, SourceModel: m, PublicName: "zt-" + m, QianxingCostSourceID: 2, Modality: "text", PriceSourceVersion: 1, PriceSourceID: 1, AllowedChannelIDs: []int{15}}
			relaycommon.SetZTAPIPublicationSnapshot(c, s)
			e := validateZTAPIRequestProtocol(c, channel, s.PublicName)
			blocked := strings.HasPrefix(path, "/v1beta") || strings.Contains(path, "images")
			if (e != nil) != blocked || e != nil && e.StatusCode != 400 {
				t.Fatalf("protocol %s", path)
			}
		}
	}
}
