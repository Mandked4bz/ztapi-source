package common

import (
	"encoding/json"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/types"
)

// Check both the immutable publication and the actual transport. A matching
// spelling in an untrusted usage object never authorizes a pricing exception.
func yunxinIncludedRoute(info *RelayInfo, responses bool) bool {
	s := info.ZTAPIPublicationSnapshot
	if s == nil || info.ChannelMeta == nil || info.ChannelId != 2 || strings.TrimRight(info.ChannelBaseUrl, "/") != "https://ai.yunxinapi.com/hub" ||
		s.PublicName != "zt-"+s.SourceModel || s.Modality != "text" || s.PriceSourceID <= 0 || s.PriceSourceVersion <= 0 ||
		s.XcloudCostSourceID != 0 || s.QianxingCostSourceID != 0 || !slices.Equal(s.AllowedChannelIDs, []int{2}) {
		return false
	}
	physical, gpt := types.ZTAPIYunxinAutoCacheRoute(s.SourceModel)
	if physical == "" || info.UpstreamModelName != physical || responses != gpt {
		return false
	}
	dims := s.BillingDimensions
	for _, name := range []string{"cache_read", "input_tokens", "output_tokens"} {
		if !slices.Contains(dims, name) {
			return false
		}
	}
	if gpt {
		return (len(dims) == 3 || len(dims) == 4 && slices.Contains(dims, "cache_write")) &&
			info.GetFinalRequestRelayFormat() == types.RelayFormatOpenAIResponses && info.ZTAPIYunxinCachePath == "/hub/v1/responses"
	}
	return len(dims) == 3 && info.GetFinalRequestRelayFormat() == types.RelayFormatOpenAI && info.ZTAPIYunxinCachePath == "/hub/v1/chat/completions"
}

func yunxinAutoTTL(raw json.RawMessage) (int64, bool) {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil || len(obj) != 2 || string(obj["ttl_12h_tokens"]) != "0" {
		return 0, false
	}
	n, err := strconv.ParseInt(string(obj["ttl_30m_tokens"]), 10, 64)
	return n, err == nil && n >= 0 && n <= math.MaxInt64/8 && n <= int64(math.MaxInt)
}

// The 5m/30m amounts are statistical subsets, not extra tokens. Validate
// every alias before removing them from the independent write dimensions.
func yunxinIncludedCounters(n map[string]int64, gpt bool, write int64) bool {
	input, output, prefix := "prompt_tokens", "completion_tokens", "prompt_tokens_details."
	if gpt {
		input, output, prefix = "input_tokens", "output_tokens", "input_tokens_details."
	}
	p, pok := n[input]
	c, cok := n[output]
	t, tok := n["total_tokens"]
	read, rok := n[prefix+"cached_tokens"]
	if !pok || !cok || !tok || !rok || p+c != t || read+write > p ||
		n["completion_tokens_details.reasoning_tokens"] > c || n["output_tokens_details.reasoning_tokens"] > c {
		return false
	}
	for key, v := range n {
		switch {
		case key == prefix+"cache_write_tokens":
			if v != write {
				return false
			}
		case strings.HasSuffix(key, "ephemeral_1h_input_tokens"), key == "cache_write_1h_tokens", key == "claude_cache_creation_1_h_tokens":
			if gpt || v != 0 {
				return false
			}
		case strings.HasSuffix(key, "ephemeral_5m_input_tokens"), key == "cache_write_5m_tokens", key == "claude_cache_creation_5_m_tokens":
			if gpt || v != write {
				return false
			}
		case strings.Contains(key, "creation"), strings.Contains(key, "cache_write"):
			return false
		}
	}
	return true
}

func yunxinHeaderConflict(h http.Header, write int64, hasWrite bool) bool {
	for k := range h {
		name := strings.ToLower(k)
		if strings.HasPrefix(name, "msh-usage-cache-write-tokens-") && name != "msh-usage-cache-write-tokens-1h" && name != "msh-usage-cache-write-tokens-5m" {
			return true
		}
	}
	five, hour, present, reason := parseZTAPIKimiCacheWriteHeaders(h)
	return reason != "" || present && (hour != 0 || !hasWrite || five != write)
}
