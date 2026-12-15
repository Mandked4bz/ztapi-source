package openai

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

// The raw usage objects are from the 2026-12-15 Qianxing wire capture.
// Only the Chat envelope (including the SSE finish marker) is a test fixture.
const (
	qianxingNonstreamUsage = `{"prompt_tokens":18,"completion_tokens":4,"total_tokens":22,"usage_semantic":"openai","usage_source":"anthropic","billing_usage":{"source":"claude_messages","semantic":"anthropic","claude_usage":{"input_tokens":18,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":4,"cache_creation":{},"claude_cache_creation_5_m_tokens":0,"claude_cache_creation_1_h_tokens":0,"output_tokens_details":{"thinking_tokens":0}}},"prompt_tokens_details":{"cached_tokens":0,"text_tokens":0,"audio_tokens":0,"image_tokens":0},"completion_tokens_details":{"text_tokens":0,"audio_tokens":0,"image_tokens":0,"reasoning_tokens":0},"input_tokens":18,"output_tokens":0,"input_tokens_details":null,"claude_cache_creation_5_m_tokens":0,"claude_cache_creation_1_h_tokens":0}`
	qianxingStreamUsage    = `{"prompt_tokens":20,"completion_tokens":3,"total_tokens":23,"usage_semantic":"openai","usage_source":"anthropic","billing_usage":{"source":"claude_messages","semantic":"anthropic","claude_usage":{"input_tokens":20,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"output_tokens":3,"claude_cache_creation_5_m_tokens":0,"claude_cache_creation_1_h_tokens":0}},"prompt_tokens_details":{"cached_tokens":0,"text_tokens":0,"audio_tokens":0,"image_tokens":0},"completion_tokens_details":{"text_tokens":0,"audio_tokens":0,"image_tokens":0,"reasoning_tokens":0},"input_tokens":20,"output_tokens":0,"input_tokens_details":null,"claude_cache_creation_5_m_tokens":0,"claude_cache_creation_1_h_tokens":0}`
	qianxingThinkingUsage  = `{"prompt_tokens":557,"input_tokens":557,"completion_tokens":4096,"output_tokens":0,"total_tokens":4653,"billing_usage":{"source":"claude_messages","semantic":"anthropic","claude_usage":{"input_tokens":557,"output_tokens":4096,"cache_read_input_tokens":0,"cache_creation_input_tokens":0}},"completion_tokens_details":{"reasoning_tokens":3207}}`
	qianxingCachedUsage    = `{"prompt_tokens":168,"completion_tokens":4,"total_tokens":172,"billing_usage":{"source":"claude_messages","semantic":"anthropic","claude_usage":{"input_tokens":18,"cache_read_input_tokens":100,"cache_creation_input_tokens":50,"output_tokens":4,"cache_creation":{"ephemeral_5m_input_tokens":30,"ephemeral_1h_input_tokens":20},"output_tokens_details":{"thinking_tokens":2}}},"prompt_tokens_details":{"cached_tokens":100},"input_tokens":168,"output_tokens":0,"input_tokens_details":null,"output_tokens_details":{"reasoning_tokens":2}}`
)

