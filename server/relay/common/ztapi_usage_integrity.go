package common

import (
	"bytes"
	"encoding/json"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"

	basecommon "github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

const usageIntegrityReasonsKey = "ztapi_usage_integrity_reasons"
const usageIntegrityCompleteKey = "ztapi_usage_integrity_complete"

func RecordZTAPIUsageIntegrityFailure(c *gin.Context, info *RelayInfo, reason string) {
	if len(types.SanitizeZTAPIUsageIntegrityReasons([]string{reason})) == 0 {
		return
	}
	evidence := ensureZTAPIMetering(info)
	if evidence == nil {
		return
	}
	evidence.UsageIntegrityReasons = types.SanitizeZTAPIUsageIntegrityReasons(append(evidence.UsageIntegrityReasons, reason))
	if c != nil {
		previous, _ := c.Get(usageIntegrityReasonsKey)
		reasons, _ := previous.([]string)
		c.Set(usageIntegrityReasonsKey, types.SanitizeZTAPIUsageIntegrityReasons(append(reasons, reason)))
	}
}

// ObserveZTAPIOpenAIUsage validates raw presence before dto.Usage erases absent
// versus explicit zero fields. Call only for managed Chat/Responses upstreams,
// never for native Anthropic. Invalid observations are request-sticky.
func ObserveZTAPIOpenAIUsage(c *gin.Context, info *RelayInfo, raw []byte) *dto.Usage {
	return observeZTAPIOpenAIUsage(c, info, raw, nil)
}

func ztapiUnknownUsageCounter(name string) bool {
	key := strings.ToLower(name)
	return strings.HasSuffix(key, "_tokens") || strings.HasSuffix(key, "_quota") ||
		strings.Contains(key, "multiplier") || strings.HasSuffix(key, "_ratio") ||
		strings.HasSuffix(key, "_price") || strings.HasSuffix(key, "_charge")
}

func ztapiZeroDiagnosticCounter(raw json.RawMessage) bool {
	return strings.TrimSpace(string(raw)) == "0"
}

// Attribution may repeat covered token counters. It never establishes a
// chargeable quantity, and unrecognized billing counters cannot hide inside it.
func ztapiUsageAttributionReason(raw json.RawMessage) string {
	if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		return ""
	}
	var object map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&object) != nil || object == nil {
		return "usage_invalid_type"
	}
	var visit func(any, int) string
	visit = func(value any, depth int) string {
		if depth > 64 {
			return "usage_invalid_type"
		}
		switch value := value.(type) {
		case map[string]any:
			for key, child := range value {
				key = strings.ToLower(key)
				counter, numeric := child.(json.Number)
				switch key {
				case "input_tokens", "output_tokens", "prompt_tokens", "completion_tokens", "total_tokens", "cached_tokens", "reasoning_tokens":
					n, err := counter.Int64()
					if !numeric || err != nil || n < 0 {
						return "usage_invalid_quantity"
					}
				default:
					if strings.Contains(key, "cache") || strings.Contains(key, "ttl_") || strings.Contains(key, "ephemeral_") {
						if !numeric || counter != "0" {
							return "usage_unsupported_cache_field"
						}
					} else if ztapiUnknownUsageCounter(key) && (!numeric || counter != "0") {
						return "usage_incomplete"
					}
				}
				if reason := visit(child, depth+1); reason != "" {
					return reason
				}
			}
		case []any:
			for _, item := range value {
				if reason := visit(item, depth+1); reason != "" {
					return reason
				}
			}
		}
		return ""
	}
	return visit(object, 0)
}

// Verified GPT Responses and Qianxing Codex Chat receipts can include two
// redundant zero counters. Nonzero writes need a separate, verified pricing interpretation.
func ztapiVerifiedZeroCacheWriteDetails(info *RelayInfo, prefix string, fields map[string]json.RawMessage, raw json.RawMessage) bool {
	format := info.GetFinalRequestRelayFormat()
	verifiedResponses := format == types.RelayFormatOpenAIResponses && prefix == "input_tokens_details." && ztapiVerifiedGPTReceiptRoute(info)
	verifiedQianxingCodexChat := format == types.RelayFormatOpenAI &&
		(prefix == "prompt_tokens_details." || prefix == "input_tokens_details.") && ztapiQianxingCodexReceiptRoute(info)
	if (!verifiedResponses && !verifiedQianxingCodexChat) || strings.TrimSpace(string(fields["cache_write_tokens"])) != "0" {
		return false
	}
	var details map[string]json.RawMessage
	return basecommon.Unmarshal(raw, &details) == nil && len(details) == 2 &&
		strings.TrimSpace(string(details["ttl_30m_tokens"])) == "0" &&
		strings.TrimSpace(string(details["ttl_12h_tokens"])) == "0"
}

func ztapiVerifiedGPTReceiptRoute(info *RelayInfo) bool {
	snapshot := info.ZTAPIPublicationSnapshot
	if snapshot == nil || info.ChannelMeta == nil || !strings.HasPrefix(snapshot.SourceModel, "gpt-") ||
		snapshot.PublicName != "zt-"+snapshot.SourceModel {
		return false
	}
	baseURL := strings.TrimRight(info.ChannelBaseUrl, "/")
	return (info.ChannelId == 2 && baseURL == "https://ai.yunxinapi.com/hub" && info.UpstreamModelName == snapshot.SourceModel+"-hc") ||
		((info.ChannelId == 6 || info.ChannelId == 7 || info.ChannelId == 8) && baseURL == "https://www.xcloudtoken.com" && info.UpstreamModelName == snapshot.SourceModel) ||
		ztapiQianxingCodexReceiptRoute(info)
}

func ztapiQianxingCodexReceiptRoute(info *RelayInfo) bool {
	if info == nil || info.ChannelMeta == nil || info.ChannelType != constant.ChannelTypeOpenAI || info.ChannelId <= 0 {
		return false
	}
	snapshot := info.ZTAPIPublicationSnapshot
	if snapshot == nil || snapshot.Modality != "text" || snapshot.PriceSourceID <= 0 ||
		snapshot.QianxingCostSourceID <= 0 || snapshot.QianxingCostSourceID == snapshot.PriceSourceID ||
		!types.IsZTAPIQianxingCodexModel(snapshot.SourceModel) ||
		snapshot.PublicName != "zt-"+snapshot.SourceModel || info.UpstreamModelName != snapshot.SourceModel ||
		len(snapshot.AllowedChannelIDs) != 1 || snapshot.AllowedChannelIDs[0] != info.ChannelId {
		return false
	}
	baseURL := strings.TrimRight(info.ChannelBaseUrl, "/")
	return baseURL == "https://fast.qianxing.pro"
}

