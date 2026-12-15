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

const testHaikuModel = "claude-haiku-5-5"

// Deliberately unrelated unit prices and quantities, not supplier prices.
func grayPriceConfig(t *testing.T, mutate func(map[string]any)) ProviderConfig {
	t.Helper()
	cfg := providerConfig("https://www.xcloudtoken.com")
	cfg.Model, cfg.Group, cfg.ChannelID, cfg.VisionEnabled = testHaikuModel, "claude-max", 4, true
	cfg.InputCreditPerMillion, cfg.CacheReadCreditPerMillion, cfg.OutputCreditPerMillion = "2", "3", "11"
	cfg.GroupMultiplier, cfg.CashPerCredit, cfg.QuoteEvidence = "0.4", "0.7", "synthetic-sheet-v1"
	b, err := common.Marshal(cfg)
	require.NoError(t, err)
	var wire map[string]any
	require.NoError(t, common.Unmarshal(b, &wire))
	wire["cache_write_5m_credit_per_million"], wire["cache_write_1h_credit_per_million"] = "5", "7"
	if mutate != nil {
		mutate(wire)
	}
	b, err = common.Marshal(wire)
	require.NoError(t, err)
	require.NoError(t, common.Unmarshal(b, &cfg))
	return cfg
}

type grayTransport func(*http.Request) (*http.Response, error)

func (rt grayTransport) RoundTrip(req *http.Request) (*http.Response, error) { return rt(req) }

