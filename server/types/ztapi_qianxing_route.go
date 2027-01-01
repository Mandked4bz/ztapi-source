package types

import "strings"

const ZTAPIQianxingCostPolicy20261215 = "qianxing_cost_20261215"

// IsZTAPIQianxingCodexModel identifies the frozen physical model allowlist.
func IsZTAPIQianxingCodexModel(model string) bool {
	switch model {
	case "gpt-5.6-sol", "gpt-5.6-terra", "gpt-6-astra", "gpt-6-sol",
		"gpt-6.1-sol", "gpt-6.2-astra", "gpt-6.2-sol", "gpt-6.3-astra":
		return true
	default:
		return false
	}
}

func IsZTAPIQianxingClaudeModel(model string) bool {
	switch model {
	case "claude-opus-5-6", "claude-sonnet-5-6", "claude-opus-5-5", "claude-opus-5", "claude-opus-4-8", "claude-opus-4-7",
		"claude-opus-4-6", "claude-sonnet-4-6", "claude-fable-5", "claude-fable-5-1":
		return true
	default:
		return false
	}
}

func ZTAPIQianxingPublicName(source string) string {
	if !IsQianxingGemini(source) && !IsZTAPIQianxingCodexModel(source) && !IsZTAPIQianxingClaudeModel(source) {
		return ""
	}
	switch source {
	case "claude-opus-4-6", "claude-opus-4-7", "claude-opus-4-8",
		"claude-opus-5-5", "claude-sonnet-4-6", "claude-opus-5-6", "claude-sonnet-5-6":
		i := strings.LastIndexByte(source, '-')
		return "zt-" + source[:i] + "." + source[i+1:]
	default:
		return "zt-" + source
	}
}

// These two SKUs have a distinct launch proof and only one authorized channel.
func IsZTAPIQianxingClaude56(source string) bool {
	return source == "claude-opus-5-6" || source == "claude-sonnet-5-6"
}
