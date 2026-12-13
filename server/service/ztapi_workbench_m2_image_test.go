package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service/openaicompat"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

func m2ImageHistory(format types.RelayFormat, blocks ...string) []byte {
	return workbenchVisionWire(format, strings.Join(blocks, `]},{"role":"assistant","content":"prior answer"},{"role":"user","content":[`))
}

func TestZTAPIWorkbenchM2AggregateImageLimitsAcrossUserMessages(t *testing.T) {
	for _, format := range []types.RelayFormat{types.RelayFormatOpenAIResponses, types.RelayFormatClaude} {
		t.Run(string(format), func(t *testing.T) {
			snapshot, capability := workbenchVisionPolicy(t, format)
			png := func(size int) string {
				return workbenchVisionBlock(format, "image/png", base64.StdEncoding.EncodeToString(workbenchVisionPNGSize(t, size)))
			}
			half, small := png(2<<20), png(256)
			auth, err := ZTAPIWorkbenchAuthorizeImageWire(m2ImageHistory(format, half, half), snapshot, format, capability)
			require.NoError(t, err)
			require.Equal(t, 4<<20, auth.ImageDecodedBytes)
			require.Equal(t, 2, auth.ImageCount)
			for _, data := range [][]byte{m2ImageHistory(format, half, png((2<<20)+1)), m2ImageHistory(format, small, small, small, small)} {
				_, err = ZTAPIWorkbenchAuthorizeImageWire(data, snapshot, format, capability)
				require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid)
			}
			auth, err = ZTAPIWorkbenchAuthorizeImageWire(m2ImageHistory(format, small, small, small), snapshot, format, capability)
			require.NoError(t, err)
			require.Equal(t, 3*capability.MaxInputTokensPerImage, auth.ImageInputTokens)
		})
	}
}

