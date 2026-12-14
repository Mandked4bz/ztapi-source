package dto

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestChatPreConsumeCountsToolCallsAndReasoningWithoutContent(t *testing.T) {
	const calls = `[{"id":"lookup-1","type":"function","function":{"name":"lookup","arguments":"{}"}}]`
	var request GeneralOpenAIRequest
	require.NoError(t, common.UnmarshalJsonStr(`{"max_tokens":64000,"messages":[
		{"role":"assistant","content":null,"tool_calls":`+calls+`,"reasoning_content":"\u4f60","reasoning":"alternate"},
		{"role":"assistant","content":"","reasoning":"continue"},
		{"role":"tool","tool_call_id":"lookup-1","content":"already counted"}
	]}`, &request))
	extra, output, err := request.EstimatePreConsumeTokens(4096)
	require.NoError(t, err)
	require.Equal(t, 32, extra)
	require.Equal(t, 64000, output)
	meta := request.GetTokenCountMeta()
	require.Contains(t, meta.CombineText, "already counted")
	require.NotContains(t, meta.CombineText, "continue")
}

func TestResponsesPreConsumeCountsHistoryAndInlineFilesOnce(t *testing.T) {
	const call = `{"type":"function_call","call_id":"lookup-1","name":"lookup","arguments":"{}"}`
	const result = `{"type":"function_call_output","call_id":"lookup-1","output":[{"type":"input_text","text":"ok"}]}`
	request := OpenAIResponsesRequest{Input: json.RawMessage(`[
		{"type":"message","role":"user","content":[{"type":"input_text","text":"question"},{"type":"input_file","filename":"notes.txt","file_data":"YQ=="},{"type":"input_file","file_url":"https://example.invalid/notes.txt"}]},
		` + call + `, ` + result + `,
		{"type":"message","role":"assistant","content":[{"type":"output_text","text":"\u4f60"}]},
		{"type":"message","role":"assistant","content":[{"type":"output_text","text":"answer"}]},
		{"type":"additional_tools","tools":[{"type":"function","name":"schema_marker"}]}
	]`)}
	extra, output, err := request.EstimatePreConsumeTokens(4096)
	require.NoError(t, err)
	require.Equal(t, 64, extra)
	require.Equal(t, 4096, output)
	meta := request.GetTokenCountMeta()
	require.Contains(t, meta.CombineText, "question")
	require.Contains(t, meta.CombineText, "schema_marker")
	require.NotContains(t, meta.CombineText, "answer")
	require.Len(t, meta.Files, 1, "only the existing URL file enters the legacy media estimate")
	require.Nil(t, request.MaxOutputTokens)
}

func TestGeminiPreConsumeCountsSystemAndToolContext(t *testing.T) {
	const tools = `[{"functionDeclarations":[{"name":"lookup"}]}]`
	const call = `{"name":"lookup","args":{"city":"Paris"}}`
	const response = `{"name":"lookup","response":{"value":"ok"}}`
	var request GeminiChatRequest
	require.NoError(t, common.UnmarshalJsonStr(`{
		"tools":`+tools+`,
		"system_instruction":{"parts":[{"text":"\u4f60"}]},
		"contents":[{"parts":[{"text":"question"},{"functionCall":`+call+`},{"functionResponse":`+response+`}]}],
		"generationConfig":{"max_output_tokens":64000,"thinking_config":{"thinking_budget":1024}}
	}`, &request))
	extra, output, err := request.EstimatePreConsumeTokens(4096)
	require.NoError(t, err)
	require.Equal(t, 46, extra)
	require.Equal(t, 64000, output)
	require.Equal(t, "question", request.GetTokenCountMeta().CombineText)
}

func TestGeminiPreConsumeThinkingBudgetContract(t *testing.T) {
	for _, tc := range []struct {
		name     string
		limit    *uint
		thinking int
		output   int
	}{
		{name: "dynamic", thinking: -1, output: 4096},
		{name: "disabled", thinking: 0, output: 4096},
		{name: "positive fallback floor", thinking: 8192, output: 8192},
		{name: "explicit limit includes thinking", limit: common.GetPointer(uint(512)), thinking: 1024, output: 512},
		{name: "invalid negative", thinking: -2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			request := GeminiChatRequest{GenerationConfig: GeminiChatGenerationConfig{
				MaxOutputTokens: tc.limit, ThinkingConfig: &GeminiThinkingConfig{ThinkingBudget: &tc.thinking},
			}}
			_, output, err := request.EstimatePreConsumeTokens(4096)
			if tc.output == 0 {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
				require.Equal(t, tc.output, output)
			}
			require.Equal(t, tc.limit, request.GenerationConfig.MaxOutputTokens)
			require.Equal(t, tc.thinking, *request.GenerationConfig.ThinkingConfig.ThinkingBudget)
		})
	}
}

func TestPreConsumeTokenEstimateNumericBoundaries(t *testing.T) {
	output, err := preConsumeOutputLimit(64000, 4096)
	require.NoError(t, err)
	require.Equal(t, 64000, output)
	_, err = preConsumeOutputLimit(uint(math.MaxInt)+1, 4096)
	require.Error(t, err)
	require.Equal(t, math.MaxInt, addPreConsumeBytes(math.MaxInt-1, 4))
	require.Equal(t, math.MaxInt/3+1, addPreConsumeBytes(0, math.MaxInt))
}

func TestResponsesPreConsumeIgnoresLargeEncryptedReasoningButCountsPlainReplay(t *testing.T) {
	call := `{"type":"function_call","name":"lookup","arguments":"{}"}`
	result := `{"type":"function_call_output","output":"` + strings.Repeat("x", 100<<10) + `"}`
	plain := `,"summary":[{"type":"summary_text","text":"brief summary"}],"content":[{"type":"reasoning_text","text":"plain reasoning"}]}`
	withEnvelope := OpenAIResponsesRequest{Input: json.RawMessage(`[{"type":"reasoning","encrypted_content":"` +
		strings.Repeat("A", 800<<10) + `"` + plain + `,` + call + `,` + result + `]`)}
	withoutEnvelope := OpenAIResponsesRequest{Input: json.RawMessage(`[{"type":"reasoning"` + plain + `,` + call + `,` + result + `]`)}
	extra, output, err := withEnvelope.EstimatePreConsumeTokens(4096)
	require.NoError(t, err)
	without, _, err := withoutEnvelope.EstimatePreConsumeTokens(4096)
	require.NoError(t, err)
	require.Equal(t, without, extra)
	require.Equal(t, 4096, output)
	require.Greater(t, extra, (100<<10)/3)
	require.Less(t, extra, 35<<10)
	require.Empty(t, withEnvelope.GetTokenCountMeta().CombineText)
}
