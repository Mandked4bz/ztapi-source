package common

import (
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

// ObserveZTAPIOpenAIChatUsage accepts K3 TTL evidence only from upstream Chat
// responses. Native Responses callers must keep using ObserveZTAPIOpenAIUsage.
func ObserveZTAPIOpenAIChatUsage(c *gin.Context, info *RelayInfo, raw []byte, header http.Header) *dto.Usage {
	if ztapiIsKimiK3(info) {
		if evidence := ensureZTAPIMetering(info); evidence != nil {
			five, hour, present, reason := parseZTAPIKimiCacheWriteHeaders(header)
			if present && reason == "" {
				evidence.KimiCacheWriteHeaders = &types.ZTAPIKimiCacheWriteHeaders{Tokens5m: five, Tokens1h: hour}
			}
		}
	}
	// nil is reserved for callers that did not inspect Chat headers.
	if header == nil && ztapiIsKimiK3(info) {
		header = http.Header{}
	}
	return observeZTAPIOpenAIUsage(c, info, raw, header)
}

func ztapiIsKimiK3(info *RelayInfo) bool {
	if info == nil || info.ZTAPIPublicationSnapshot == nil {
		return false
	}
	models := []string{info.OriginModelName, info.ZTAPIPublicationSnapshot.PublicName, info.ZTAPIPublicationSnapshot.SourceModel}
	if info.ChannelMeta != nil {
		models = append(models, info.UpstreamModelName)
	}
	for _, model := range models {
		if model == "kimi-k3" || model == "zt-kimi-k3" {
			return true
		}
	}
	return false
}

func parseZTAPIKimiCacheWriteHeaders(header http.Header) (five, hour int64, present bool, reason string) {
	read := func(name string) (int64, bool, string) {
		var values []string
		matches := 0
		for key, entries := range header {
			if strings.EqualFold(key, name) {
				matches++
				values = append(values, entries...)
			}
		}
		if matches == 0 {
			return 0, false, ""
		}
		if matches != 1 || len(values) != 1 || values[0] == "" {
			return 0, true, "usage_invalid_type"
		}
		for _, digit := range []byte(values[0]) {
			if digit < '0' || digit > '9' {
				return 0, true, "usage_invalid_type"
			}
		}
		value, err := strconv.ParseInt(values[0], 10, strconv.IntSize)
		if err != nil {
			return 0, true, "usage_invalid_quantity"
		}
		return value, true, ""
	}
	five, hasFive, fiveReason := read("Msh-Usage-Cache-Write-Tokens-5m")
	hour, hasHour, hourReason := read("Msh-Usage-Cache-Write-Tokens-1h")
	if fiveReason != "" {
		return 0, 0, true, fiveReason
	}
	if hourReason != "" {
		return 0, 0, true, hourReason
	}
	if hasFive != hasHour {
		return 0, 0, true, "usage_incomplete"
	}
	if five > int64(math.MaxInt)-hour {
		return 0, 0, true, "usage_invalid_quantity"
	}
	return five, hour, hasFive && hasHour, ""
}

// A missing counter is not generally a zero. Only the pinned five-bucket
// K3 Chat receipt can prove the no-write case from a complete, balanced bill.
func yunxinK3OmittedWrite(info *RelayInfo, numbers map[string]int64, header http.Header, hasCreationObject bool) bool {
	s := info.ZTAPIPublicationSnapshot
	if header == nil || info.ChannelMeta == nil || info.ChannelId != 2 || strings.TrimRight(info.ChannelBaseUrl, "/") != "https://ai.yunxinapi.com/hub" ||
		s.XcloudCostSourceID != 0 || s.QianxingCostSourceID != 0 || len(s.BillingDimensions) != 5 ||
		(info.ZTAPIMetering != nil && info.ZTAPIMetering.KimiCacheWriteHeaders != nil) ||
		info.UpstreamModelName != "kimi-k3-prime" || info.GetFinalRequestRelayFormat() != types.RelayFormatOpenAI ||
		s.SourceModel != "kimi-k3" || s.PublicName != "zt-kimi-k3" || s.Modality != "text" ||
		s.PricePolicy != types.ZTAPIYunxinBTierPolicy20261210 || s.PriceSourceVersion != 6 || s.PriceSourceID <= 0 ||
		len(s.AllowedChannelIDs) != 1 || s.AllowedChannelIDs[0] != 2 || hasCreationObject {
		return false
	}
	for _, dim := range []string{"input_tokens", "output_tokens", "cache_read", "cache_write_5m", "cache_write_1h"} {
		if !slices.Contains(s.BillingDimensions, dim) {
			return false
		}
	}
	for name := range header {
		if strings.HasPrefix(strings.ToLower(name), "msh-usage-cache-write-tokens-") {
			return false
		}
	}
	for _, name := range []string{"prompt_tokens", "completion_tokens", "total_tokens", "prompt_tokens_details.cached_tokens"} {
		if _, present := numbers[name]; !present {
			return false
		}
	}
	p, c := numbers["prompt_tokens"], numbers["completion_tokens"]
	return p+c == numbers["total_tokens"] && numbers["prompt_tokens_details.cached_tokens"] <= p &&
		numbers["completion_tokens_details.reasoning_tokens"] <= c && numbers["output_tokens_details.reasoning_tokens"] <= c
}