func TestZTAPIWorkbenchM2MultiTurnImageOutbound(t *testing.T) {
	for _, tc := range []struct {
		name, public, source, upstream, origin, client, wire string
		channel                                              int
		format                                               types.RelayFormat
	}{
		{"responses-native", "zt-gpt-6.2-sol", "gpt-6.2-sol", "gpt-6.2-sol", model.ZTAPIWorkbenchXcloudOrigin, "responses", "responses", 7, types.RelayFormatOpenAIResponses},
		{"sonnet-native", "zt-claude-sonnet-5.5", "claude-sonnet-5-5", "claude-sonnet-5-5", model.ZTAPIWorkbenchXcloudOrigin, "messages", "messages", 4, types.RelayFormatClaude},
		{"sonnet-bridge", "zt-claude-sonnet-5.5", "claude-sonnet-5-5", "claude-sonnet-5-5-hc", model.ZTAPIWorkbenchOpusBetaOrigin, "messages", "chat-completions", 2, types.RelayFormatClaude},
		{"kimi-bridge", "zt-kimi-k2.5", "kimi-k2.5", "kimi-k2.5", model.ZTAPIWorkbenchOpusBetaOrigin, "responses", "chat-completions", 2, types.RelayFormatOpenAIResponses},
		{"gemini-bridge", "zt-gemini-3.5-flash", "gemini-3.5-flash", "gemini-3.5-flash", model.ZTAPIWorkbenchOpusBetaOrigin, "responses", "chat-completions", 2, types.RelayFormatOpenAIResponses},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snapshot, _ := workbenchVisionPolicy(t, tc.format)
			snapshot.PublicName, snapshot.SourceModel, snapshot.AllowedChannelIDs = tc.public, tc.source, []int{tc.channel}
			snapshot.PublicationID, snapshot.Version, snapshot.PriceSourceID, snapshot.PriceSourceVersion = 1665, 14, 1930, 3
			e := model.ZTAPIWorkbenchExecution{Role: "project", ClientProtocol: tc.client, UpstreamProtocol: tc.wire,
				SourceModel: tc.source, UpstreamModel: tc.upstream, PriceSourceID: 1930, PriceSourceVersion: 3,
				PinnedChannelID: tc.channel, ImageInputs: model.ZTAPIWorkbenchInlineImageInputs, MaxInputTokensPerImage: 12288,
				// Local validation fixtures only; these are not supplier receipts.
				ReceiptSHA256: strings.Repeat("a", 64), ImageReceiptSHA256: strings.Repeat("b", 64)}
			ctx := context.Background()
			old := e
			old.PriceSourceID, old.PriceSourceVersion = 1914, 2
			_, ok := ZTAPIWorkbenchImageCapabilityForContext(model.WithZTAPIWorkbenchExecution(ctx, old), snapshot, tc.format)
			require.False(t, ok, "the router must bind the selected snapshot first")
			capability, ok := ZTAPIWorkbenchImageCapabilityForContext(model.WithZTAPIWorkbenchExecution(ctx, e), snapshot, tc.format)
			require.True(t, ok)

			png := base64.StdEncoding.EncodeToString(workbenchVisionPNG(t, 640, 480))
			raw := bytes.Replace(m2ImageHistory(tc.format, workbenchVisionBlock(tc.format, "image/png", png),
				workbenchVisionBlock(tc.format, "image/webp", workbenchVisionWebP)), []byte(workbenchVisionPublic), []byte(tc.public), 1)
			history := strings.Repeat("<div class=\"x\">& PowerShell > && </div>\n", 1200) + "\u2028\u2029"
			historyJSON, err := common.Marshal(history)
			require.NoError(t, err)
			unescaped := strings.NewReplacer(`\u003c`, "<", `\u003e`, ">", `\u0026`, "&", `\u2028`, "\u2028", `\u2029`, "\u2029")
			raw = bytes.Replace(raw, []byte(`"prior answer"`), []byte(unescaped.Replace(string(historyJSON))), 1)
			nativeSonnet := tc.wire == "messages"
			if nativeSonnet {
				raw = bytes.Replace(raw, []byte(`"max_tokens":64`),
					[]byte(`"max_tokens":8192,"thinking":{"type":"adaptive"},"output_config":{"effort":"medium"}`), 1)
				text := []byte(unescaped.Replace(string(historyJSON)))
				raw = bytes.Replace(raw, text, []byte(`[{"type":"thinking","thinking":"fixture","signature":"signed-fixture"},{"type":"text","text":`+
					string(text)+`}]`), 1)
			}
			if tc.client == "messages" && tc.wire == "chat-completions" {
				raw = bytes.Replace(raw, []byte(`"messages":`), []byte(`"system":"test","tools":[{"name":"mcp__ztapi_project__read_file","input_schema":{"type":"object"}}],"messages":`), 1)
				raw = bytes.Replace(raw, []byte(unescaped.Replace(string(historyJSON))), []byte(`[{"type":"text","text":`+
					unescaped.Replace(string(historyJSON))+`},{"type":"tool_use","id":"toolu_fixture","name":"mcp__ztapi_project__read_file","input":{}}]`), 1)
				raw = bytes.Replace(raw, []byte(`[{"type":"image","source":{"type":"base64","media_type":"image/webp"`),
					[]byte(`[{"type":"tool_result","tool_use_id":"toolu_fixture","content":"result"},{"type":"image","source":{"type":"base64","media_type":"image/webp"`), 1)
			}
			if tc.client == "responses" && tc.wire == "chat-completions" {
				raw = bytes.Replace(raw, []byte(`"input":`), []byte(`"instructions":"test","input":`), 1)
			}
			raw = append(raw, bytes.Repeat([]byte(" "), 32)...)
			auth, images, err := authorizeWorkbenchImageWire(raw, snapshot, tc.format, capability)
			require.NoError(t, err)
			require.Equal(t, len(raw), auth.OutboundBytes)
			require.Equal(t, common.HashZTAPIKey(string(raw)), auth.BodySHA256)
			require.Greater(t, auth.ReservedQuota, auth.entryQuota)
			require.LessOrEqual(t, auth.outboundNonImageMax, ZTAPIWorkbenchMaxWire)
			frozen, err := common.Marshal(snapshot)
			require.NoError(t, err)
			info := &relaycommon.RelayInfo{RelayFormat: tc.format, OriginModelName: tc.public, ZTAPIPublicationSnapshot: snapshot,
				ChannelMeta: &relaycommon.ChannelMeta{ChannelId: tc.channel, ChannelType: constant.ChannelTypeOpenAI,
					ChannelBaseUrl: tc.origin, UpstreamModelName: tc.upstream}}
			replay, err := workbenchMessagesReplayDigest(raw, auth.HasMessagesThinking)
			require.NoError(t, err)
			if nativeSonnet {
				require.True(t, auth.HasMessagesThinking)
				info.ApiType = constant.APITypeAnthropic
			}
			billing := &ztapiDurableBilling{row: &model.ZTAPIRequestSettlement{
				WorkbenchTaskID: "local-fixture", PublicModel: tc.public, PriceSnapshotJSON: string(frozen),
				WorkbenchOutputMax: auth.MaxOutput, WorkbenchOutboundMax: auth.OutboundBytes, ReservedQuota: auth.ReservedQuota,
			}, workbenchExecution: e, workbenchNativeSonnet: nativeSonnet,
				workbenchBridgedClaude:  tc.client == "messages" && tc.wire == "chat-completions",
				workbenchGeneration:     auth.generation,
				workbenchMessagesReplay: replay,
				workbenchImage: &workbenchImageDispatch{authorized: auth, parts: images.parts, upstream: tc.upstream,
					protocol: tc.format}}
			info.Billing = billing
			outbound := bytes.Replace(raw, []byte(tc.public), []byte(tc.upstream), 1)
			path := "/v1/" + tc.wire
			var chat *dto.GeneralOpenAIRequest
			if tc.wire == "chat-completions" {
				path = model.ZTAPIWorkbenchChatPath
				if tc.format == types.RelayFormatClaude {
					var request dto.ClaudeRequest
					require.NoError(t, common.Unmarshal(outbound, &request))
					chat, err = ClaudeToOpenAIRequest(request, info)
					require.NoError(t, err)
				} else {
					var request dto.OpenAIResponsesRequest
					require.NoError(t, common.Unmarshal(outbound, &request))
					converted, err := openaicompat.ResponsesRequestToChatCompletionsRequest(&request)
					require.NoError(t, err)
					chat = converted.Request
				}
				chat.StreamOptions = &dto.StreamOptions{IncludeUsage: true}
				outbound, err = common.Marshal(chat)
				require.NoError(t, err)
			} else {
				outbound, err = common.Marshal(json.RawMessage(outbound))
				require.NoError(t, err)
			}
			require.Greater(t, len(outbound), len(raw)+workbenchInputQuotePadding)
			require.Contains(t, string(outbound), `\u003cdiv`)
			require.Contains(t, string(outbound), `\u2028\u2029`)
			check := func(data []byte) error {
				req := httptest.NewRequest(http.MethodPost, tc.origin+path, bytes.NewReader(data))
				req.Header.Set("Content-Type", "application/json")
				return CheckZTAPIWorkbenchOutbound(info, req)
			}
			require.NoError(t, check(outbound))
			billing.row.ReservedQuota = auth.entryQuota
			require.ErrorIs(t, check(outbound), model.ErrZTAPIWorkbenchBudget, "old smaller hold cannot fund the expanded body")
			billing.row.ReservedQuota = auth.ReservedQuota
			if nativeSonnet {
				changed := bytes.Replace(outbound, []byte("PowerShell"), []byte("PowerShell!"), 1)
				require.ErrorIs(t, check(changed), model.ErrZTAPISettlementConflict, "replay digest still binds text within the size budget")
			}
			if chat != nil {
				// Same image digests and global order, but the second attachment
				// no longer belongs to the follow-up question.
				firstUser, lastUser := &chat.Messages[1], &chat.Messages[len(chat.Messages)-1]
				require.Equal(t, "user", firstUser.Role)
				require.Equal(t, "user", lastUser.Role)
				firstUser.Content = append(firstUser.Content.([]dto.MediaContent), lastUser.Content.([]dto.MediaContent)...)
				lastUser.Content = "follow-up without its image"
				moved, err := common.Marshal(chat)
				require.NoError(t, err)
				require.ErrorIs(t, check(moved), model.ErrZTAPISettlementConflict)
			}
			info.ZTAPIPublicationSnapshot = snapshot.Clone()
			info.ZTAPIPublicationSnapshot.PublicationID++
			require.ErrorIs(t, check(outbound), model.ErrZTAPISettlementConflict, "same price IDs do not authorize a replacement publication")
			info.ZTAPIPublicationSnapshot = snapshot
			billing.workbenchExecution.PriceSourceVersion--
			require.ErrorIs(t, check(outbound), model.ErrZTAPISettlementConflict)
		})
	}
}

