//go:build s89offline

package router

import (
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestS89GeminiHTTP(t *testing.T) {
	t.Setenv("ZTAPI_HEALTH_ENABLED", "false")
	t.Setenv("ZTAPI_HOSTED_SEARCH_ENABLED", "0")
	t.Setenv("ZTAPI_UPSTREAM_MASTER_KEY", strings.Repeat("synthetic", 5))
	t.Setenv("ZTAPI_PROFIT_PUBLICATION_HMAC", strings.Repeat("4c", 32))
	prev := common.TranslateMessage
	t.Cleanup(func() { common.TranslateMessage = prev })
	require.NoError(t, i18n.Init())
	service.InitTokenEncoders()
	if service.GetHttpClient() == nil {
		service.InitHttpClient()
	}
	db, engine, user, _, key := partialImageRouterFixture(t, "https://fixture.invalid")
	origin := types.QianxingGeminiOrigin
	models := []string{"gemini-4-hydrogen", "gemini-helium", "gemini-4-neon"}
	ch := model.Channel{Id: 15, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Name: "s89-fixture", Key: "unusable-synthetic-marker", BaseURL: &origin, Models: strings.Join(models, ","), Group: "default", ZTAPIManaged: true, ZTAPIFamily: model.ZTAPIModelFamilyGemini}
	require.NoError(t, db.Create(&ch).Error)
	for _, src := range models {
		require.NoError(t, db.Create(&model.Ability{Group: "default", Model: src, ChannelId: 15, Enabled: true, Weight: 1}).Error)
		require.NoError(t, model.SeedOfflineGemini(db, src))
		pub, err := model.GetZTAPIRuntimePublication("zt-" + src)
		require.NoError(t, err)
		require.NotNil(t, pub)
	}
	client := service.GetHttpClient()
	old := client.Transport
	t.Cleanup(func() { client.Transport = old })
	calls := 0
	client.Transport = ztapiImageOfflineTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		body, e := io.ReadAll(req.Body)
		require.NoError(t, e)
		require.Equal(t, origin+"/v1/chat/completions", req.URL.String())
		var b struct {
			Model  string
			Stream bool
		}
		require.NoError(t, common.Unmarshal(body, &b))
		require.True(t, types.IsQianxingGemini(b.Model))
		require.True(t, b.Stream)
		require.Contains(t, string(body), "data:image/png;base64,")
		require.Equal(t, 2*((calls-1)%2), strings.Count(string(body), "call_s89"))
		chunk := fmt.Sprintf(`{"id":"chatcmpl-fixture","model":%q,"object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":"blue"},"finish_reason":null}]}`, b.Model)
		final := fmt.Sprintf(`{"id":"chatcmpl-fixture","model":%q,"object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":1142,"completion_tokens":29,"total_tokens":1171,"prompt_tokens_details":{"text_tokens":53,"image_tokens":1089,"audio_tokens":0},"completion_tokens_details":{"text_tokens":9,"reasoning_tokens":20},"billing_usage":{"gemini_usage_metadata":{"promptTokenCount":1142,"candidatesTokenCount":9,"thoughtsTokenCount":20,"totalTokenCount":1171,"toolUsePromptTokenCount":0,"cachedContentTokenCount":0}}}}`, b.Model)
		if calls%2 == 1 {
			name := "read_color"
			if strings.Contains(string(body), "mcp__ztapi_read_color") {
				name = "mcp__ztapi_read_color"
			}
			chunk = fmt.Sprintf(`{"id":"chatcmpl-fixture","model":%q,"object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"type":"function","id":"call_s89","function":{"name":%q,"arguments":"{}"}}]},"finish_reason":null}]}`, b.Model, name)
			final = strings.Replace(final, `"finish_reason":"stop"`, `"finish_reason":"tool_calls"`, 1)
		}
		out := "data: " + chunk + "\n\ndata: " + final + "\n\ndata: [DONE]\n\n"
		return &http.Response{Request: req, StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}, "X-Oneapi-Request-Id": {fmt.Sprintf("20270101010203000000000000012345678%04d", calls)}}, Body: io.NopCloser(strings.NewReader(out))}, nil
	})
	const png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="
	for _, src := range models {
		for _, route := range []struct{ path, wire string }{
			{"chat/completions", `"max_tokens":1024,"messages":[{"role":"user","content":[{"type":"text","text":"color?"},{"type":"image_url","image_url":{"url":"data:image/png;base64,%s"}}]},{"role":"assistant","content":"","tool_calls":[{"id":"call_s89","type":"function","function":{"name":"read_color","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_s89","content":"done"}]`},
			{"responses", `"max_output_tokens":1024,"input":[{"role":"user","content":[{"type":"input_text","text":"color?"},{"type":"input_image","image_url":"data:image/png;base64,%s"}]},{"type":"function_call","call_id":"call_s89","name":"read_color","arguments":"{}"},{"type":"function_call_output","call_id":"call_s89","output":"done"}]`},
			{"messages", `"max_tokens":1024,"messages":[{"role":"user","content":[{"type":"text","text":"color?"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"%s"}}]},{"role":"assistant","content":[{"type":"tool_use","id":"call_s89","name":"read_color","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"call_s89","content":"done"}]}]`},
		} {
			wire := fmt.Sprintf(`{"model":"zt-%s","stream":true,`+route.wire+`}`, src, png)
			tools := map[string]string{
				"chat/completions": `{"type":"function","function":{"name":"read_color","parameters":{"type":"object"}}}`,
				"responses":        `{"type":"function","name":"read_color","parameters":{"type":"object"}}`,
				"messages":         `{"name":"read_color","input_schema":{"type":"object"}}`}
			wire = strings.Replace(wire, `"stream":true`, `"stream":true,"tools":[`+tools[route.path]+`]`, 1)
			for turn := 0; turn < 2; turn++ {
				wire := s89WireTurn(t, wire, turn)
				req := httptest.NewRequest("POST", "/v1/"+route.path, strings.NewReader(wire))
				req.Header.Set("Authorization", "Bearer "+key)
				req.Header.Set("Content-Type", "application/json")
				rec := httptest.NewRecorder()
				before := calls
				engine.ServeHTTP(rec, req)
				require.Equal(t, 200, rec.Code, route.path+" "+rec.Body.String())
				require.Equal(t, before+1, calls, route.path)
				require.Contains(t, rec.Body.String(), []string{"call_s89", "blue"}[turn])
				var row model.ZTAPIRequestSettlement
				require.NoError(t, db.Where("user_id = ?", user.Id).Last(&row).Error)
				require.Equal(t, "settled", row.Status, route.path+" "+row.MissingDimensionsJSON)
				require.Positive(t, row.ChargedQuota)
				var sum int64
				require.NoError(t, db.Model(&model.BalanceLedger{}).Select("SUM(delta)").Where("request_id = ?", row.RequestID).Scan(&sum).Error)
				require.Equal(t, -row.ChargedQuota, sum)
				t.Log(src, route.path, turn, row.ChargedQuota)
			}
		}
	}
	require.Equal(t, 18, calls)
}

func s89WireTurn(t *testing.T, wire string, turn int) string {
	if turn != 0 {
		return wire
	}
	var data map[string]any
	require.NoError(t, common.Unmarshal([]byte(wire), &data))
	for _, key := range []string{"input", "messages"} {
		if v, ok := data[key].([]any); ok {
			data[key] = v[:1]
		}
	}
	raw, err := common.Marshal(data)
	require.NoError(t, err)
	return string(raw)
}
