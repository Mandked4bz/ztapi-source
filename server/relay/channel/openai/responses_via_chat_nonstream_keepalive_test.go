package openai

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestOaiChatStreamToNonStreamResponsesHandlerAssemblesJSON(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"zt-claude-haiku-5.5","input":"hello"}`))

	sse := strings.Join([]string{
		": keepalive ping",
		`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":"claude-haiku-5-5","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"Thinking..."},"finish_reason":null}]}`,
		"",
		`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":"claude-haiku-5-5","choices":[{"index":0,"delta":{"content":"Hello "},"finish_reason":null}]}`,
		`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":"claude-haiku-5-5","choices":[{"index":0,"delta":{"content":"world!"},"finish_reason":"stop"}]}`,
		`data: {"id":"chatcmpl-1","object":"chat.completion.chunk","created":1,"model":"claude-haiku-5-5","choices":[],"usage":{"prompt_tokens":25,"completion_tokens":18,"total_tokens":43}}`,
		"data: [DONE]",
		"",
	}, "\n")

	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header: http.Header{
			"Content-Type":        []string{"text/event-stream; charset=utf-8"},
			"X-Oneapi-Request-Id": []string{"202612050400001234567890abcd"},
		},
		Body: io.NopCloser(strings.NewReader(sse)),
	}
	info := &relaycommon.RelayInfo{
		OriginModelName: "zt-claude-haiku-5.5",
		IsStream:        false,
		ChannelMeta:     &relaycommon.ChannelMeta{UpstreamModelName: "claude-haiku-5-5"},
	}

	usage, apiErr := OaiChatStreamToNonStreamResponsesHandler(c, info, resp, map[string]bool{})
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	require.Equal(t, 25, usage.PromptTokens)
	require.Equal(t, 18, usage.CompletionTokens)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Contains(t, rec.Header().Get("Content-Type"), "application/json")
	require.NotContains(t, rec.Header().Get("Content-Type"), "text/event-stream")

	var body map[string]any
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &body))
	require.Equal(t, "response", body["object"])
	require.Equal(t, "completed", body["status"])
	require.Equal(t, "zt-claude-haiku-5.5", body["model"])
	outputs, ok := body["output"].([]any)
	require.True(t, ok)
	require.Len(t, outputs, 2)
	msg := outputs[1].(map[string]any)
	require.Equal(t, "message", msg["type"])
	content := msg["content"].([]any)[0].(map[string]any)
	require.Equal(t, "Hello world!", content["text"])
}