func TestZTAPIWorkbenchM2ChatBridgeUsesExactApprovedRoute(t *testing.T) {
	for _, tc := range []struct {
		public, source, origin string
		channel                int
	}{
		{"zt-gemini-3-flash-preview", "gemini-3-flash-preview", model.ZTAPIWorkbenchOpusBetaOrigin, 2},
		{"zt-gemini-3.1-pro-preview", "gemini-3.1-pro-preview", model.ZTAPIWorkbenchOpusBetaOrigin, 2},
		{"zt-gemini-3.5-flash", "gemini-3.5-flash", model.ZTAPIWorkbenchOpusBetaOrigin, 2},
		{"zt-gemini-4-neon", "gemini-4-neon", model.ZTAPIWorkbenchXcloudOrigin, 4},
		{"zt-qwen-3.7-max", "qwen3.7-max", model.ZTAPIWorkbenchOpusBetaOrigin, 2},
		{"zt-qwen-3.8-max", "qwen3.8-max", model.ZTAPIWorkbenchOpusBetaOrigin, 2},
	} {
		t.Run(tc.public, func(t *testing.T) {
			info := &relaycommon.RelayInfo{RelayFormat: types.RelayFormatOpenAIResponses,
				ZTAPIPublicationSnapshot: &relaycommon.ZTAPIPublicationSnapshot{PublicName: tc.public, SourceModel: tc.source,
					PriceSourceID: 1930, PriceSourceVersion: 3, AllowedChannelIDs: []int{2, 4}},
				ChannelMeta: &relaycommon.ChannelMeta{ChannelId: tc.channel, ChannelType: constant.ChannelTypeOpenAI,
					ChannelBaseUrl: tc.origin, UpstreamModelName: tc.source}}
			e := model.ZTAPIWorkbenchExecution{Role: "project", ClientProtocol: "responses", UpstreamProtocol: "chat-completions",
				PinnedChannelID: tc.channel, SourceModel: tc.source, UpstreamModel: tc.source, PriceSourceID: 1930, PriceSourceVersion: 3}
			require.True(t, ZTAPIWorkbenchApprovedResponsesChatRoute(info, e))
			require.False(t, openaicompat.ShouldResponsesUseChatCompletions(tc.source), "unrelated managed requests keep their existing protocol")
			wrong := e
			wrong.PriceSourceID--
			require.False(t, ZTAPIWorkbenchApprovedResponsesChatRoute(info, wrong))
			wrong = e
			wrong.UpstreamModel += "-other"
			info.UpstreamModelName = wrong.UpstreamModel
			require.False(t, ZTAPIWorkbenchApprovedResponsesChatRoute(info, wrong), "matching context and wire are not a route approval")
			info.UpstreamModelName = tc.source
			info.ChannelId = 6 - tc.channel
			wrong = e
			wrong.PinnedChannelID = info.ChannelId
			require.False(t, ZTAPIWorkbenchApprovedResponsesChatRoute(info, wrong))
			info.ChannelId = tc.channel
			info.ChannelBaseUrl = "https://wrong.invalid"
			require.False(t, ZTAPIWorkbenchApprovedResponsesChatRoute(info, e))
		})
	}
}
