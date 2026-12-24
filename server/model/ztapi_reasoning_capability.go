package model

import (
	"errors"
	"strings"
)

const ZTAPIReasoningOutputFloor = 1024

var ErrZTAPIReasoningEffortUnsupported = errors.New("ztapi reasoning effort is unsupported for this model")

type ZTAPIReasoningCapability struct {
	SourceModel            string   `json:"source_model"`
	Modality               string   `json:"modality"`
	ReasoningEfforts       []string `json:"reasoning_efforts"`
	EvidenceQuote          string   `json:"evidence_quote"`
	LiveValidationRequired bool     `json:"live_validation_required"`
}

func pendingTextReasoningCapability(sourceModel string) ZTAPIReasoningCapability {
	return ZTAPIReasoningCapability{
		SourceModel:            sourceModel,
		Modality:               ZTAPIModalityText,
		ReasoningEfforts:       []string{},
		EvidenceQuote:          "No exact supported-effort declaration is available; live upstream validation is required.",
		LiveValidationRequired: true,
	}
}

func nonReasoningCapability(sourceModel, modality string) ZTAPIReasoningCapability {
	return ZTAPIReasoningCapability{
		SourceModel:      sourceModel,
		Modality:         modality,
		ReasoningEfforts: []string{},
		EvidenceQuote:    "No reasoning-effort capability is declared for this quotation-backed model.",
	}
}

func sol61DeclaredReasoningCapability() ZTAPIReasoningCapability {
	capability := pendingTextReasoningCapability("gpt-6.1-sol")
	capability.ReasoningEfforts = []string{"high", "low", "max", "medium", "xhigh"}
	capability.EvidenceQuote = "2026-11-04 supplier request req_cc0a838be40082b5 rejected none and declared low, medium, high, xhigh and max. This is a supplier declaration, not a claim that every effort has passed live validation."
	return capability
}

func verifiedSixLevelChatCapability(sourceModel, requestID string) ZTAPIReasoningCapability {
	return ZTAPIReasoningCapability{
		SourceModel:      sourceModel,
		Modality:         ZTAPIModalityText,
		ReasoningEfforts: []string{"high", "low", "medium", "minimal", "none", "xhigh"},
		EvidenceQuote:    "2026-11-05 approved supplier Chat accepted all six listed controls for " + sourceModel + " with complete output and usage. Platform request " + requestID + " rejected max and declared this exact list. Compatibility evidence does not independently establish reasoning-strength semantics.",
	}
}

func luna56DeclaredReasoningCapability() ZTAPIReasoningCapability {
	capability := pendingTextReasoningCapability("gpt-5.6-luna")
	capability.ReasoningEfforts = []string{"high", "low", "max", "medium", "none", "xhigh"}
	capability.EvidenceQuote = "2026-11-05 platform request 01af61fa-401c-4bb3-99ea-3820b15d9dea rejected minimal and declared none, low, medium, high, xhigh and max. This is a supplier declaration, not independent verification of reasoning-strength semantics."
	return capability
}