func TestXcloudResponsesEmptyOutputNeverSettlesAsCustomerSuccess(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// 1. Non-stream HTTP 200 with 4096 completion tokens and empty output (finish_reason=length).
	t.Run("nonstream_empty_output_parks_without_charging_customer", func(t *testing.T) {
		c, rec, info := usageRegressionContext(types.RelayFormatOpenAI, true)
		info.RequireDeliverableOutput = true
		raw := `{"id":"chatcmpl-empty","object":"chat.completion","model":"claude-haiku-5-5","choices":[{"index":0,"message":{"role":"assistant","content":""},"finish_reason":"length"}],"usage":{"prompt_tokens":184,"completion_tokens":4096,"total_tokens":4280}}`
		resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(raw))}
		usage, apiErr := OaiChatToResponsesHandler(c, info, resp, nil)
		require.Nil(t, usage, "empty output must not return billable customer usage")
		require.NotNil(t, apiErr)
		require.Equal(t, types.ErrorCodeEmptyResponse, apiErr.GetErrorCode())
		require.Equal(t, http.StatusBadGateway, apiErr.StatusCode)
		require.Empty(t, rec.Body.String(), "must not emit HTTP 200 JSON body")
		require.NotNil(t, info.ZTAPIMetering)
		require.Contains(t, string(info.ZTAPIMetering.RawUsage), `"completion_tokens":4096`, "upstream counter preserved for finance review")
	})

	// 2. SSE-to-JSON keepalive with reasoning-only output and zero message/tool_calls.
	t.Run("keepalive_reasoning_only_without_body_or_tools_rejected", func(t *testing.T) {
		c, rec, info := usageRegressionContext(types.RelayFormatOpenAI, true)
		info.RequireDeliverableOutput = true
		sse := strings.Join([]string{
			`data: {"id":"chatcmpl-r","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"pure thinking"},"finish_reason":null}]}`,
			`data: {"id":"chatcmpl-r","choices":[{"index":0,"delta":{},"finish_reason":"length"}],"usage":{"prompt_tokens":184,"completion_tokens":4096,"total_tokens":4280}}`,
			"data: [DONE]",
			"",
		}, "\n")
		resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(sse))}
		usage, apiErr := OaiChatStreamToNonStreamResponsesHandler(c, info, resp, nil)
		require.Nil(t, usage)
		require.NotNil(t, apiErr)
		require.Equal(t, types.ErrorCodeEmptyResponse, apiErr.GetErrorCode())
		require.Empty(t, rec.Body.String())
	})

	// 3. A verified length terminal may have exhausted its budget in hidden
	// reasoning. The incomplete event preserves the receipt for settlement.
	t.Run("stream_verified_length_emits_response_incomplete", func(t *testing.T) {
		c, rec, info := usageRegressionContext(types.RelayFormatOpenAI, true)
		info.IsStream = true
		info.RequireDeliverableOutput = true
		sse := strings.Join([]string{
			`data: {"id":"chatcmpl-s","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":"length"}],"usage":{"prompt_tokens":613,"completion_tokens":4096,"total_tokens":4709}}`,
			"data: [DONE]",
			"",
		}, "\n")
		resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(sse))}
		usage, apiErr := OaiChatToResponsesStreamHandler(c, info, resp, nil)
		require.Nil(t, apiErr)
		require.NotNil(t, usage)
		require.Equal(t, 613, usage.PromptTokens)
		require.Equal(t, 4096, usage.CompletionTokens)
		require.Equal(t, 4709, usage.TotalTokens)
		require.True(t, info.ZTAPIMetering.UsageIntegrityComplete)
		require.NotContains(t, rec.Body.String(), `"response.failed"`)
		require.NotContains(t, rec.Body.String(), `"response.completed"`)
		require.Contains(t, rec.Body.String(), `"response.incomplete"`)
	})
	t.Run("stream_length_without_verified_usage_stays_failed", func(t *testing.T) {
		c, rec, info := usageRegressionContext(types.RelayFormatOpenAI, true)
		info.RequireDeliverableOutput = true
		sse := `data: {"id":"chatcmpl-missing","choices":[{"index":0,"delta":{},"finish_reason":"length"}]}` + "\n\ndata: [DONE]\n\n"
		usage, apiErr := OaiChatToResponsesStreamHandler(c, info, &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(sse))}, nil)
		require.Nil(t, usage)
		require.NotNil(t, apiErr)
		require.Contains(t, rec.Body.String(), `"response.failed"`)
		require.NotContains(t, rec.Body.String(), `"response.incomplete"`)
	})

	// 4. Valid tool-call-only response (empty text) still succeeds as deliverable output.
	t.Run("tool_call_without_text_is_deliverable", func(t *testing.T) {
		c, rec, info := usageRegressionContext(types.RelayFormatOpenAI, true)
		info.RequireDeliverableOutput = true
		raw := `{"id":"chatcmpl-tool","object":"chat.completion","model":"claude-haiku-5-5","choices":[{"index":0,"message":{"role":"assistant","content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"a.txt\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":20,"completion_tokens":12,"total_tokens":32}}`
		resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(raw))}
		usage, apiErr := OaiChatToResponsesHandler(c, info, resp, nil)
		require.Nil(t, apiErr)
		require.NotNil(t, usage)
		require.Contains(t, rec.Body.String(), `"function_call"`)
	})
}
