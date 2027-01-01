package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service/openaicompat"
	"github.com/QuantumNous/new-api/types"
	"net/http"
	"strings"
	"testing"
)

func TestS89Bridge(t *testing.T) {
	for _, model := range []string{"gemini-4-hydrogen", "gemini-4-neon", "gemini-helium"} {
		var res dto.OpenAIResponsesRequest
		if err := common.UnmarshalJsonStr(`{"input":[{"role":"user","content":"slot A"},{"type":"function_call","call_id":"call_s89","name":"get_code","arguments":"{}"},{"type":"function_call_output","call_id":"call_s89","output":"done"}]}`, &res); err != nil {
			t.Fatal(err)
		}
		res.Model = model
		bridged, err := openaicompat.ResponsesRequestToChatCompletionsRequest(&res)
		if err != nil {
			t.Fatal(err)
		}
		var msg dto.ClaudeRequest
		if err := common.UnmarshalJsonStr(`{"max_tokens":1024,"messages":[{"role":"user","content":"slot A"},{"role":"assistant","content":[{"type":"tool_use","id":"call_s89","name":"get_code","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"call_s89","content":"done"}]}]}`, &msg); err != nil {
			t.Fatal(err)
		}
		msg.Model = model
		chat, err := ClaudeToOpenAIRequest(msg, &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{UpstreamModelName: model}})
		if err != nil {
			t.Fatal(err)
		}
		for _, r := range []*dto.GeneralOpenAIRequest{chat, bridged.Request} {
			b, e := common.Marshal(r)
			if e != nil || r.Model != model || strings.Count(string(b), "call_s89") != 2 || !strings.Contains(string(b), `"role":"tool"`) || !strings.Contains(string(b), "done") || strings.Contains(string(b), "thoughtSignature") {
				t.Fatalf("tool bridge %s: %s", model, b)
			}
		}
	}
}
func TestS89ID(t *testing.T) {
	path := "/v1/chat/completions"
	req, _ := http.NewRequest(http.MethodPost, types.QianxingGeminiOrigin+path, nil)
	for _, tc := range []struct {
		one, newer []string
		ok         bool
	}{
		{[]string{"wire123"}, nil, true}, {[]string{"wire123"}, []string{"wire123"}, true}, {nil, []string{"wire123"}, false}, {[]string{"wire123", "wire123"}, nil, false}, {[]string{"wire123"}, []string{"other"}, false}, {nil, nil, false},
	} {
		r := &http.Response{Request: req, Header: http.Header{}}
		if tc.one != nil {
			r.Header[common.RequestIdKey] = tc.one
		}
		if tc.newer != nil {
			r.Header["X-New-Api-Request-Id"] = tc.newer
		}
		id, bad := ztapiQianxingBillingRequestID(r, 15, path, "")
		if tc.ok != (!bad && id == "wire123") {
			t.Fatalf("receipt %v", tc)
		}
	}
}
