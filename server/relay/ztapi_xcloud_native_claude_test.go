package relay

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestXcloudNativeClaudeMetersMixedTTLsOnce(t *testing.T) {
	const usage = `{"input_tokens":13,"output_tokens":4,"cache_read_input_tokens":0,"cache_creation_input_tokens":38,"cache_creation":{"ephemeral_1h_input_tokens":31,"ephemeral_5m_input_tokens":7}}`
	for _, stream := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream_%t", stream), func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			info := &relaycommon.RelayInfo{
				RelayFormat: types.RelayFormatClaude, DisablePing: true, IsStream: stream,
				ChannelMeta:              &relaycommon.ChannelMeta{ApiType: constant.APITypeOpenAI, ChannelId: 4, ChannelType: constant.ChannelTypeOpenAI, ChannelBaseUrl: "https://www.xcloudtoken.com/", UpstreamModelName: "claude-sonnet-5-5"},
				ZTAPIPublicationSnapshot: &relaycommon.ZTAPIPublicationSnapshot{PublicationID: 3, Version: 2, PriceSourceID: 4, PriceSourceVersion: 1, PublicName: "zt-claude-sonnet-5.5", SourceModel: "claude-sonnet-5-5", AllowedChannelIDs: []int{4}, PricePolicy: types.ZTAPIXcloudPricePolicy20261128, Modality: "text"},
			}
			require.True(t, selectXcloudNativeClaudeMessages(info))
			a := GetAdaptor(info.ApiType)
			body := fmt.Sprintf(`{"id":"msg_test","type":"message","role":"assistant","model":"claude-sonnet-5-5","content":[{"type":"text","text":"OK"}],"stop_reason":"end_turn","usage":%s}`, usage)
			contentType := "application/json"
			if stream {
				contentType = "text/event-stream"
				body = fmt.Sprintf("data: "+`{"type":"message_start","message":{"type":"message","id":"msg_test","model":"claude-sonnet-5-5","usage":%s}}`+"\n\n", usage) +
					"data: " + `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}` + "\n\n" +
					"data: " + `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"OK"}}` + "\n\n" +
					"data: " + `{"type":"content_block_stop","index":0}` + "\n\n" +
					fmt.Sprintf("data: "+`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":%s}`+"\n\n", usage) +
					"data: " + `{"type":"message_stop"}` + "\n\n"
			}
			u, apiErr := a.DoResponse(c, &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {contentType}}, Body: io.NopCloser(strings.NewReader(body))}, info)
			require.Nil(t, apiErr)
			v := u.(*dto.Usage)
			require.Equal(t, 13, v.PromptTokens)
			require.Equal(t, 4, v.CompletionTokens)
			require.Zero(t, v.PromptTokensDetails.CachedTokens)
			require.Equal(t, 38, v.PromptTokensDetails.CachedCreationTokens)
			require.Equal(t, 31, v.ClaudeCacheCreation1hTokens)
			require.Equal(t, 7, v.ClaudeCacheCreation5mTokens)
			require.Contains(t, recorder.Body.String(), "OK")
		})
	}
}