func ztapiQianxingClaudeChatReceiptRoute(info *RelayInfo) bool {
	if info == nil || info.ChannelMeta == nil || info.ChannelId != 14 ||
		info.ChannelType != constant.ChannelTypeOpenAI ||
		info.UpstreamRequestPath != "/v1/chat/completions" ||
		strings.TrimRight(info.ChannelBaseUrl, "/") != "https://fast.qianxing.pro" {
		return false
	}
	s := info.ZTAPIPublicationSnapshot
	return s != nil && s.Modality == "text" && types.IsZTAPIQianxingClaudeModel(s.SourceModel) &&
		s.PublicName == types.ZTAPIQianxingPublicName(s.SourceModel) && info.UpstreamModelName == s.SourceModel &&
		s.PriceSourceID > 0 && s.QianxingCostSourceID > 0 && s.QianxingCostSourceID != s.PriceSourceID &&
		slices.Equal(s.AllowedChannelIDs, []int{info.ChannelId})
}

func ztapiIsCacheWriteCounter(name string) bool {
	switch strings.ToLower(name) {
	case "cache_write_tokens", "cached_creation_tokens", "cache_creation_tokens", "cache_creation_input_tokens",
		"claude_cache_creation_5_m_tokens", "claude_cache_creation_1_h_tokens", "ephemeral_5m_input_tokens",
		"ephemeral_1h_input_tokens", "cache_write_5m_tokens", "cache_write_1h_tokens":
		return true
	default:
		return false
	}
}

func ztapiXcloudDeepSeekV41FlashResponsesReceipt(info *RelayInfo) bool {
	snapshot := info.ZTAPIPublicationSnapshot
	return snapshot != nil && info.ChannelMeta != nil && info.ChannelId == 8 &&
		slices.Contains(snapshot.AllowedChannelIDs, 8) && snapshot.Modality == "text" &&
		snapshot.PublicName == "zt-deepseek-v4.1-flash" && snapshot.SourceModel == "deepseek-v4.1-flash" &&
		info.UpstreamModelName == snapshot.SourceModel &&
		strings.TrimRight(info.ChannelBaseUrl, "/") == "https://www.xcloudtoken.com" &&
		info.GetFinalRequestRelayFormat() == types.RelayFormatOpenAIResponses
}

func ztapiXcloudDeepSeekServerToolReason(raw json.RawMessage) string {
	var fields map[string]json.RawMessage
	if basecommon.Unmarshal(raw, &fields) != nil || len(fields) != 2 {
		return "usage_invalid_type"
	}
	for _, key := range [...]string{"tool_fetch", "tool_search"} {
		raw, ok := fields[key]
		if !ok {
			return "usage_unsupported_server_tool_charge"
		}
		n, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
		if err != nil || n < 0 {
			return "usage_invalid_quantity"
		}
		if n != 0 {
			return "usage_unsupported_server_tool_charge"
		}
	}
	return ""
}

func ztapiTrustedInputDetailsRoute(info *RelayInfo, embeddedClaude bool) bool {
	snapshot := info.ZTAPIPublicationSnapshot
	if snapshot == nil || info.ChannelMeta == nil || snapshot.Modality != "text" ||
		!slices.Contains(snapshot.AllowedChannelIDs, info.ChannelId) {
		return false
	}
	format := info.GetFinalRequestRelayFormat()
	if format != types.RelayFormatOpenAI && format != types.RelayFormatOpenAIResponses {
		return false
	}
	if embeddedClaude {
		// The embedded receipt recognizer has already pinned the supplier host/channel.
		return strings.HasPrefix(snapshot.PublicName, "zt-claude-") && snapshot.SourceModel == info.UpstreamModelName
	}
	declared := slices.Contains(snapshot.VisionInlineInputChannelIDs, info.ChannelId)
	if strings.HasPrefix(snapshot.SourceModel, "gpt-") {
		return (format == types.RelayFormatOpenAIResponses || declared) && ztapiVerifiedGPTReceiptRoute(info)
	}
	// Other Vision families are authorized by the exact runtime publication
	// and its selected route, not by heuristics over a public model name.
	return declared && info.UpstreamModelName != ""
}

func ztapiHasCaseVariantUsageAlias(name string) bool {
	for _, canonical := range [...]string{
		"prompt_tokens_details", "input_tokens_details", "completion_tokens_details", "output_tokens_details",
		"image_tokens", "audio_tokens", "text_tokens", "cached_tokens", "cached_creation_tokens",
		"prompt_cache_hit_tokens", "prompt_cache_miss_tokens", "prompt_tokens", "input_tokens", "completion_tokens", "output_tokens", "total_tokens",
		"billing_usage", "usage_semantic",
	} {
		if canonical != name && strings.EqualFold(canonical, name) {
			return true
		}
	}
	return false
}