func grayMock(t *testing.T, usage string, inspect func(*http.Request)) *HTTPProvider {
	t.Helper()
	rt := grayTransport(func(req *http.Request) (*http.Response, error) {
		if inspect != nil {
			inspect(req)
		}
		body := `{"choices":[{"message":{"content":"synthetic reply"}}],"usage":` + usage + "}"
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	p, err := NewHTTPProvider(grayPriceConfig(t, nil), &http.Client{Transport: rt})
	require.NoError(t, err)
	return p
}

const graySplit = `"cache_creation":{"ephemeral_5m_input_tokens":5,"ephemeral_1h_input_tokens":7}`
const grayNative = `"billing_usage":{"source":"claude_messages","semantic":"anthropic","claude_usage":{"input_tokens":13,"cache_read_input_tokens":3,"output_tokens":17,"cache_creation_input_tokens":12,` + graySplit + `}}`
const grayInclusive = `{"prompt_tokens":28,"completion_tokens":17,"prompt_tokens_details":{"cached_tokens":3,"cached_creation_tokens":12},"claude_cache_creation_5_m_tokens":5,"claude_cache_creation_1_h_tokens":7}`

func TestGrayHaikuImageAndOCRInSameUserTurn(t *testing.T) {
	var data bytes.Buffer
	require.NoError(t, png.Encode(&data, image.NewGray(image.Rect(0, 0, 2, 3))))
	img := &ImageInput{MIMEType: "image/png", DataBase64: base64.StdEncoding.EncodeToString(data.Bytes())}
	calls := 0
	p := grayMock(t, grayInclusive, func(req *http.Request) {
		calls++
		require.Equal(t, "/v1/chat/completions", req.URL.Path)
		require.Equal(t, http.MethodPost, req.Method)
		var wire map[string]any
		require.NoError(t, common.DecodeJson(req.Body, &wire))
		require.NotContains(t, wire, "thinking")
		require.Equal(t, float64(1024), wire["max_tokens"])
		require.Equal(t, false, wire["stream"])
		require.Equal(t, testHaikuModel, wire["model"])
		msg := wire["messages"].([]any)[1].(map[string]any)
		require.Equal(t, "user", msg["role"])
		parts := msg["content"].([]any)
		require.Len(t, parts, 2)
		require.Equal(t, map[string]any{"type": "text", "text": "synthetic OCR 422"}, parts[0])
		require.Equal(t, map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64," + img.DataBase64}}, parts[1])
	})
	messages := []PromptMessage{{"system", "policy"}, {"user", "synthetic OCR 422"}}
	_, err := p.Complete(context.Background(), ProviderInput{messages, img})
	require.NoError(t, err)
	require.Equal(t, 1, calls)
	require.Equal(t, "synthetic OCR 422", messages[1].Content)
}

func TestGrayHaikuBalancedPricing(t *testing.T) {
	for _, wire := range []string{grayInclusive, `{"prompt_tokens":28,"completion_tokens":17,"total_tokens":45,` + grayNative + `}`, `{"prompt_tokens":13,"completion_tokens":17,"total_tokens":30,"output_tokens":0,` + grayNative + `}`} {
		result, err := grayMock(t, wire, nil).Complete(context.Background(), ProviderInput{})
		require.NoError(t, err)
		require.Equal(t, "completed", result.Outcome)
		require.EqualValues(t, 28, *result.InputTokens)
		require.EqualValues(t, 17, *result.OutputTokens)
		require.EqualValues(t, 3, *result.CacheReadTokens)
		// (13*2 + 3*3 + 5*5 + 7*7 + 17*11) * 0.4 * 0.7 / 1M.
		require.Equal(t, "0.0001184", *result.UpstreamCredit)
		require.Equal(t, "0.00008288", *result.QuoteCostU)
		var evidence map[string]any
		require.NoError(t, common.UnmarshalJsonStr(result.QuoteEvidence, &evidence))
		require.Equal(t, "synthetic-sheet-v1", evidence["source"])
		require.Equal(t, "dedicated", evidence["credential_scope"])
		require.Equal(t, float64(5), evidence["cache_write_5m_tokens"])
		require.Equal(t, float64(7), evidence["cache_write_1h_tokens"])
		require.Equal(t, float64(13), evidence["uncached_input_tokens"])
		require.Equal(t, "5", evidence["cache_write_5m_credit_per_million"])
		require.Equal(t, "7", evidence["cache_write_1h_credit_per_million"])
		require.Equal(t, "0.4", evidence["group_multiplier"])
		require.Equal(t, "0.7", evidence["cash_per_credit"])
	}
}

func TestGrayHaikuUnknownIsNotZero(t *testing.T) {
	for name, wire := range map[string]string{
		"no_usage": "null", "no_cache": `{"prompt_tokens":28,"completion_tokens":17}`,
		"unknown_write":        `{"prompt_tokens":28,"completion_tokens":17,"prompt_tokens_details":{"cached_tokens":0}}`,
		"missing_tier":         strings.Replace(grayInclusive, `,"claude_cache_creation_1_h_tokens":7`, "", 1),
		"aggregate_conflict":   strings.Replace(grayInclusive, `"cached_creation_tokens":12`, `"cached_creation_tokens":13`, 1),
		"total_conflict":       `{"total_tokens":200,` + grayInclusive[1:],
		"conflicting_read":     `{"prompt_cache_hit_tokens":0,` + grayInclusive[1:],
		"negative":             strings.Replace(grayInclusive, `":7}`, `":-7}`, 1),
		"wrapped_conflict":     `{"prompt_tokens":29,` + grayNative + `}`,
		"unknown_ttl":          `{"cache_write_2h_tokens":1,` + grayInclusive[1:],
		"native_without_scope": `{"input_tokens":13,"output_tokens":17,"cache_read_input_tokens":3,"cache_creation_input_tokens":12}`,
		"paid_web_search":      `{"server_tool_use":{"web_search_requests":1},` + grayInclusive[1:],
		"regional_geo":         `{"inference_geo":"us",` + grayInclusive[1:],
		"priority_tier":        `{"service_tier":"priority",` + grayInclusive[1:],
		"nonzero_null_cache":   `{"input_tokens":13,"output_tokens":17,"cache_read_input_tokens":3,"cache_creation_input_tokens":12,"cache_creation":null}`,
	} {
		t.Run(name, func(t *testing.T) {
			r, _ := grayMock(t, wire, nil).Complete(context.Background(), ProviderInput{})
			require.Nil(t, r.QuoteCostU)
			require.Nil(t, r.UpstreamCredit)
		})
	}
}

func TestGrayHaikuRequiresScopedAndBoundedQuote(t *testing.T) {
	for _, tc := range []struct{ field, value string }{
		{"group", "other"}, {"model", "claude-other"}, {"cache_write_5m_credit_per_million", ""},
		{"cache_write_1h_credit_per_million", "0"}, {"cache_read_credit_per_million", "0"},
		{"input_credit_per_million", "1e5"}, {"group_multiplier", "-1"}, {"cash_per_credit", "1000001"},
		{"quote_evidence", "   "},
	} {
		t.Run(tc.field, func(t *testing.T) {
			cfg := grayPriceConfig(t, func(fields map[string]any) { fields[tc.field] = tc.value })
			_, err := NewHTTPProvider(cfg, nil)
			require.Error(t, err)
		})
	}
}

func TestGrayHaikuNativeMessages(t *testing.T) {
	cfg := grayPriceConfig(t, nil)
	cfg.Endpoint = strings.TrimSuffix(cfg.Endpoint, "/chat/completions") + "/messages"
	var data bytes.Buffer
	require.NoError(t, png.Encode(&data, image.NewGray(image.Rect(0, 0, 3, 2))))
	img := &ImageInput{"image/png", base64.StdEncoding.EncodeToString(data.Bytes())}
	rt := grayTransport(func(req *http.Request) (*http.Response, error) {
		require.Equal(t, "/v1/messages", req.URL.Path)
		require.True(t, req.Header.Get("x-api-key") == cfg.APIKey)
		require.Empty(t, req.Header.Get("Authorization"))
		require.Equal(t, "2023-06-01", req.Header.Get("anthropic-version"))
		var wire map[string]any
		require.NoError(t, common.DecodeJson(req.Body, &wire))
		require.Equal(t, "synthetic policy", wire["system"])
		require.NotContains(t, wire, "thinking")
		require.Equal(t, float64(1024), wire["max_tokens"])
		msgs := wire["messages"].([]any)
		require.Len(t, msgs, 1)
		parts := msgs[0].(map[string]any)["content"].([]any)
		require.Equal(t, map[string]any{"type": "text", "text": "synthetic OCR"}, parts[0])
		require.Equal(t, map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": img.DataBase64}}, parts[1])
		body := `{"type":"message","role":"assistant","content":[{"type":"text","text":"native reply"}],"usage":{"input_tokens":13,"output_tokens":17,"cache_read_input_tokens":3,"cache_creation_input_tokens":12,"service_tier":"standard","inference_geo":"not_available","server_tool_use":null,` + graySplit + `}}`
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	p, err := NewHTTPProvider(cfg, &http.Client{Transport: rt})
	require.NoError(t, err)
	r, err := p.Complete(context.Background(), ProviderInput{[]PromptMessage{{"system", "synthetic policy"}, {"user", "synthetic OCR"}}, img})
	require.NoError(t, err)
	require.Equal(t, "native reply", r.Content)
	require.EqualValues(t, 28, *r.InputTokens)
	require.Equal(t, "0.00008288", *r.QuoteCostU)

	// Verify zero-cache native messages with null cache_creation and zero web_search_requests (exact live #129 shape)
	rtZeroCache := grayTransport(func(req *http.Request) (*http.Response, error) {
		body := `{"type":"message","role":"assistant","content":[{"type":"text","text":"native zero cache"}],"usage":{"input_tokens":1604,"output_tokens":695,"cache_read_input_tokens":0,"cache_creation_input_tokens":0,"cache_creation":null,"service_tier":"standard","inference_geo":"not_available","server_tool_use":{"web_search_requests":0}}}`
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	pZero, err := NewHTTPProvider(cfg, &http.Client{Transport: rtZeroCache})
	require.NoError(t, err)
	rZero, err := pZero.Complete(context.Background(), ProviderInput{[]PromptMessage{{"user", "ping"}}, nil})
	require.NoError(t, err)
	require.Equal(t, "completed", rZero.Outcome)
	require.EqualValues(t, 1604, *rZero.InputTokens)
	require.EqualValues(t, 695, *rZero.OutputTokens)
	require.EqualValues(t, 0, *rZero.CacheReadTokens)

	cfg.Model = "deepseek-flash"
	_, err = NewHTTPProvider(cfg, nil)
	require.Error(t, err)
}

func TestGrayHaikuNativeThinkingIsIncludedInOutput(t *testing.T) {
	cfg := grayPriceConfig(t, nil)
	cfg.Endpoint = strings.TrimSuffix(cfg.Endpoint, "/chat/completions") + "/messages"
	var baseline string
	for _, tc := range []struct {
		name, extra string
		ok          bool
	}{
		{"legacy", "", true},
		{"zero", `,"output_tokens_details":{"thinking_tokens":0}`, true},
		{"subset", `,"output_tokens_details":{"thinking_tokens":7}`, true},
		{"negative", `,"output_tokens_details":{"thinking_tokens":-1}`, false},
		{"over_output", `,"output_tokens_details":{"thinking_tokens":18}`, false},
		{"unknown", `,"output_tokens_details":{"thinking_tokens":0,"new_meter":0}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := grayTransport(func(req *http.Request) (*http.Response, error) {
				require.Equal(t, "/v1/messages", req.URL.Path)
				body := `{"type":"message","role":"assistant","content":[{"type":"text","text":"synthetic reply"}],"usage":{"input_tokens":13,"output_tokens":17,"cache_read_input_tokens":0,"cache_creation_input_tokens":0,"cache_creation":{},"service_tier":"standard","inference_geo":"global"` + tc.extra + `}}`
				return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			p, err := NewHTTPProvider(cfg, &http.Client{Transport: rt})
			require.NoError(t, err)
			r, err := p.Complete(context.Background(), ProviderInput{})
			if !tc.ok {
				require.ErrorIs(t, err, errHaikuUsage)
				require.Nil(t, r.QuoteCostU)
				return
			}
			require.NoError(t, err)
			q, ok := ReadHaikuQuote(FinancialUsage{Model: HaikuModel, InputTokenScope: "inclusive",
				InputTokens: r.InputTokens, OutputTokens: r.OutputTokens, CacheReadTokens: r.CacheReadTokens,
				UpstreamCredit: r.UpstreamCredit, QuoteCostU: r.QuoteCostU, QuoteEvidence: r.QuoteEvidence})
			require.True(t, ok)
			require.EqualValues(t, 17, q.Output)
			if tc.name == "legacy" {
				baseline = r.QuoteEvidence
			} else {
				require.Equal(t, baseline, r.QuoteEvidence)
			}
		})
	}
}

func TestGrayHaikuWrappedThinkingMustAgree(t *testing.T) {
	native := strings.TrimSuffix(grayNative, "}}") + `,"output_tokens_details":{"thinking_tokens":7}}}`
	prefix := `{"prompt_tokens":28,"completion_tokens":17,"output_tokens_details":{"reasoning_tokens":`
	for _, tc := range []struct {
		count string
		ok    bool
	}{{"7", true}, {"8", false}} {
		r, err := grayMock(t, prefix+tc.count+`},`+native+"}", nil).Complete(context.Background(), ProviderInput{})
		if !tc.ok {
			require.ErrorIs(t, err, errHaikuUsage)
			require.Nil(t, r.QuoteCostU)
			continue
		}
		require.NoError(t, err)
		require.Equal(t, "0.00008288", *r.QuoteCostU)
	}
}