func TestXcloudNativeClaudeRequiresExactPublishedMessagesRoute(t *testing.T) {
	for source, public := range map[string]string{"claude-haiku-5-5": "zt-claude-haiku-5.5", "claude-sonnet-5-5": "zt-claude-sonnet-5.5", "claude-fable-5-2": "zt-claude-fable-5-2"} {
		newInfo := func() *relaycommon.RelayInfo {
			return &relaycommon.RelayInfo{RelayFormat: types.RelayFormatClaude, OriginModelName: public,
				ChannelMeta:              &relaycommon.ChannelMeta{ApiType: constant.APITypeOpenAI, ChannelId: 4, ChannelType: constant.ChannelTypeOpenAI, ChannelBaseUrl: "https://www.xcloudtoken.com", UpstreamModelName: source, ApiKey: "test-upstream"},
				ZTAPIPublicationSnapshot: &relaycommon.ZTAPIPublicationSnapshot{PublicationID: 5, Version: 2, PriceSourceID: 7, PriceSourceVersion: 1, PublicName: public, SourceModel: source, AllowedChannelIDs: []int{4}, PricePolicy: types.ZTAPIXcloudPricePolicy20261128, Modality: "text"}}
		}
		t.Run(source, func(t *testing.T) {
			info := newInfo()
			require.True(t, selectXcloudNativeClaudeMessages(info))
			require.Equal(t, 4, info.ChannelId)
			require.Equal(t, constant.ChannelTypeOpenAI, info.ChannelType)
			adaptor := GetAdaptor(info.ApiType)
			url, err := adaptor.GetRequestURL(info)
			require.NoError(t, err)
			require.Equal(t, "https://www.xcloudtoken.com/v1/messages", url)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/messages", nil)
			h := http.Header{}
			require.NoError(t, adaptor.SetupRequestHeader(c, &h, info))
			require.Equal(t, "test-upstream", h.Get("x-api-key"))
			require.Equal(t, "2023-06-01", h.Get("anthropic-version"))
			req := &dto.ClaudeRequest{Model: source, System: []dto.ClaudeMediaMessage{{Type: "text", CacheControl: []byte(`{"type":"ephemeral","ttl":"1h"}`)}}}
			got, err := adaptor.ConvertClaudeRequest(c, info, req)
			require.NoError(t, err)
			require.Same(t, req, got)
			for _, other := range []func(*relaycommon.RelayInfo){
				func(i *relaycommon.RelayInfo) { i.ChannelId = 2 },
				func(i *relaycommon.RelayInfo) { i.ChannelBaseUrl = "https://example.test" },
				func(i *relaycommon.RelayInfo) { i.ZTAPIPublicationSnapshot.AllowedChannelIDs = []int{4, 2} },
				func(i *relaycommon.RelayInfo) { i.ZTAPIPublicationSnapshot.PublicationID = 0 },
				func(i *relaycommon.RelayInfo) { i.ZTAPIPublicationSnapshot.PricePolicy = "legacy" },
				func(i *relaycommon.RelayInfo) { i.ZTAPIPublicationSnapshot = nil },
				func(i *relaycommon.RelayInfo) { i.UpstreamModelName = "claude-opus-5-5" },
				func(i *relaycommon.RelayInfo) { i.ZTAPIPublicationSnapshot.SourceModel = "claude-opus-5-5" },
				func(i *relaycommon.RelayInfo) { i.RelayFormat = types.RelayFormatOpenAI },
				func(i *relaycommon.RelayInfo) { i.RelayFormat = types.RelayFormatOpenAIResponses },
			} {
				otherInfo := newInfo()
				other(otherInfo)
				require.False(t, selectXcloudNativeClaudeMessages(otherInfo))
				require.Equal(t, constant.APITypeOpenAI, otherInfo.ApiType)
			}
		})
	}
}

func TestXcloudHaikuNativeMessagesRetainsYunxinRetail(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*relaycommon.RelayInfo)
		want   bool
	}{
		{"exact", func(*relaycommon.RelayInfo) {}, true},
		{"missing-cost", func(i *relaycommon.RelayInfo) { i.ZTAPIPublicationSnapshot.XcloudCostSourceID = 0 }, false},
		{"multiple-channels", func(i *relaycommon.RelayInfo) { i.ZTAPIPublicationSnapshot.AllowedChannelIDs = []int{2, 4} }, false},
		{"wrong-origin", func(i *relaycommon.RelayInfo) { i.ChannelBaseUrl = "https://example.test" }, false},
		{"wrong-channel", func(i *relaycommon.RelayInfo) { i.ChannelId = 2 }, false},
		{"wrong-physical-model", func(i *relaycommon.RelayInfo) { i.UpstreamModelName = "claude-sonnet-5-5" }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatClaude, OriginModelName: "zt-claude-haiku-5.5",
				ChannelMeta: &relaycommon.ChannelMeta{ApiType: constant.APITypeOpenAI, ChannelId: 4, ChannelType: constant.ChannelTypeOpenAI,
					ChannelBaseUrl: "https://www.xcloudtoken.com", UpstreamModelName: "claude-haiku-5-5"},
				ZTAPIPublicationSnapshot: &relaycommon.ZTAPIPublicationSnapshot{PublicationID: 5, Version: 2,
					PriceSourceID: 7, PriceSourceVersion: 1, XcloudCostSourceID: 15, Modality: "text",
					PublicName: "zt-claude-haiku-5.5", SourceModel: "claude-haiku-5-5", AllowedChannelIDs: []int{4},
					PricePolicy: types.ZTAPIYunxinBTierPolicy20261210}}
			tc.mutate(info)
			require.Equal(t, tc.want, selectXcloudNativeClaudeMessages(info))
			require.Equal(t, types.ZTAPIYunxinBTierPolicy20261210, info.ZTAPIPublicationSnapshot.PricePolicy)
		})
	}
}
