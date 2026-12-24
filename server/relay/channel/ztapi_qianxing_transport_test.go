package channel

import (
	"crypto/sha256"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestZTAPIQianxingStripsOnlyOutboundControls(t *testing.T) {
	for _, target := range []string{"https://fast.qianxing.pro/v1/responses", "https://qianxing.pro/v1/chat/completions"} {
		t.Run(target, func(t *testing.T) {
			wire := []byte(`{"model":"gpt-6.2-astra","service_tier":"fast","prompt_cache_retention":"24h","prompt_cache_options":{"ttl":"12h"},"metadata":{"service_tier":"priority","prompt_cache_retention":"24h"},"input":"<>&"}`)
			original := sha256.Sum256(wire)
			req, err := http.NewRequest(http.MethodPost, target, strings.NewReader(string(wire)))
			require.NoError(t, err)
			req.Header.Set("Content-Type", "application/json")
			require.True(t, isQianxingTextTransport(req))
			require.Nil(t, stripQianxingOutboundControls(req, true))
			data, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			require.Equal(t, original, sha256.Sum256(wire))
			require.False(t, gjson.GetBytes(data, "service_tier").Exists())
			require.False(t, gjson.GetBytes(data, "prompt_cache_retention").Exists())
			require.False(t, gjson.GetBytes(data, "prompt_cache_options").Exists())
			require.Equal(t, "priority", gjson.GetBytes(data, "metadata.service_tier").String())
			require.Equal(t, "24h", gjson.GetBytes(data, "metadata.prompt_cache_retention").String())
			require.Equal(t, "<>&", gjson.GetBytes(data, "input").String())
			require.Equal(t, int64(len(data)), req.ContentLength)
			replay, err := req.GetBody()
			require.NoError(t, err)
			defer replay.Close()
			again, err := io.ReadAll(replay)
			require.NoError(t, err)
			require.Equal(t, data, again)
		})
	}
}
func TestZTAPIClaude56ToolFreeProof(t *testing.T) {
	for _, c := range []struct {
		extra string
		ok    bool
	}{
		{"", true}, {`,"tools":[]`, true}, {`,"tools":[{"type":"web_search"}]`, false}, {`,"tools":[],"tools":[]`, false}, {`,"Tools":[]`, false}, {`,"tool_choice":{}`, false}, {`,"web_search":true`, false},
	} {
		require.Equal(t, c.ok, qianxingToolFreeWire([]byte(`{"model":"claude-sonnet-5-6","messages":[{"role":"user","content":"hello"}]`+c.extra+"}"), "claude-sonnet-5-6"))
	}
}

func TestZTAPIQianxingRemovesPerPartCacheTTL(t *testing.T) {
	wire := `{"input":[{"role":"developer","content":[{"type":"input_text","text":"<>&","prompt_cache_breakpoint":{"mode":"explicit","ttl":"12h"}}]},{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,abc="}]}],"tools":[{"parameters":{"properties":{"prompt_cache_breakpoint":{"type":"string"}}}}]}`
	req, err := http.NewRequest(http.MethodPost, "https://fast.qianxing.pro/v1/responses", strings.NewReader(wire))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	require.Nil(t, stripQianxingOutboundControls(req, false))
	require.Nil(t, req.GetBody, "the unsafe transport must not retain a rewind factory")
	data, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	require.False(t, gjson.GetBytes(data, "input.0.content.0.prompt_cache_breakpoint").Exists())
	require.Equal(t, "<>&", gjson.GetBytes(data, "input.0.content.0.text").String())
	require.Equal(t, "data:image/png;base64,abc=", gjson.GetBytes(data, "input.1.content.0.image_url").String())
	require.Equal(t, "string", gjson.GetBytes(data, "tools.0.parameters.properties.prompt_cache_breakpoint.type").String())
}

func TestZTAPIQianxingTierFilterFailsClosed(t *testing.T) {
	for _, input := range []string{`{"service_tier":"fast","SERVICE_TIER":"priority"}`, `{"prompt_cache_retention":"24h","PROMPT_CACHE_RETENTION":"in_memory"}`, `{"service_tier":`, `["fast"]`} {
		req, err := http.NewRequest(http.MethodPost, "https://fast.qianxing.pro/v1/responses", strings.NewReader(input))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		apiErr := stripQianxingOutboundControls(req, true)
		require.NotNil(t, apiErr, "%s", input)
		require.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	}
	for _, target := range []string{"https://fast.qianxing.pro.example.com/v1/responses", "https://fast.qianxing.pro/v1/images/edits", "https://api.openai.com/v1/responses"} {
		req, err := http.NewRequest(http.MethodPost, target, nil)
		require.NoError(t, err)
		require.False(t, isQianxingTextTransport(req))
	}
}
