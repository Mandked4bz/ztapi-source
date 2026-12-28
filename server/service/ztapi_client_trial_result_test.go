package service

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
)

func TestTrialResultObserver(t *testing.T) {
	a := &model.ZTAPIRequestAttempt{Attempt: 1, ChannelID: 13, Protocol: "/v1/responses"}
	session := &ztapiDurableBilling{attempt: a}
	require.Nil(t, TrialResultObserver(&relaycommon.RelayInfo{Billing: session}))
	a.TrialGrantID = 42
	const start = `{"type":"response.created","response":{"id":"resp_1234"}}`
	const text = `{"type":"response.output_text.delta","delta":"ok"}`
	const end = `{"type":"response.completed","response":{"id":"resp_1234","status":"completed","usage":{"output_tokens":1}}}`
	const tool = `{"type":"response.output_item.done","item":{"type":"function_call","name":"check","call_id":"test","status":"completed","arguments":"{}"}}`
	for _, tt := range []struct {
		name   string
		want   int
		frames []string
	}{
		{"tool", 42, []string{start, tool, end}},
		{"no arguments object", 0, []string{start, strings.Replace(tool, "{}", "[]", 1), end}},
		{"malformed arguments", 0, []string{start, strings.Replace(tool, "{}", "{", 1), end}},
		{"no completed", 0, []string{start, text}},
		{"no creation", 0, []string{text, end}},
		{"unrelated response", 0, []string{start, text, strings.Replace(end, "resp_1234", "resp_other", 1)}},
		{"refused", 0, []string{start, text, `{"type":"response.refusal.done"}`, end}},
		{"incomplete", 0, []string{start, text, strings.Replace(end, `"status":"completed"`, `"status":"incomplete"`, 1)}},
		{"zero output", 0, []string{start, text, strings.Replace(end, `"output_tokens":1`, `"output_tokens":0`, 1)}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			s := &ztapiDurableBilling{attempt: a}
			observe := TrialResultObserver(&relaycommon.RelayInfo{Billing: s})
			require.NotNil(t, observe)
			for _, payload := range tt.frames {
				var event dto.ResponsesStreamResponse
				require.NoError(t, common.UnmarshalJsonStr(payload, &event))
				observe(&event)
			}
			require.Equal(t, tt.want, s.trialResultGrantID)
		})
	}
}
