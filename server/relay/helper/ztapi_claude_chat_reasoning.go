package helper

import (
	"strings"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// ztapiClaudeChatReasoningFields are the reasoning controls the supplier's
// Chat Completions endpoint refuses for Claude. Any of them, with any value,
// is answered 422 unsupported_conversation_shape; verified 2026-10-16 for
// reasoning_effort low/high and thinking enabled. Claude Code sends an effort
// on every turn, so forwarding it failed nearly every Claude Code request.
var ztapiClaudeChatReasoningFields = []string{"reasoning_effort", "thinking", "reasoning", "enable_thinking"}

var ztapiClaudeSamplingFields = []string{"temperature", "top_p", "top_k"}

func ztapiClaudeRejectsCustomSampling(sourceModel string) bool {
	model := strings.ToLower(strings.TrimSpace(sourceModel))
	for _, prefix := range []string{
		"claude-opus-4-7",
		"claude-opus-4-8",
		"claude-haiku-5",
		"claude-sonnet-5",
		"claude-opus-5",
		"claude-fable-5",
	} {
		if strings.HasPrefix(model, prefix) {
			return true
		}
	}
	return false
}

// stripZTAPIClaudeUnsupportedSampling removes sampling controls (temperature,
// top_p, top_k) from Claude 4.7/4.8/5.x models and bridged Qianxing Codex
// Responses requests that reject non-default sampling with HTTP 400.
func stripZTAPIClaudeUnsupportedSampling(info *relaycommon.RelayInfo, body []byte, format types.RelayFormat) []byte {
	if info == nil || info.ZTAPIPublicationSnapshot == nil {
		return body
	}
	codexResponses := format == types.RelayFormatOpenAIResponses && ZTAPIManagedQianxingCodexRequiresResponses(info)
	if !codexResponses && !ztapiClaudeRejectsCustomSampling(info.ZTAPIPublicationSnapshot.SourceModel) {
		return body
	}
	switch format {
	case types.RelayFormatOpenAI, types.RelayFormatClaude, types.RelayFormatOpenAIResponses:
	default:
		return body
	}
	for _, field := range ztapiClaudeSamplingFields {
		if !gjson.GetBytes(body, field).Exists() {
			continue
		}
		if updated, err := sjson.DeleteBytes(body, field); err == nil {
			body = updated
		}
	}
	return body
}

// stripZTAPIClaudeChatReasoning removes reasoning controls from a managed
// Claude request bound for Chat Completions. Removing unsupported controls
// does not guarantee that the supplier disables hidden reasoning.
func stripZTAPIClaudeChatReasoning(info *relaycommon.RelayInfo, body []byte, format types.RelayFormat) []byte {
	if format != types.RelayFormatOpenAI || info == nil || info.ZTAPIPublicationSnapshot == nil ||
		!strings.HasPrefix(strings.ToLower(info.ZTAPIPublicationSnapshot.SourceModel), "claude-") {
		return body
	}
	for _, field := range ztapiClaudeChatReasoningFields {
		if !gjson.GetBytes(body, field).Exists() {
			continue
		}
		if updated, err := sjson.DeleteBytes(body, field); err == nil {
			body = updated
			if !info.ReasoningEffortDropped {
				recordZTAPIReasoningEffortDrop(info, info.ReasoningEffortReceived, "not_in_supported_list")
			}
		}
	}
	return body
}