// normalizeZTAPIEmbeddedClaudeBillingUsage validates the supplier receipt
// before converting native exclusive input to inclusive input.
func normalizeZTAPIEmbeddedClaudeBillingUsage(info *RelayInfo, usageRaw json.RawMessage) (json.RawMessage, bool, string) {
	if info == nil || info.ChannelMeta == nil {
		return usageRaw, false, ""
	}
	channel := info.ChannelMeta
	qianxingChat := ztapiQianxingClaudeChatReceiptRoute(info)
	if !qianxingChat && ((channel.ChannelId != 4 && channel.ChannelId != 5 && channel.ChannelId != 6) ||
		strings.TrimRight(channel.ChannelBaseUrl, "/") != "https://www.xcloudtoken.com" ||
		!strings.HasPrefix(channel.UpstreamModelName, "claude-")) {
		return usageRaw, false, ""
	}
	var values map[string]json.RawMessage
	if basecommon.Unmarshal(usageRaw, &values) != nil {
		return usageRaw, false, ""
	}
	if _, exists := values["billing_usage"]; !exists {
		return usageRaw, false, ""
	}
	var billing map[string]json.RawMessage
	if basecommon.Unmarshal(values["billing_usage"], &billing) != nil || billing == nil {
		return usageRaw, true, "usage_invalid_type"
	}
	for name := range billing {
		if name != "source" && name != "semantic" && name != "claude_usage" {
			return usageRaw, true, "usage_incomplete"
		}
	}
	var semantic string
	if basecommon.Unmarshal(billing["semantic"], &semantic) != nil || semantic != "anthropic" {
		return usageRaw, true, "usage_semantic_conflict"
	}
	var source string
	if basecommon.Unmarshal(billing["source"], &source) != nil || source != "claude_messages" {
		return usageRaw, true, "usage_semantic_conflict"
	}
	var claude map[string]json.RawMessage
	if basecommon.Unmarshal(billing["claude_usage"], &claude) != nil {
		return usageRaw, true, "usage_invalid_type"
	}
	for name := range claude {
		switch name {
		case "input_tokens", "output_tokens", "cache_read_input_tokens", "cache_creation_input_tokens", "cache_creation", "claude_cache_creation_5_m_tokens", "claude_cache_creation_1_h_tokens":
		case "output_tokens_details":
			if !qianxingChat {
				return usageRaw, true, "usage_incomplete"
			}
		default:
			return usageRaw, true, "usage_incomplete"
		}
	}
	readInt := func(fields map[string]json.RawMessage, name string) (int64, bool) {
		var value int64
		if len(fields[name]) == 0 || bytes.Equal(bytes.TrimSpace(fields[name]), []byte("null")) {
			return 0, false
		}
		if basecommon.Unmarshal(fields[name], &value) != nil || value < 0 || value > math.MaxInt64/8 || value > int64(math.MaxInt) {
			return 0, false
		}
		return value, len(fields[name]) > 0
	}
	input, inputOK := readInt(claude, "input_tokens")
	output, outputOK := readInt(claude, "output_tokens")
	cacheRead, cacheReadOK := readInt(claude, "cache_read_input_tokens")
	cacheWrite, cacheWriteOK := readInt(claude, "cache_creation_input_tokens")
	if !inputOK || !outputOK || !cacheReadOK || !cacheWriteOK {
		return usageRaw, true, "usage_incomplete"
	}
	var thinking, reasoning int64
	var hasReasoning bool
	if raw, present := claude["output_tokens_details"]; present {
		var details map[string]json.RawMessage
		if basecommon.Unmarshal(raw, &details) != nil || details == nil {
			return usageRaw, true, "usage_invalid_type"
		}
		for name := range details {
			if name != "thinking_tokens" {
				return usageRaw, true, "usage_incomplete"
			}
			value, valid := readInt(details, name)
			if !valid || value > output {
				return usageRaw, true, "usage_invalid_quantity"
			}
			thinking = value
		}
	}
	cacheCreation := map[string]int64{}
	if raw, ok := claude["cache_creation"]; ok {
		var split map[string]json.RawMessage
		if basecommon.Unmarshal(raw, &split) != nil || split == nil {
			return usageRaw, true, "usage_invalid_type"
		}
		for name := range split {
			if name != "ephemeral_5m_input_tokens" && name != "ephemeral_1h_input_tokens" {
				return usageRaw, true, "usage_incomplete"
			}
			value, valid := readInt(split, name)
			if !valid {
				return usageRaw, true, "usage_invalid_quantity"
			}
			cacheCreation[name] = value
		}
	}
	for alias, dimension := range map[string]string{
		"claude_cache_creation_5_m_tokens": "ephemeral_5m_input_tokens",
		"claude_cache_creation_1_h_tokens": "ephemeral_1h_input_tokens",
	} {
		if _, exists := claude[alias]; !exists {
			continue
		}
		value, valid := readInt(claude, alias)
		if !valid {
			return usageRaw, true, "usage_invalid_quantity"
		}
		if existing, exists := cacheCreation[dimension]; exists && existing != value {
			return usageRaw, true, "usage_alias_conflict"
		}
		cacheCreation[dimension] = value
	}
	if input > math.MaxInt64/8-cacheRead-cacheWrite || input+cacheRead+cacheWrite > int64(math.MaxInt)-output {
		return usageRaw, true, "usage_invalid_quantity"
	}
	totalInput := input + cacheRead + cacheWrite
	trustedInputDetails := ztapiTrustedInputDetailsRoute(info, true)
	inputDetails := make(map[string]int64)
	var topInput int64
	hasTopInput := false
	zeroOutputAlias := false
	verifiedZeroAlias := qianxingChat || map[string]bool{
		"claude-fable-5": true, "claude-fable-5-1": true, "claude-fable-5-2": true,
		"claude-haiku-4-5-20251001": true, "claude-haiku-5-5": true,
		"claude-opus-4-6": true, "claude-opus-4-7": true, "claude-opus-4-8": true, "claude-opus-5-5": true, "claude-opus-5-6": true, "claude-sonnet-5-6": true,
		"claude-sonnet-4-6": true, "claude-sonnet-5": true, "claude-sonnet-5-5": true,
	}[channel.UpstreamModelName]
	checkTier := func(name string, value int64) bool {
		if old, exists := cacheCreation[name]; exists && old != value {
			return false
		}
		cacheCreation[name] = value
		return true
	}
	var checkFields func(map[string]json.RawMessage, string) string
	checkFields = func(fields map[string]json.RawMessage, prefix string) string {
		for name, raw := range fields {
			path := prefix + name
			switch path {
			case "billing_usage":
				continue
			case "usage_semantic":
				var value string
				if basecommon.Unmarshal(raw, &value) != nil || value != "openai" {
					return "usage_semantic_conflict"
				}
				continue
			case "usage_source":
				var value string
				if basecommon.Unmarshal(raw, &value) != nil || len(value) > 64 {
					return "usage_invalid_type"
				}
				continue
			case "prompt_tokens_details", "input_tokens_details", "completion_tokens_details", "output_tokens_details", "cache_creation", "prompt_tokens_details.cache_creation", "input_tokens_details.cache_creation":
				if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) && strings.HasSuffix(path, "_tokens_details") {
					continue
				}
				var nested map[string]json.RawMessage
				if basecommon.Unmarshal(raw, &nested) != nil || nested == nil {
					return "usage_invalid_type"
				}
				if reason := checkFields(nested, path+"."); reason != "" {
					return reason
				}
				continue
			}
			var expected int64
			switch path {
			case "input_tokens", "prompt_tokens":
				value, valid := readInt(fields, name)
				if !valid {
					return "usage_invalid_quantity"
				}
				if (value != input && value != totalInput) || (hasTopInput && topInput != value) {
					return "usage_alias_conflict"
				}
				topInput, hasTopInput = value, true
				continue
			case "output_tokens":
				value, valid := readInt(fields, name)
				if !valid {
					return "usage_invalid_quantity"
				}
				if value == 0 && output > 0 {
					if !verifiedZeroAlias {
						return "usage_alias_conflict"
					}
					completion, complete := readInt(values, "completion_tokens")
					if !complete || completion != output {
						return "usage_alias_conflict"
					}
					zeroOutputAlias = true
					continue
				}
				expected = output
			case "completion_tokens":
				expected = output
			case "total_tokens":
				// Check after all input aliases, regardless of map iteration order.
				continue
			case "cached_tokens", "prompt_cache_hit_tokens", "prompt_tokens_details.cached_tokens", "input_tokens_details.cached_tokens":
				expected = cacheRead
			case "cached_creation_tokens", "prompt_tokens_details.cached_creation_tokens", "input_tokens_details.cached_creation_tokens", "prompt_tokens_details.cache_write_tokens", "input_tokens_details.cache_write_tokens", "prompt_tokens_details.cache_creation_input_tokens", "input_tokens_details.cache_creation_input_tokens":
				expected = cacheWrite
			case "prompt_tokens_details.text_tokens", "prompt_tokens_details.image_tokens", "input_tokens_details.text_tokens", "input_tokens_details.image_tokens":
				value, valid := readInt(fields, name)
				if !valid {
					return "usage_invalid_quantity"
				}
				if old, present := inputDetails[name]; (!trustedInputDetails && value != 0) || (present && old != value) {
					return "usage_alias_conflict"
				}
				inputDetails[name] = value
				continue
			case "completion_tokens_details.reasoning_tokens", "output_tokens_details.reasoning_tokens":
				if !qianxingChat {
					expected = 0
					break
				}
				value, valid := readInt(fields, name)
				if !valid || value > output {
					return "usage_invalid_quantity"
				}
				if (hasReasoning && reasoning != value) || (thinking > 0 && thinking != value) {
					return "usage_alias_conflict"
				}
				reasoning, hasReasoning = value, true
				continue
			case "prompt_tokens_details.audio_tokens", "input_tokens_details.audio_tokens", "completion_tokens_details.text_tokens", "completion_tokens_details.audio_tokens", "completion_tokens_details.image_tokens", "output_tokens_details.text_tokens", "output_tokens_details.audio_tokens", "output_tokens_details.image_tokens":
				expected = 0
			case "claude_cache_creation_5_m_tokens", "cache_write_5m_tokens", "cache_creation.ephemeral_5m_input_tokens", "prompt_tokens_details.cache_creation.ephemeral_5m_input_tokens", "input_tokens_details.cache_creation.ephemeral_5m_input_tokens":
				value, valid := readInt(fields, name)
				if !valid {
					return "usage_invalid_quantity"
				}
				if !checkTier("ephemeral_5m_input_tokens", value) {
					return "usage_alias_conflict"
				}
				continue
			case "claude_cache_creation_1_h_tokens", "cache_write_1h_tokens", "cache_creation.ephemeral_1h_input_tokens", "prompt_tokens_details.cache_creation.ephemeral_1h_input_tokens", "input_tokens_details.cache_creation.ephemeral_1h_input_tokens":
				value, valid := readInt(fields, name)
				if !valid {
					return "usage_invalid_quantity"
				}
				if !checkTier("ephemeral_1h_input_tokens", value) {
					return "usage_alias_conflict"
				}
				continue
			default:
				return "usage_incomplete"
			}
			value, valid := readInt(fields, name)
			if !valid {
				return "usage_invalid_quantity"
			}
			if value != expected {
				return "usage_alias_conflict"
			}
		}
		return ""
	}
	if reason := checkFields(values, ""); reason != "" {
		return usageRaw, true, reason
	}
	if (zeroOutputAlias || inputDetails["image_tokens"] > 0) && (!hasTopInput || len(values["total_tokens"]) == 0) {
		return usageRaw, true, "usage_incomplete"
	}
	if _, exists := values["total_tokens"]; exists {
		total, valid := readInt(values, "total_tokens")
		if !valid {
			return usageRaw, true, "usage_invalid_quantity"
		}
		if (hasTopInput && total != topInput+output) || (!hasTopInput && total != input+output && total != totalInput+output) {
			return usageRaw, true, "usage_total_mismatch"
		}
	}
	if cacheCreation["ephemeral_5m_input_tokens"]+cacheCreation["ephemeral_1h_input_tokens"] > cacheWrite {
		return usageRaw, true, "usage_alias_conflict"
	}
	canonical := map[string]any{
		"input_tokens":  totalInput,
		"output_tokens": output,
		"total_tokens":  totalInput + output,
	}
	if qianxingChat && (hasReasoning || thinking > 0) {
		if !hasReasoning {
			reasoning = thinking
		}
		canonical["completion_tokens_details"] = map[string]int64{"reasoning_tokens": reasoning}
	}
	if cacheRead > 0 {
		inputDetails["cached_tokens"] = cacheRead
	}
	if cacheWrite > 0 {
		inputDetails["cache_write_tokens"] = cacheWrite
	}
	if len(inputDetails) > 0 {
		canonical["prompt_tokens_details"] = inputDetails
		canonical["input_tokens_details"] = inputDetails
	}
	if len(cacheCreation) > 0 && (cacheCreation["ephemeral_5m_input_tokens"] > 0 || cacheCreation["ephemeral_1h_input_tokens"] > 0) {
		canonical["cache_creation"] = cacheCreation
	}
	encoded, err := basecommon.Marshal(canonical)
	if err != nil {
		return usageRaw, true, "usage_invalid_json"
	}
	return encoded, true, ""
}

