package helper

import (
	"strings"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/setting/reasoning"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// NormalizeClaudeAdaptiveThinking runs on the converted request, never on the
// customer's original wire. Return false for the legacy fixed-budget models.
func NormalizeClaudeAdaptiveThinking(req *dto.ClaudeRequest, chat *dto.GeneralOpenAIRequest, thinkingAdapter bool) (bool, error) {
	base, suffix, _ := reasoning.TrimEffortSuffix(req.Model)
	if strings.HasSuffix(base, "-none") {
		base, suffix = strings.TrimSuffix(base, "-none"), "none"
	}
	if strings.HasSuffix(base, "-thinking") {
		if !thinkingAdapter {
			return false, nil
		}
		base, suffix = strings.TrimSuffix(base, "-thinking"), "high"
	}
	if !ztapiClaudeRejectsCustomSampling(base) {
		return false, nil
	}
	req.Model = base
	req.Temperature, req.TopP, req.TopK = nil, nil, nil
	effort := strings.ToLower(strings.TrimSpace(req.GetEfforts()))
	var budget int
	if req.Thinking != nil {
		budget = req.Thinking.GetBudgetTokens()
		switch req.Thinking.Type {
		case "disabled", "none":
			effort = "none"
		case "enabled", "adaptive":
			if effort == "" && budget == 0 {
				effort = "high"
			}
		}
	}
	if chat != nil {
		if hint := strings.ToLower(strings.TrimSpace(chat.ReasoningEffort)); hint != "" {
			effort = hint
		} else if hint := gjson.GetBytes(chat.Reasoning, "effort").String(); hint != "" {
			effort = strings.ToLower(strings.TrimSpace(hint))
		} else if n := gjson.GetBytes(chat.Reasoning, "max_tokens").Int(); n > 0 {
			budget = int(n)
		} else if gjson.GetBytes(chat.Reasoning, "enabled").Type == gjson.False || gjson.ParseBytes(chat.EnableThinking).Type == gjson.False {
			effort = "none"
		}
	}
	if suffix != "" {
		effort = suffix
	}
	if effort == "" && budget > 0 {
		switch {
		case budget <= 1280:
			effort = "low"
		case budget <= 2048:
			effort = "medium"
		case budget <= 4096:
			effort = "high"
		default:
			effort = "max"
		}
	}
	switch effort {
	case "minimal":
		effort = "low"
	case "xhigh":
		effort = "max"
	case "none":
		req.Thinking = &dto.Thinking{Type: "disabled"}
		if len(req.OutputConfig) > 0 {
			updated, err := sjson.DeleteBytes(req.OutputConfig, "effort")
			if err != nil {
				return true, err
			}
			req.OutputConfig = updated
			if len(gjson.ParseBytes(updated).Map()) == 0 {
				req.OutputConfig = nil
			}
		}
		return true, nil
	case "low", "medium", "high", "max":
	default:
		return true, nil
	}
	req.Thinking = &dto.Thinking{Type: "adaptive", Display: "summarized"}
	updated, err := sjson.SetBytes(req.OutputConfig, "effort", effort)
	if err == nil {
		req.OutputConfig = updated
	}
	return true, err
}
