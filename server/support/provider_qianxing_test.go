package support

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func qianxingFixtureConfig() ProviderConfig {
	return ProviderConfig{Supplier: "qianxing", Endpoint: "https://fast.qianxing.pro/v1/responses",
		APIKey: "synthetic-dedicated-key-unused-by-transport", Model: QianxingGPT62Sol, ChannelID: 13,
		Group: "codex-\u7a33\u5b9a-\u514d\u8d39fast\u6a21\u5f0f", VisionEnabled: true, QuoteEvidence: qianxingSupportQuote}
}

// Counts and attribution structure from supplier-matrix.jsonl: low and stream_image.
const qianxingLowUsage = `{"input_tokens":40,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0,"cache_write_tokens_details":{"ttl_30m_tokens":0,"ttl_12h_tokens":0}},"output_tokens":114,"output_tokens_details":{"reasoning_tokens":53},"total_tokens":154,"attribution":{"items":{"msg_fixture_input":{"input_tokens":38,"cached_tokens":0,"cache_write_tokens":0,"output_tokens":0},"msg_fixture_output":{"input_tokens":0,"cached_tokens":0,"cache_write_tokens":0,"output_tokens":61},"rs_fixture":{"input_tokens":2,"cached_tokens":0,"cache_write_tokens":0,"output_tokens":53}}}}`
const qianxingImageUsage = `{"input_tokens":21,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0,"cache_write_tokens_details":{"ttl_30m_tokens":0,"ttl_12h_tokens":0}},"output_tokens":5,"output_tokens_details":{"reasoning_tokens":0},"total_tokens":26,"attribution":{"items":{"msg_fixture_input":{"input_tokens":19,"cached_tokens":0,"cache_write_tokens":0,"output_tokens":0},"msg_fixture_output":{"input_tokens":2,"cached_tokens":0,"cache_write_tokens":0,"output_tokens":5}}}}`
const qianxingResponse = `{"id":"resp_fixture","status":"completed","output":[{"type":"reasoning","content":[{"type":"output_text","text":"private thoughts"}]},{"type":"message","role":"assistant","content":[{"type":"output_text","text":"fixture answer"}]}],"usage":`

func TestQianxingSupportResponsesUseFrozenWireAndRates(t *testing.T) {
	cfg := qianxingFixtureConfig()
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, image.NewGray(image.Rect(0, 0, 2, 2))))
	for _, tc := range []struct {
		name, usage, cost string
		image             *ImageInput
	}{{"text", qianxingLowUsage, "0.000036802413", nil},
		{"image", qianxingImageUsage, "0.000002775264", &ImageInput{"image/png", base64.StdEncoding.EncodeToString(buf.Bytes())}}} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			rt := grayTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				require.Equal(t, cfg.Endpoint, r.URL.String())
				require.Equal(t, "Bearer "+cfg.APIKey, r.Header.Get("Authorization"))
				var body map[string]any
				require.NoError(t, common.DecodeJson(r.Body, &body))
				require.Len(t, body, 7)
				require.Equal(t, false, body["store"])
				require.Equal(t, false, body["stream"])
				require.Equal(t, float64(1024), body["max_output_tokens"])
				require.Equal(t, map[string]any{"effort": "low"}, body["reasoning"])
				require.Equal(t, "policy", body["instructions"])
				require.Equal(t, QianxingGPT62Sol, body["model"])
				input := body["input"].([]any)
				require.Len(t, input, 3)
				require.Equal(t, map[string]any{"role": "assistant", "content": "prior"}, input[1])
				content := input[2].(map[string]any)["content"]
				if tc.image == nil {
					require.Equal(t, "OCR and user message", content)
				} else {
					current := content.([]any)
					require.Equal(t, map[string]any{"type": "input_text", "text": "OCR and user message"}, current[0])
					require.Equal(t, map[string]any{"type": "input_image", "detail": "auto", "image_url": "data:image/png;base64," + tc.image.DataBase64}, current[1])
				}
				return &http.Response{StatusCode: 200, Header: http.Header{"X-Request-Id": {"req_fixture"}},
					Body: io.NopCloser(strings.NewReader(qianxingResponse + tc.usage + "}"))}, nil
			})
			p, err := NewHTTPProvider(cfg, &http.Client{Transport: rt})
			require.NoError(t, err)
			out, err := p.Complete(context.Background(), ProviderInput{Messages: []PromptMessage{{"system", "policy"}, {"user", "earlier"}, {"assistant", "prior"}, {"user", "OCR and user message"}}, Image: tc.image})
			require.NoError(t, err)
			require.Equal(t, 1, calls)
			require.Equal(t, "fixture answer", out.Content)
			require.Equal(t, "req_fixture", out.UpstreamRequestID)
			require.Equal(t, tc.cost, *out.QuoteCostU)
			require.Nil(t, out.UpstreamCredit)
		})
	}
	require.Equal(t, "0.01638612368", qianxingSupportCost(272000, 1000, 100))
	require.Equal(t, "0.032772368024", qianxingSupportCost(272001, 1000, 100))
}