func observeZTAPIOpenAIUsage(c *gin.Context, info *RelayInfo, raw []byte, chatHeader http.Header) *dto.Usage {
	if ensureZTAPIMetering(info) == nil {
		return nil
	}
	invalid := false
	var observation *types.ZTAPIUnverifiedUsageObservation
	fail := func(reason string) {
		invalid = true
		RecordZTAPIUsageIntegrityFailure(c, info, reason)
		previous := info.ZTAPIMetering.UnverifiedUsage
		if observation != nil && (previous == nil || len(types.SanitizeZTAPIUsageIntegrityReasons([]string{previous.Reason})) == 0) {
			copy := *observation
			copy.Reason = reason
			info.ZTAPIMetering.UnverifiedUsage = copy.Sanitized()
		}
	}
	describeIncomplete := func(reason string) {
		if info.GetFinalRequestRelayFormat() != types.RelayFormatOpenAIResponses {
			reason = "usage_incomplete"
		}
		fail(reason)
	}
	var envelope map[string]json.RawMessage
	if basecommon.Unmarshal(raw, &envelope) != nil {
		fail("usage_invalid_json")
		return nil
	}
	duplicates, err := basecommon.FindDuplicateJsonObjectMembers(bytes.NewReader(raw))
	if err != nil {
		fail("usage_invalid_json")
		return nil
	}
	for _, duplicate := range duplicates {
		path := duplicate.Path
		if len(path) > 0 && (path[0] == "usage" ||
			(path[0] == "response" && (len(path) == 1 || path[1] == "usage"))) {
			fail("usage_invalid_json")
			return nil
		}
	}
	usageRaw := envelope["usage"]
	if len(usageRaw) == 0 && len(envelope["response"]) > 0 {
		var response map[string]json.RawMessage
		if basecommon.Unmarshal(envelope["response"], &response) != nil {
			fail("usage_invalid_json")
			return nil
		}
		usageRaw = response["usage"]
	}
	if len(usageRaw) == 0 || string(usageRaw) == "null" {
		return nil
	}
	var values map[string]json.RawMessage
	if basecommon.Unmarshal(usageRaw, &values) != nil {
		fail("usage_invalid_type")
		return nil
	}
	if len(values) == 0 {
		return nil
	}
	location := "nonstream"
	if info.IsStream {
		location = "stream"
	}
	observation = (&types.ZTAPIUnverifiedUsageObservation{Location: location, RawUsage: usageRaw}).Sanitized()
	if observation != nil && info.ZTAPIMetering.UnverifiedUsage == nil {
		info.ZTAPIMetering.UnverifiedUsage = observation
	}
	_, hasEmbeddedBilling := values["billing_usage"]
	normalized, embeddedClaude, reason := normalizeZTAPIEmbeddedClaudeBillingUsage(info, usageRaw)
	if hasEmbeddedBilling && !embeddedClaude && info.ChannelMeta != nil &&
		(info.ChannelId == 14 || (strings.TrimRight(info.ChannelBaseUrl, "/") == "https://fast.qianxing.pro" &&
			strings.HasPrefix(info.UpstreamModelName, "claude-"))) {
		fail("usage_semantic_conflict")
		return nil
	}
	if embeddedClaude {
		if reason != "" {
			fail(reason)
			return nil
		}
		usageRaw = normalized
		values = nil
		if basecommon.Unmarshal(usageRaw, &values) != nil {
			fail("usage_invalid_type")
			return nil
		}
	}
	trustedInputDetails := (!hasEmbeddedBilling || embeddedClaude) && ztapiTrustedInputDetailsRoute(info, embeddedClaude)
	deepSeekResponses := !hasEmbeddedBilling && ztapiXcloudDeepSeekV41FlashResponsesReceipt(info)
	qianxingCodex := ztapiQianxingCodexReceiptRoute(info)
	qianxingClaudeChat := ztapiQianxingClaudeChatReceiptRoute(info)
	numbers := make(map[string]int64)
	var hasCreationObject, hasAutoTTL bool
	var autoWrite int64
	var readNumbers func(map[string]json.RawMessage, string)
	readNumbers = func(fields map[string]json.RawMessage, prefix string) {
		for name, value := range fields {
			if qianxingCodex && ztapiIsCacheWriteCounter(name) && strings.TrimSpace(string(value)) != "0" {
				// Scope is limited to the verified zero-write wire contract.
				describeIncomplete("usage_unsupported_cache_field")
				continue
			}
			// DTO decoding accepts case-insensitive JSON keys; do not let an
			// unvalidated spelling overwrite a billed input detail.
			if (trustedInputDetails || qianxingClaudeChat || qianxingCodex) && ztapiHasCaseVariantUsageAlias(name) {
				fail("usage_alias_conflict")
				continue
			}
			if deepSeekResponses && ((name != "server_tool_use" && strings.EqualFold(name, "server_tool_use")) ||
				(name != "cache_creation_tokens" && strings.EqualFold(name, "cache_creation_tokens"))) {
				fail("usage_alias_conflict")
				continue
			}
			path := prefix + name
			if (prefix == "cache_creation." || strings.HasSuffix(prefix, ".cache_creation.")) &&
				name != "ephemeral_5m_input_tokens" && name != "ephemeral_1h_input_tokens" {
				describeIncomplete("usage_unsupported_cache_field")
				continue
			}
			switch name {
			case "attribution":
				if prefix != "" {
					fail("usage_incomplete")
				} else if reason := ztapiUsageAttributionReason(value); reason != "" {
					fail(reason)
				}
			case "server_tool_use":
				if deepSeekResponses {
					if prefix != "" {
						fail("usage_unsupported_server_tool_charge")
					} else if reason := ztapiXcloudDeepSeekServerToolReason(value); reason != "" {
						fail(reason)
					}
				}
			case "cache_write_tokens_details":
				if prefix == "input_tokens_details." && yunxinIncludedRoute(info, true) {
					autoWrite, hasAutoTTL = yunxinAutoTTL(value)
					if !hasAutoTTL {
						describeIncomplete("usage_unsupported_cache_field")
					}
				} else if !ztapiVerifiedZeroCacheWriteDetails(info, prefix, fields, value) {
					describeIncomplete("usage_unsupported_cache_field")
				}
			case "prompt_tokens_details", "input_tokens_details", "completion_tokens_details", "output_tokens_details", "cache_creation":
				if prefix != "" && !(name == "cache_creation" && (prefix == "prompt_tokens_details." || prefix == "input_tokens_details.")) {
					if name == "cache_creation" {
						describeIncomplete("usage_unsupported_cache_field")
					} else {
						fail("usage_incomplete")
					}
					continue
				}
				if string(value) == "null" {
					if name == "cache_creation" {
						fail("usage_invalid_type")
					}
					continue
				}
				var nested map[string]json.RawMessage
				if basecommon.Unmarshal(value, &nested) != nil {
					fail("usage_invalid_type")
					continue
				}
				hasCreationObject = hasCreationObject || name == "cache_creation"
				readNumbers(nested, path+".")
			case "prompt_tokens", "completion_tokens", "input_tokens", "output_tokens", "total_tokens",
				"cached_tokens", "cached_creation_tokens", "cache_write_tokens", "cache_creation_input_tokens", "cache_creation_tokens", "prompt_cache_hit_tokens", "prompt_cache_miss_tokens",
				"reasoning_tokens", "text_tokens", "image_tokens", "audio_tokens", "accepted_prediction_tokens", "rejected_prediction_tokens",
				"claude_cache_creation_5_m_tokens", "claude_cache_creation_1_h_tokens", "ephemeral_5m_input_tokens", "ephemeral_1h_input_tokens",
				"cache_write_5m_tokens", "cache_write_1h_tokens":
				if strings.Contains(name, "cache") || strings.HasPrefix(name, "ephemeral_") {
					switch path {
					case "input_tokens_details.cache_creation_tokens":
						if !deepSeekResponses {
							describeIncomplete("usage_unsupported_cache_field")
							continue
						}
					case "cached_tokens", "cached_creation_tokens", "prompt_cache_hit_tokens", "prompt_cache_miss_tokens",
						"prompt_tokens_details.cached_tokens", "input_tokens_details.cached_tokens",
						"prompt_tokens_details.cached_creation_tokens", "input_tokens_details.cached_creation_tokens",
						"prompt_tokens_details.cache_creation_input_tokens", "input_tokens_details.cache_creation_input_tokens",
						"prompt_tokens_details.cache_write_tokens", "input_tokens_details.cache_write_tokens",
						"claude_cache_creation_5_m_tokens", "claude_cache_creation_1_h_tokens",
						"cache_write_5m_tokens", "cache_write_1h_tokens",
						"cache_creation.ephemeral_5m_input_tokens", "cache_creation.ephemeral_1h_input_tokens",
						"prompt_tokens_details.cache_creation.ephemeral_5m_input_tokens", "prompt_tokens_details.cache_creation.ephemeral_1h_input_tokens",
						"input_tokens_details.cache_creation.ephemeral_5m_input_tokens", "input_tokens_details.cache_creation.ephemeral_1h_input_tokens":
					default:
						if path == "cache_creation_input_tokens" {
							fail("usage_semantic_conflict")
						} else {
							describeIncomplete("usage_unsupported_cache_field")
						}
					}
				}
				number, err := strconv.ParseInt(strings.TrimSpace(string(value)), 10, 64)
				if err != nil {
					if parseErr, ok := err.(*strconv.NumError); ok && parseErr.Err == strconv.ErrRange {
						fail("usage_invalid_quantity")
					} else {
						fail("usage_invalid_type")
					}
					continue
				}
				if number < 0 || number > math.MaxInt64/8 || number > int64(math.MaxInt) {
					fail("usage_invalid_quantity")
					continue
				}
				numbers[path] = number
			case "cache_read_input_tokens":
				// Native Messages counts exclude caches from input_tokens. They
				// cannot establish inclusive Chat/Responses accounting.
				fail("usage_semantic_conflict")
			default:
				key := strings.ToLower(name)
				if strings.Contains(key, "cache") || strings.Contains(key, "ttl_") || strings.Contains(key, "ephemeral_") {
					describeIncomplete("usage_unsupported_cache_field")
				} else if ztapiUnknownUsageCounter(key) && !ztapiZeroDiagnosticCounter(value) {
					fail("usage_incomplete")
				}
			}
		}
	}
	readNumbers(values, "")
	gemini := QianxingGeminiRoute(info)
	if gemini {
		if geminiCacheUnproven(usageRaw) {
			fail("usage_unsupported_cache_field")
			return nil
		}
		if invalid || chatHeader == nil || !normalizeGeminiChat(numbers) ||
			(hasEmbeddedBilling && !geminiBillingMatches(usageRaw, values["billing_usage"], numbers)) {
			fail("usage_alias_conflict")
			return nil
		}

	}
	var usage dto.Usage
	if basecommon.Unmarshal(usageRaw, &usage) != nil {
		fail("usage_invalid_type")
		return nil
	}
	if usage.UsageSemantic != "" && usage.UsageSemantic != "openai" {
		fail("usage_semantic_conflict")
	}
	if len(numbers) == 0 {
		return nil
	}
	alias := func(names ...string) (int64, bool) {
		var value int64
		found := false
		for _, name := range names {
			if other, ok := numbers[name]; ok {
				if found && value != other {
					fail("usage_alias_conflict")
				} else {
					value, found = other, true
				}
			}
		}
		return value, found
	}
	prompt, hasPrompt := numbers["prompt_tokens"]
	responsesInput, hasResponsesInput := numbers["input_tokens"]
	completion, hasCompletion := numbers["completion_tokens"]
	responsesOutput, hasResponsesOutput := numbers["output_tokens"]
	wireTotal, hasWireTotal := numbers["total_tokens"]
	qianxingCodexChat := qianxingCodex && info.GetFinalRequestRelayFormat() == types.RelayFormatOpenAI
	verifiedChatTotals := hasPrompt && prompt > 0 && hasCompletion && completion > 0 &&
		hasWireTotal && wireTotal >= completion && wireTotal-completion == prompt
	zeroChatInputAlias := qianxingCodexChat && verifiedChatTotals && hasResponsesInput && responsesInput == 0
	input, hasInput := prompt, hasPrompt
	if !zeroChatInputAlias {
		input, hasInput = alias("prompt_tokens", "input_tokens")
	}
	output, hasOutput := completion, hasCompletion
	// The verified Chat wire may include zero Responses input/output placeholders.
	// All cache aliases and billable dimensions still undergo normal validation.
	zeroChatOutputAlias := ((qianxingClaudeChat && hasResponsesInput && prompt == responsesInput) || qianxingCodexChat) &&
		verifiedChatTotals && hasResponsesOutput && responsesOutput == 0
	if !zeroChatOutputAlias {
		output, hasOutput = alias("completion_tokens", "output_tokens")
	}
	cacheRead, hasRead := alias("prompt_tokens_details.cached_tokens", "input_tokens_details.cached_tokens", "prompt_cache_hit_tokens", "cached_tokens")
	// Kimi Chat/Responses documents cache_write_tokens as an inclusive input
	// bucket; normalize it to the existing generic write counter, not a new fee.
	cacheWrite, hasWrite := alias("prompt_tokens_details.cached_creation_tokens", "input_tokens_details.cached_creation_tokens",
		"prompt_tokens_details.cache_creation_input_tokens", "input_tokens_details.cache_creation_input_tokens",
		"prompt_tokens_details.cache_write_tokens", "input_tokens_details.cache_write_tokens", "cached_creation_tokens",
		"input_tokens_details.cache_creation_tokens")
	write5m, has5m := alias("claude_cache_creation_5_m_tokens", "cache_creation.ephemeral_5m_input_tokens", "cache_write_5m_tokens",
		"prompt_tokens_details.cache_creation.ephemeral_5m_input_tokens", "input_tokens_details.cache_creation.ephemeral_5m_input_tokens")
	write1h, has1h := alias("claude_cache_creation_1_h_tokens", "cache_creation.ephemeral_1h_input_tokens", "cache_write_1h_tokens",
		"prompt_tokens_details.cache_creation.ephemeral_1h_input_tokens", "input_tokens_details.cache_creation.ephemeral_1h_input_tokens")
	_, pool5m := numbers["cache_write_5m_tokens"]
	_, pool1h := numbers["cache_write_1h_tokens"]
	strictCachePresence := ztapiIsKimiK3(info)
	omittedWrite := strictCachePresence && !hasWrite && !has5m && !has1h && !hasEmbeddedBilling && yunxinK3OmittedWrite(info, numbers, chatHeader, hasCreationObject)
	if strictCachePresence {
		header5m, header1h, present, reason := parseZTAPIKimiCacheWriteHeaders(chatHeader)
		if reason != "" {
			fail(reason)
		} else if present {
			if !hasWrite {
				fail("usage_incomplete")
			} else if cacheWrite != header5m+header1h {
				fail("usage_alias_conflict")
			}
			if (has5m && write5m != header5m) || (has1h && write1h != header1h) {
				fail("usage_alias_conflict")
			}
			if !invalid {
				write5m, write1h = header5m, header1h
				has5m, has1h = true, true
			}
		}
	}
	if yunxinIncludedRoute(info, false) {
		write, present := numbers["prompt_tokens_details.cache_write_tokens"]
		if yunxinHeaderConflict(chatHeader, write, present) || write1h != 0 || (!present && (hasWrite || write5m != 0)) {
			fail("usage_unsupported_cache_field")
		}
		if present {
			if chatHeader == nil || hasEmbeddedBilling || !yunxinIncludedCounters(numbers, false, write) {
				fail("usage_alias_conflict")
			}
			autoWrite = write
		}
	} else if hasAutoTTL {
		if hasEmbeddedBilling || hasCreationObject || !yunxinIncludedCounters(numbers, true, autoWrite) {
			fail("usage_alias_conflict")
		}
	} else if yunxinIncludedRoute(info, true) && (cacheWrite != 0 || write5m != 0 || write1h != 0) {
		fail("usage_unsupported_cache_field")
	}
	if autoWrite > 0 && !invalid {
		cacheWrite, write5m, write1h = 0, 0, 0
		hasWrite, has5m, has1h, pool5m, pool1h = false, false, false, false, false
		if usage.InputTokensDetails != nil {
			usage.InputTokensDetails.CachedCreationTokens = 0
		}
	}
	if (pool5m || pool1h) && has5m != has1h {
		describeIncomplete("usage_missing_cache_split")
	}
	// Frozen prices do not establish a presence contract for legacy suppliers.
	// Only the documented K3 version currently requires complete cache counters.
	if strictCachePresence {
		if has5m != has1h {
			fail("usage_incomplete")
		}
		for _, dimension := range info.ZTAPIPublicationSnapshot.BillingDimensions {
			if (dimension == "cache_read" && !hasRead) ||
				((dimension == "cache_write" || dimension == "cache_write_5m" || dimension == "cache_write_1h") && !hasWrite && !has5m && !has1h && !omittedWrite) {
				fail("usage_incomplete")
			}
		}
	}
	image, _ := alias("prompt_tokens_details.image_tokens", "input_tokens_details.image_tokens")
	audio, _ := alias("prompt_tokens_details.audio_tokens", "input_tokens_details.audio_tokens")
	text, hasText := alias("prompt_tokens_details.text_tokens", "input_tokens_details.text_tokens")
	outputImage, _ := alias("completion_tokens_details.image_tokens", "output_tokens_details.image_tokens")
	outputAudio, _ := alias("completion_tokens_details.audio_tokens", "output_tokens_details.audio_tokens")
	reasoning, _ := alias("completion_tokens_details.reasoning_tokens", "output_tokens_details.reasoning_tokens")
	alias("completion_tokens_details.text_tokens", "output_tokens_details.text_tokens")
	if qianxingClaudeChat && reasoning > output {
		fail("usage_invalid_quantity")
	}
	if !hasInput || !hasOutput {
		describeIncomplete("usage_missing_token_counts")
	}
	if has5m || has1h {
		if hasWrite && cacheWrite < write5m+write1h {
			fail("usage_alias_conflict")
			return nil
		}
		if !hasWrite {
			cacheWrite = write5m + write1h
		}
	}
	if invalid {
		return nil
	}
	if miss, ok := numbers["prompt_cache_miss_tokens"]; ok {
		if !hasRead {
			fail("usage_incomplete")
		} else if miss+cacheRead != input {
			fail("usage_total_mismatch")
		}
		if invalid {
			return nil
		}
	}
	if input > int64(math.MaxInt)-output {
		fail("usage_invalid_quantity")
		return nil
	}
	total, hasTotal := numbers["total_tokens"]
	if hasTotal && total != input+output {
		fail("usage_total_mismatch")
		return nil
	}
	uncached := input - cacheRead - cacheWrite
	billedImage := image
	if trustedInputDetails {
		if numbers["image_tokens"] > 0 || numbers["text_tokens"] > 0 || numbers["audio_tokens"] > 0 {
			fail("usage_incomplete")
			return nil
		}
		if ((image > 0 || text > 0) && image+audio+text > uncached) ||
			(image > 0 && hasText && image+audio+text != uncached) {
			fail("usage_total_mismatch")
			return nil
		}
		if image > 0 {
			if !hasInput || !hasOutput || !hasTotal {
				describeIncomplete("usage_missing_token_counts")
				return nil
			}
			snapshot := info.ZTAPIPublicationSnapshot
			activePrice := snapshot
			if snapshot.TokenPriceRulesJSON != "" {
				tierUsage := usage
				tierUsage.PromptTokens, tierUsage.CompletionTokens = int(input), int(output)
				tierUsage.PromptTokensDetails.AudioTokens = int(audio)
				var err error
				activePrice, _, err = SelectZTAPIFrozenTokenTier(snapshot, &tierUsage)
				if err != nil {
					describeIncomplete("usage_incomplete")
					return nil
				}
			}
			imageQuote, _ := ztapiFrozenUnitPrice(activePrice, "image_input_tokens", "token")
			if imageQuote == ZTAPIQuoteStateFree {
				fail("usage_incomplete")
				return nil
			}
			inputQuote, _ := ztapiFrozenUnitPrice(activePrice, "input_tokens", "token")
			_, hasImageRate := snapshot.SaleUSD["image_input_tokens"]
			_, hasTierImageRate := activePrice.SaleUSD["image_input_tokens"]
			if slices.Contains(snapshot.VisionInlineInputChannelIDs, info.ChannelId) &&
				imageQuote == ZTAPIQuoteStateMissing && !hasImageRate && !hasTierImageRate &&
				!slices.Contains(snapshot.BillingDimensions, "image_input_tokens") &&
				inputQuote == ZTAPIQuoteStateQuoted && audio == 0 && outputImage == 0 && outputAudio == 0 {
				billedImage = 0
			}
		}
	}
	usage.PromptTokens, usage.CompletionTokens = int(input), int(output)
	if gemini {
		usage.InputTokens = int(numbers["prompt_tokens"])
		usage.OutputTokens = int(numbers["completion_tokens"])
	}
	if zeroChatInputAlias {
		usage.InputTokens = int(input)
	}
	if zeroChatOutputAlias {
		usage.OutputTokens = int(output)
	}
	usage.TotalTokens = int(input + output)
	usage.PromptTokensDetails.CachedTokens = int(cacheRead)
	usage.PromptTokensDetails.CachedCreationTokens = int(cacheWrite)
	usage.ClaudeCacheCreation5mTokens, usage.ClaudeCacheCreation1hTokens = int(write5m), int(write1h)
	usage.UsageSemantic, usage.UsageSource = "openai", "upstream_reported"
	if value, ok := values["output_tokens_details"]; ok && len(values["completion_tokens_details"]) == 0 {
		_ = basecommon.Unmarshal(value, &usage.CompletionTokenDetails)
	}
	if qianxingClaudeChat {
		usage.CompletionTokenDetails.ReasoningTokens = int(reasoning)
	}
	if trustedInputDetails {
		// The aliases were checked above. Preserve separately rated media even
		// if the provider split its counters across both detail objects.
		usage.PromptTokensDetails.ImageTokens, usage.PromptTokensDetails.AudioTokens = int(billedImage), int(audio)
		if usage.InputTokensDetails != nil {
			usage.InputTokensDetails.ImageTokens, usage.InputTokensDetails.AudioTokens = int(billedImage), int(audio)
		}
		usage.CompletionTokenDetails.ImageTokens, usage.CompletionTokenDetails.AudioTokens = int(outputImage), int(outputAudio)
	}
	if gemini {
		usage.PromptTokensDetails.ImageTokens = 0
		if usage.InputTokensDetails != nil {
			usage.InputTokensDetails.ImageTokens = 0
		}
	}
	check := ValidateZTAPIUsageDimensions(nil, &RelayInfo{ZTAPIPublicationSnapshot: info.ZTAPIPublicationSnapshot}, &usage)
	for _, dimension := range check.InvalidDimensions {
		if dimension != "usage_zero_unconfirmed" {
			fail("usage_invalid_quantity")
		}
	}
	current := map[string]int64{
		"input": input, "output": output, "cache_read": cacheRead,
		"cache_write": cacheWrite, "cache_write_5m": write5m, "cache_write_1h": write1h,
		"input_uncached":          uncached,
		"cache_write_unspecified": cacheWrite - write5m - write1h,
	}
	if trustedInputDetails {
		current["input_image_detail"] = image
	}
	if autoWrite > 0 {
		current["yunxin_auto_write"] = autoWrite
	}
	if omittedWrite {
		current["yunxin_k3_omitted_write"] = 1
	}
	for name, previous := range info.ZTAPIUsageLastSnapshot {
		if current[name] < previous {
			fail("usage_snapshot_conflict")
		}
	}
	if invalid {
		return nil
	}
	info.ZTAPIUsageLastSnapshot = current
	info.ZTAPIMetering.UsageIntegrityComplete = true
	if c != nil {
		c.Set(usageIntegrityCompleteKey, true)
	}
	return &usage
}