// Keys are exact source_model values from the quotation-backed catalog. Empty
// effort lists mean the provider contract still needs live validation. Standard
// wire values pass through for compatibility, while local aliases remain closed.
var ztapiReasoningCapabilities = map[string]ZTAPIReasoningCapability{
	"claude-fable-5":                pendingTextReasoningCapability("claude-fable-5"),
	"claude-fable-5-1":              pendingTextReasoningCapability("claude-fable-5-1"),
	"claude-fable-5-2":              pendingTextReasoningCapability("claude-fable-5-2"),
	"claude-haiku-4-5-20251001":     pendingTextReasoningCapability("claude-haiku-4-5-20251001"),
	"claude-haiku-5-5":              pendingTextReasoningCapability("claude-haiku-5-5"),
	"claude-opus-4-6":               pendingTextReasoningCapability("claude-opus-4-6"),
	"claude-opus-4-7":               pendingTextReasoningCapability("claude-opus-4-7"),
	"claude-opus-4-8":               pendingTextReasoningCapability("claude-opus-4-8"),
	"claude-opus-5":                 pendingTextReasoningCapability("claude-opus-5"),
	"claude-opus-5-6":               {SourceModel: "claude-opus-5-6", Modality: ZTAPIModalityText, ReasoningEfforts: []string{"low", "medium", "high", "max", "none", "minimal", "xhigh"}, EvidenceQuote: "S-77.2 native Messages accepted four adaptive efforts and disabled. minimal and xhigh map to low and max."},
	"claude-sonnet-5-6":             {SourceModel: "claude-sonnet-5-6", Modality: ZTAPIModalityText, ReasoningEfforts: []string{"low", "medium", "high", "max", "none", "minimal", "xhigh"}, EvidenceQuote: "S-77.2 native Messages accepted four adaptive efforts and disabled. minimal and xhigh map to low and max."},
	"claude-opus-5-5":               pendingTextReasoningCapability("claude-opus-5-5"),
	"claude-sonnet-4-6":             pendingTextReasoningCapability("claude-sonnet-4-6"),
	"claude-sonnet-5":               pendingTextReasoningCapability("claude-sonnet-5"),
	"claude-sonnet-5-5":             pendingTextReasoningCapability("claude-sonnet-5-5"),
	"deepseek-v4-flash":             pendingTextReasoningCapability("deepseek-v4-flash"),
	"deepseek-v4-pro":               pendingTextReasoningCapability("deepseek-v4-pro"),
	"deepseek-v4.1-flash":           pendingTextReasoningCapability("deepseek-v4.1-flash"),
	"gemini-3-flash-preview":        pendingTextReasoningCapability("gemini-3-flash-preview"),
	"gemini-3.1-flash-lite-preview": pendingTextReasoningCapability("gemini-3.1-flash-lite-preview"),
	"gemini-3.1-pro-preview":        pendingTextReasoningCapability("gemini-3.1-pro-preview"),
	"gemini-3.5-flash":              pendingTextReasoningCapability("gemini-3.5-flash"),
	"glm-4.7":                       pendingTextReasoningCapability("glm-4.7"),
	"glm-5":                         verifiedSixLevelChatCapability("glm-5", "2f4fd60f-8d23-4332-9108-86f259d2713b"),
	"glm-5.1":                       verifiedSixLevelChatCapability("glm-5.1", "8b57b3b2-0820-4f91-88ad-f728b04e6677"),
	"glm-5.2":                       pendingTextReasoningCapability("glm-5.2"),
	"glm-5.3":                       pendingTextReasoningCapability("glm-5.3"),
	"glm-5.3-flash":                 pendingTextReasoningCapability("glm-5.3-flash"),
	"gpt-4.1":                       nonReasoningCapability("gpt-4.1", ZTAPIModalityText),
	"gpt-4.1-mini":                  nonReasoningCapability("gpt-4.1-mini", ZTAPIModalityText),
	"gpt-4.1-nano":                  nonReasoningCapability("gpt-4.1-nano", ZTAPIModalityText),
	"gpt-4o-mini":                   nonReasoningCapability("gpt-4o-mini", ZTAPIModalityText),
	"gpt-5-mini":                    pendingTextReasoningCapability("gpt-5-mini"),
	"gpt-5-nano":                    pendingTextReasoningCapability("gpt-5-nano"),
	"gpt-5.4":                       pendingTextReasoningCapability("gpt-5.4"),
	"gpt-5.4-mini":                  pendingTextReasoningCapability("gpt-5.4-mini"),
	"gpt-5.4-nano":                  pendingTextReasoningCapability("gpt-5.4-nano"),
	"gpt-5.4-pro":                   pendingTextReasoningCapability("gpt-5.4-pro"),
	"gpt-5.5":                       pendingTextReasoningCapability("gpt-5.5"),
	"gpt-5.6-luna":                  luna56DeclaredReasoningCapability(),
	"gpt-5.6-sol": {
		SourceModel:            "gpt-5.6-sol",
		Modality:               ZTAPIModalityText,
		ReasoningEfforts:       []string{"high", "low", "max", "medium", "none", "xhigh"},
		EvidenceQuote:          "Owner-approved contract: none, low, medium, high, xhigh, and max; ultra is a local alias that maps to max.",
		LiveValidationRequired: true,
	},
	"gpt-5.6-terra":            pendingTextReasoningCapability("gpt-5.6-terra"),
	"gpt-6-astra":              pendingTextReasoningCapability("gpt-6-astra"),
	"gpt-6-luna":               pendingTextReasoningCapability("gpt-6-luna"),
	"gpt-6-sol":                pendingTextReasoningCapability("gpt-6-sol"),
	"gpt-6.1-sol":              sol61DeclaredReasoningCapability(),
	"gpt-6.1-terra":            pendingTextReasoningCapability("gpt-6.1-terra"),
	"gpt-6.2-astra":            pendingTextReasoningCapability("gpt-6.2-astra"),
	"gpt-6.3-astra":            pendingTextReasoningCapability("gpt-6.3-astra"),
	"gpt-6.2-sol":              pendingTextReasoningCapability("gpt-6.2-sol"),
	"kimi-k2.5":                verifiedSixLevelChatCapability("kimi-k2.5", "47f15d4f-7f55-468a-a483-3ccc1808785e"),
	"kimi-k2.6":                verifiedSixLevelChatCapability("kimi-k2.6", "cdfd16aa-ee44-41bc-b939-d4a7f8ce6990"),
	"kimi-k2.7-code":           verifiedSixLevelChatCapability("kimi-k2.7-code", "5378f1c2-d2b1-4d56-ad5b-919ddf9d33a4"),
	"kimi-k3":                  pendingTextReasoningCapability("kimi-k3"),
	"kimi-k3.1-pro":            pendingTextReasoningCapability("kimi-k3.1-pro"),
	"kimi-k3.1-pro-highspeed":  pendingTextReasoningCapability("kimi-k3.1-pro-highspeed"),
	"qwen3.5-flash":            pendingTextReasoningCapability("qwen3.5-flash"),
	"qwen3.7-max":              pendingTextReasoningCapability("qwen3.7-max"),
	"qwen3.7-plus":             pendingTextReasoningCapability("qwen3.7-plus"),
	"qwen3.8-max":              pendingTextReasoningCapability("qwen3.8-max"),
	"text-embedding-ada-002":   nonReasoningCapability("text-embedding-ada-002", ZTAPIModalityEmbedding),
	"text-embedding-3-small":   nonReasoningCapability("text-embedding-3-small", ZTAPIModalityEmbedding),
	"gpt-image-2":              nonReasoningCapability("gpt-image-2", ZTAPIModalityImage),
	"gemini-2.5-flash-image":   nonReasoningCapability("gemini-2.5-flash-image", ZTAPIModalityImage),
	"doubao-seedance-2.0":      nonReasoningCapability("doubao-seedance-2.0", ZTAPIModalityVideo),
	"doubao-seedance-2-5":      nonReasoningCapability("doubao-seedance-2-5", ZTAPIModalityVideo),
	"doubao-seedance-2-0-fast": nonReasoningCapability("doubao-seedance-2-0-fast", ZTAPIModalityVideo),
	"doubao-seedance-2-0-mini": nonReasoningCapability("doubao-seedance-2-0-mini", ZTAPIModalityVideo),
}

