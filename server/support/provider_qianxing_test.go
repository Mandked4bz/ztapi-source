package support

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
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
const qianxingImageUsage = `{"input_tokens":21,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0,"cache_write_tokens_details":{"ttl_30m_tokens":0,"ttl_12h_tokens":0}},"output_tokens":5,"output_tokens_details":{"reasoning_tokens":0},"total_tokens":26,"attribution":{"items":{"msg_fixture_input":{"input_tokens":17,"cached_tokens":0,"cache_write_tokens":0,"output_tokens":0,"content":[{"type":"input_text","input_tokens":4,"cache_write_tokens":0},{"type":"input_image","input_tokens":13,"cache_write_tokens":0}]},"msg_fixture_output":{"input_tokens":2,"cached_tokens":0,"cache_write_tokens":0,"output_tokens":5}},"request_fields":{"instructions":{"input_tokens":2,"cache_write_tokens":0}}}}`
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
			require.Equal(t, "completed", out.Outcome)
			require.Equal(t, "req_fixture", out.UpstreamRequestID)
			require.Equal(t, tc.cost, *out.QuoteCostU)
			require.Nil(t, out.UpstreamCredit)
		})
	}
	require.Equal(t, "0.01638612368", qianxingSupportCost(272000, 1000, 100))
	require.Equal(t, "0.032772368024", qianxingSupportCost(272001, 1000, 100))
}

func TestQianxingSupportInstructionsAttribution(t *testing.T) {
	// The public fixture mirrors the capture's usage and reply without publishing
	// its safety identifier, cache key or supplier request IDs.
	const publicFixture = `{"id":"resp_fixture","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"\u6211\u662f\u5c0f Z\uff0c\u65e0\u6cd5\u8bfb\u53d6\u5b9e\u65f6\u949f\u8868\u3002\u4f60\u53ef\u4ee5\u770b\u4e00\u4e0b\u624b\u673a\u6216\u7535\u8111\u53f3\u4e0a\u89d2\u7684\u65f6\u95f4\u3002"}]}],"usage":{"input_tokens":24,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0,"cache_write_tokens_details":{"ttl_30m_tokens":0,"ttl_12h_tokens":0}},"output_tokens":27,"output_tokens_details":{"reasoning_tokens":0},"total_tokens":51,"attribution":{"request_fields":{"instructions":{"input_tokens":15,"cached_tokens":0,"cache_write_tokens":0,"output_tokens":0}},"items":{"msg_input":{"input_tokens":7,"cached_tokens":0,"cache_write_tokens":0,"output_tokens":0,"content":[{"input_tokens":7,"cached_tokens":0,"cache_write_tokens":0,"output_tokens":0}]},"msg_output":{"input_tokens":2,"cached_tokens":0,"cache_write_tokens":0,"output_tokens":27,"content":[{"input_tokens":2,"cached_tokens":0,"cache_write_tokens":0,"output_tokens":27}]}}}}}`
	check := func(t *testing.T, raw []byte) {
		calls := 0
		p, err := NewHTTPProvider(qianxingFixtureConfig(), &http.Client{Transport: grayTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			require.Equal(t, "https://fast.qianxing.pro/v1/responses", r.URL.String())
			return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(raw))}, nil
		})})
		require.NoError(t, err)
		out, err := p.Complete(context.Background(), ProviderInput{Messages: []PromptMessage{
			{"system", "ZTAPI support instructions"}, {"user", "What time is it?"}, {"assistant", "Prior reply"}, {"user", "Can you see the current time?"},
		}})
		require.NoError(t, err)
		require.Equal(t, 1, calls)
		require.Equal(t, "completed", out.Outcome)
		require.Equal(t, "\u6211\u662f\u5c0f Z\uff0c\u65e0\u6cd5\u8bfb\u53d6\u5b9e\u65f6\u949f\u8868\u3002\u4f60\u53ef\u4ee5\u770b\u4e00\u4e0b\u624b\u673a\u6216\u7535\u8111\u53f3\u4e0a\u89d2\u7684\u65f6\u95f4\u3002", out.Content)
		require.EqualValues(t, 24, *out.InputTokens)
		require.EqualValues(t, 27, *out.OutputTokens)
		require.Equal(t, "0.00000959276", *out.QuoteCostU)
		require.Nil(t, out.UpstreamCredit)
	}
	t.Run("public_fixture", func(t *testing.T) { check(t, []byte(publicFixture)) })
	if path := os.Getenv("ZTAPI_QIANXING_INSTRUCTIONS_FIXTURE"); path != "" {
		t.Run("captured_response_exact_bytes", func(t *testing.T) {
			raw, err := os.ReadFile(path)
			require.NoError(t, err)
			check(t, raw)
		})
	}
}

func TestQianxingSupportAttributionScansNestedCacheCounters(t *testing.T) {
	base := strings.Split(qianxingLowUsage, `,"attribution":`)[0]
	for _, tc := range []struct {
		name, data string
		valid      bool
	}{
		{"absent", "", true},
		{"null", "null", true},
		{"empty object", "{}", true},
		{"arbitrary diagnostics and exact zero", `{"request_fields":{"instructions":{"content":[{"summary":"cache_write is a label"},{"meter":{"CACHE_WRITE_tokens":0.00,"ttl_12h_tokens":0e5,"ephemeral_write_tokens":-0}}]}}}`, true},
		{"array root", "[]", false},
		{"string root", `"diagnostic"`, false},
		{"nonzero cache write", `{"items":{"msg":{"content":[[{"new_cache_write_bucket":1}]]}}}`, false},
		{"negative TTL", `{"items":[{"stats":{"ttl_other_tokens":-1}}]}`, false},
		{"ephemeral underflow", `{"items":[{"Ephemeral_write_tokens":1e-10000}]}`, false},
		{"zero string", `{"cache_write_tokens":"0"}`, false},
		{"null TTL", `{"ttl_future":null}`, false},
		{"boolean ephemeral", `{"ephemeral_write_tokens":false}`, false},
		{"object under billing key", `{"cache_write_details":{"ttl_1h":0}}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			usage := base + "}"
			if tc.data != "" {
				usage = base + `,"attribution":` + tc.data + "}"
			}
			p, err := NewHTTPProvider(qianxingFixtureConfig(), nil)
			require.NoError(t, err)
			out, err := p.qianxingResult([]byte(qianxingResponse+usage+"}"), ProviderResult{})
			if tc.valid {
				require.NoError(t, err)
				require.Equal(t, "completed", out.Outcome)
				require.Equal(t, "0.000036802413", *out.QuoteCostU)
			} else {
				require.Error(t, err)
				require.Equal(t, "usage_conflict", out.Outcome)
				require.Nil(t, out.QuoteCostU)
				require.Empty(t, out.Content)
			}
		})
	}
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
		strings.Replace(qianxingLowUsage, `"reasoning_tokens":53`, `"reasoning_tokens":53,"undocumented_fee":0`, 1),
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