func TestQianxingSupportUnknownUsageNeverQuotesZero(t *testing.T) {
	for _, bad := range []string{
		strings.Replace(qianxingLowUsage, `"ttl_30m_tokens":0`, `"ttl_30m_tokens":1`, 1),
		strings.Replace(qianxingLowUsage, `"ttl_12h_tokens":0`, `"ttl_12h_tokens":null`, 1),
		strings.Replace(qianxingLowUsage, `"cache_write_tokens":0`, `"cache_write_tokens":1`, 1),
		strings.Replace(qianxingLowUsage, `"cached_tokens":0`, `"cached_tokens":41`, 1),
		strings.Replace(qianxingLowUsage, `"reasoning_tokens":53`, `"reasoning_tokens":115`, 1),
		strings.Replace(qianxingLowUsage, `"total_tokens":154`, `"total_tokens":155`, 1),
		strings.Replace(qianxingLowUsage, `"input_tokens":40`, `"input_tokens":-1`, 1),
		strings.Replace(qianxingLowUsage, `"input_tokens":40`, `"input_tokens":40,"undocumented_meter":0`, 1),
		strings.Replace(qianxingLowUsage, `"output_tokens":61`, `"output_tokens":61,"undocumented_fee":0`, 1),
	} {
		p, err := NewHTTPProvider(qianxingFixtureConfig(), nil)
		require.NoError(t, err)
		out, err := p.qianxingResult([]byte(qianxingResponse+bad+"}"), ProviderResult{})
		require.Error(t, err)
		require.Equal(t, "usage_conflict", out.Outcome)
		require.Nil(t, out.QuoteCostU)
		require.Empty(t, out.Content)
	}
}

func TestQianxingSupportRedirectIsNotFollowed(t *testing.T) {
	cfg := qianxingFixtureConfig()
	for _, endpoint := range []string{"https://fast.qianxing.pro:443/v1/responses",
		"https://fast.qianxing.pro/v1/responses?", "https://fast.qianxing.pro.evil.invalid/v1/responses",
		"http://fast.qianxing.pro/v1/responses", "https://fast.qianxing.pro/v1/chat/completions"} {
		other := cfg
		other.Endpoint = endpoint
		_, err := NewHTTPProvider(other, nil)
		require.Error(t, err)
	}
	count := 0
	p, err := NewHTTPProvider(cfg, &http.Client{Transport: grayTransport(func(r *http.Request) (*http.Response, error) {
		count++
		return &http.Response{StatusCode: 307, Header: http.Header{"Location": {"https://outside.example/v1/responses"}},
			Body: io.NopCloser(strings.NewReader(""))}, nil
	})})
	require.NoError(t, err)
	out, err := p.Complete(context.Background(), ProviderInput{Messages: []PromptMessage{{"user", "synthetic"}}})
	require.Error(t, err)
	require.Equal(t, "upstream_http_error", out.Outcome)
	require.Equal(t, 1, count)
}