func TestZTAPIQianxingEmbeddedBillingThroughChatToResponses(t *testing.T) {
	for _, tc := range []struct {
		name, raw, reason string
		stream            bool
		alter             func(*relaycommon.RelayInfo)
		want              map[string]int64
		thinking          int
	}{
		{name: "captured nonstream", raw: qianxingNonstreamUsage, want: map[string]int64{"input_tokens": 18, "output_tokens": 4}},
		{name: "captured stream", raw: qianxingStreamUsage, stream: true, want: map[string]int64{"input_tokens": 20, "output_tokens": 3}},
		{name: "22329 reasoning subset", raw: qianxingThinkingUsage, stream: true, thinking: 3207,
			want: map[string]int64{"input_tokens": 557, "output_tokens": 4096}},
		{name: "five buckets and nested thinking", raw: qianxingCachedUsage, thinking: 2,
			want: map[string]int64{"input_tokens": 18, "output_tokens": 4, "cache_read": 100, "cache_write_5m": 30, "cache_write_1h": 20}},
		{name: "reasoning exceeds output", raw: strings.Replace(qianxingThinkingUsage, "3207", "4097", 1), stream: true, reason: "usage_invalid_quantity"},
		{name: "thinking exceeds output", raw: strings.Replace(qianxingCachedUsage, `"thinking_tokens":2`, `"thinking_tokens":5`, 1), reason: "usage_invalid_quantity"},
		{name: "conflicting thinking", raw: strings.Replace(qianxingCachedUsage, `"reasoning_tokens":2`, `"reasoning_tokens":3`, 1), reason: "usage_alias_conflict"},
		{name: "unknown nested output bucket", raw: strings.Replace(qianxingCachedUsage, `"thinking_tokens":2`, `"thinking_tokens":2,"unpriced_tokens":1`, 1), reason: "usage_incomplete"},
		{name: "unknown Claude usage bucket", raw: strings.Replace(qianxingCachedUsage, `"input_tokens":18`, `"input_tokens":18,"unknown_cache":1`, 1), reason: "usage_incomplete"},
		{name: "cache split exceeds total", raw: strings.Replace(qianxingCachedUsage, `"ephemeral_1h_input_tokens":20`, `"ephemeral_1h_input_tokens":21`, 1), reason: "usage_alias_conflict"},
		{name: "nonzero output alias mismatch", raw: strings.Replace(qianxingStreamUsage, `"output_tokens":0`, `"output_tokens":1`, 1), stream: true, reason: "usage_alias_conflict"},
		{name: "inconsistent total with placeholder", raw: strings.Replace(qianxingStreamUsage, `"total_tokens":23`, `"total_tokens":24`, 1), stream: true, reason: "usage_total_mismatch"},
		{name: "wrong channel", raw: qianxingStreamUsage, stream: true, reason: "usage_semantic_conflict",
			alter: func(info *relaycommon.RelayInfo) { info.ChannelId = 4 }},
		{name: "wrong endpoint", raw: qianxingNonstreamUsage, reason: "usage_semantic_conflict",
			alter: func(info *relaycommon.RelayInfo) { info.UpstreamRequestPath = "/v1/messages" }},
		{name: "wrong base URL", raw: qianxingNonstreamUsage, reason: "usage_semantic_conflict",
			alter: func(info *relaycommon.RelayInfo) { info.ChannelBaseUrl = "https://example.invalid" }},
		{name: "missing frozen cost source", raw: qianxingNonstreamUsage, reason: "usage_semantic_conflict",
			alter: func(info *relaycommon.RelayInfo) { info.ZTAPIPublicationSnapshot.QianxingCostSourceID = 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, recorder, info := usageRegressionContext(types.RelayFormatOpenAIResponses, true)
			info.IsStream = tc.stream
			info.FinalRequestRelayFormat = types.RelayFormatOpenAI
			info.OriginModelName = "zt-claude-opus-5.5"
			info.ChannelMeta = &relaycommon.ChannelMeta{ChannelId: 14, ChannelType: constant.ChannelTypeOpenAI, ChannelBaseUrl: "https://fast.qianxing.pro", UpstreamModelName: "claude-opus-5-5"}
			info.UpstreamRequestPath = "/v1/chat/completions"
			s := info.ZTAPIPublicationSnapshot
			s.SourceModel, s.PublicName = info.UpstreamModelName, info.OriginModelName
			s.AllowedChannelIDs, s.QianxingCostSourceID = []int{14}, 18
			s.BillingDimensions = append(s.BillingDimensions, "cache_read", "cache_write_5m", "cache_write_1h")
			s.SaleUSD["cache_read"], s.SaleUSD["cache_write_5m"], s.SaleUSD["cache_write_1h"] = "0.5", "6.25", "10"
			if tc.alter != nil {
				tc.alter(info)
			}
			body := `{"choices":[{"index":0,"message":{"role":"assistant","content":"OK"},"finish_reason":"stop"}],"usage":` + tc.raw + "}"
			if tc.stream {
				body = "data: " + `{"choices":[{"index":0,"delta":{"content":"OK"},"finish_reason":"stop"}]}` +
					"\n\ndata: " + `{"choices":[],"usage":` + tc.raw + "}\n\ndata: [DONE]\n\n"
			}
			resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}
			var usage *dto.Usage
			var apiErr *types.NewAPIError
			if tc.stream {
				usage, apiErr = OaiChatToResponsesStreamHandler(c, info, resp, nil)
			} else {
				usage, apiErr = OaiChatToResponsesHandler(c, info, resp, nil)
			}
			require.Nil(t, apiErr)
			result := relaycommon.ValidateZTAPIUsageDimensions(c, info, usage)
			if tc.reason != "" {
				require.True(t, result.Pending)
				require.Contains(t, info.ZTAPIMetering.UsageIntegrityReasons, tc.reason)
				return
			}
			require.False(t, result.Pending, "%+v", result)
			require.Equal(t, tc.thinking, usage.CompletionTokenDetails.ReasoningTokens)
			require.Contains(t, recorder.Body.String(), `"reasoning_tokens":`)
			actual := make(map[string]int64)
			for _, dimension := range result.Dimensions {
				if dimension.Quantity != 0 {
					actual[dimension.Dimension] = dimension.Quantity
				}
			}
			require.Equal(t, tc.want, actual)
		})
	}
}
