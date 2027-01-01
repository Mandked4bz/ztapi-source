package common

import (
	"bytes"
	"encoding/json"
	"strings"

	basecommon "github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/types"
)

func QianxingGeminiRoute(info *RelayInfo) bool {
	if info == nil || info.ChannelMeta == nil || info.ChannelId != types.QianxingGeminiChannel || info.ChannelType != constant.ChannelTypeOpenAI || info.ChannelBaseUrl != types.QianxingGeminiOrigin {
		return false
	}
	s := info.ZTAPIPublicationSnapshot
	if s == nil || s.PriceSourceVersion == 0 || len(s.BillingDimensions) != 4 || len(s.SaleUSD) != 4 || s.TokenPriceRulesJSON != "" {
		return false
	}
	for _, dim := range []string{"input_tokens", "output_tokens", "cache_read", "cache_write"} {
		if state, _ := ztapiFrozenUnitPrice(s, dim, "token"); state != ZTAPIQuoteStateQuoted {
			return false
		}
	}
	return s.Modality == "text" && s.PriceSourceID > 0 && s.QianxingCostSourceID > 0 && s.PriceSourceID != s.QianxingCostSourceID && s.XcloudCostSourceID == 0 && s.SourceModel == info.UpstreamModelName &&
		types.QianxingGeminiBinding(s.SourceModel, s.PublicName, s.AllowedChannelIDs) &&
		types.QianxingGeminiBinding(s.SourceModel, s.PublicName, s.VisionInlineInputChannelIDs)
}

// Compact statement keys are not Chat usage dimensions. Inspect the raw
// tree as the generic counter reader intentionally skips diagnostic objects.
// Explicit numeric zero is the only safe placeholder for cache counters.
func geminiCacheUnproven(raw []byte) bool {
	var root map[string]any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if d.Decode(&root) != nil || root == nil {
		return true
	}
	var visit func(any, int, bool) bool
	visit = func(value any, depth int, cacheTree bool) bool {
		if depth > 64 {
			return true
		}
		switch x := value.(type) {
		case map[string]any:
			for k, v := range x {
				key := strings.ToLower(k)
				switch key {
				case "billing_tokens", "buckets":
					return true
				case "cr", "cc", "cc1h", "cc12h", "img_cr":
					if v != json.Number("0") {
						return true
					}
				}
				cache := cacheTree || strings.Contains(key, "cache") || strings.Contains(key, "ephemeral_") || strings.Contains(key, "ttl_")
				if visit(v, depth+1, cache) {
					return true
				}
			}
		case []any:
			if cacheTree {
				return true
			}
			for _, v := range x {
				if visit(v, depth+1, false) {
					return true
				}
			}
		default:
			return cacheTree && value != json.Number("0")
		}
		return false
	}
	return visit(root, 0, false)
}

// This envelope repeats Chat usage, never a second source of billable units.
// Image tokens are already contained in the prompt total, not additive.
func geminiBillingMatches(raw, billing json.RawMessage, n map[string]int64) bool {
	if basecommon.RejectDuplicateJsonObjectMembers(bytes.NewReader(raw)) != nil {
		return false
	}
	var envelope map[string]json.RawMessage
	if json.Unmarshal(billing, &envelope) != nil || len(envelope) != 1 {
		return false
	}
	var counts map[string]json.RawMessage
	if json.Unmarshal(envelope["gemini_usage_metadata"], &counts) != nil || len(counts) != 6 {
		return false
	}
	text, hasText := n["completion_tokens_details.text_tokens"]
	thinking, hasThinking := n["completion_tokens_details.reasoning_tokens"]
	promptText, present := n["prompt_tokens_details.text_tokens"]
	image := n["prompt_tokens_details.image_tokens"]
	if !present || image < 0 || promptText < 0 || promptText != n["prompt_tokens"]-image {
		return false
	}
	for key, want := range map[string]int64{
		"input_tokens_details.image_tokens": image, "input_tokens_details.text_tokens": promptText,
		"prompt_tokens_details.audio_tokens": 0, "input_tokens_details.audio_tokens": 0,
	} {
		if v, ok := n[key]; ok && v != want {
			return false
		}
	}
	if !hasText || !hasThinking || text != n["completion_tokens"]-thinking {
		return false
	}
	for k, want := range map[string]int64{
		"promptTokenCount": n["prompt_tokens"], "totalTokenCount": n["total_tokens"],
		"candidatesTokenCount": text, "thoughtsTokenCount": thinking,
		"toolUsePromptTokenCount": 0, "cachedContentTokenCount": 0,
	} {
		var actual *int64
		if json.Unmarshal(counts[k], &actual) != nil || actual == nil || *actual != want {
			return false
		}
	}
	return true
}

// Mutate the parsed counter map only. Raw evidence remains untouched.
// Until cache receipts are verified, no positive cache dimension is inferred.
func normalizeGeminiChat(n map[string]int64) bool {
	p, c := n["prompt_tokens"], n["completion_tokens"]
	if p <= 0 || c <= 0 || n["total_tokens"]-c != p {
		return false
	}
	for key, x := range n {
		if x == 0 {
			continue
		}
		switch key {
		case "prompt_tokens", "completion_tokens", "total_tokens", "input_tokens", "output_tokens":
		case "prompt_tokens_details.image_tokens", "input_tokens_details.image_tokens", "prompt_tokens_details.text_tokens", "input_tokens_details.text_tokens":
			if x > p {
				return false
			}
		case "completion_tokens_details.reasoning_tokens", "output_tokens_details.reasoning_tokens", "completion_tokens_details.text_tokens", "output_tokens_details.text_tokens":
			if x > c {
				return false
			}
		default:
			if strings.Contains(key, "cache") || strings.Contains(key, "ephemeral") || strings.HasSuffix(key, "tokens") {
				return false
			}
		}
	}
	if max(n["prompt_tokens_details.text_tokens"], n["input_tokens_details.text_tokens"]) > p-max(n["prompt_tokens_details.image_tokens"], n["input_tokens_details.image_tokens"]) {
		return false
	}
	for key, want := range map[string]int64{"input_tokens": p, "output_tokens": c} {
		if v, ok := n[key]; ok {
			if v != 0 && v != want {
				return false
			}
			n[key] = want
		}
	}
	return true
}