func ZTAPIReasoningCapabilityFor(sourceModel string) (ZTAPIReasoningCapability, bool) {
	capability, ok := ztapiReasoningCapabilities[strings.TrimSpace(sourceModel)]
	if !ok {
		return ZTAPIReasoningCapability{}, false
	}
	capability.ReasoningEfforts = append([]string(nil), capability.ReasoningEfforts...)
	return capability, true
}

func NormalizeZTAPIReasoningEffort(sourceModel, requested string) (string, error) {
	normalized, _ := NormalizeZTAPIReasoningEffortWithReason(sourceModel, requested)
	return normalized, nil
}

func IsZTAPIReasoningEffortDropReason(reason string) bool {
	switch reason {
	case "unknown_model", "not_in_supported_list", "non_reasoning_model", "unrecognized_value":
		return true
	}
	return false
}

// Unsupported hints are optional, not grounds to reject the entire request.
// The reason is bounded vocabulary; never put arbitrary client text in logs.
func NormalizeZTAPIReasoningEffortWithReason(sourceModel, requested string) (string, string) {
	requested = strings.ToLower(strings.TrimSpace(requested))
	if requested == "" {
		return "", ""
	}
	capability, ok := ZTAPIReasoningCapabilityFor(sourceModel)
	if !ok {
		return "", "unknown_model"
	}
	if len(capability.ReasoningEfforts) == 0 && !capability.LiveValidationRequired {
		return "", "non_reasoning_model"
	}
	switch requested {
	case "none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra":
	default:
		return "", "unrecognized_value"
	}
	if requested == "ultra" {
		requested = "max"
		for _, supported := range capability.ReasoningEfforts {
			if requested == supported {
				return requested, ""
			}
		}
		return "", "not_in_supported_list"
	}
	if len(capability.ReasoningEfforts) == 0 && capability.LiveValidationRequired {
		switch requested {
		case "none", "minimal", "low", "medium", "high", "xhigh", "max":
			return requested, ""
		default:
			return "", "unrecognized_value"
		}
	}
	for _, supported := range capability.ReasoningEfforts {
		if requested == supported {
			return requested, ""
		}
	}
	return "", "not_in_supported_list"
}
