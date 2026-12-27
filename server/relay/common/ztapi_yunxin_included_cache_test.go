package common

import (
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
	"net/http"
	"strings"
	"testing"
)

func autoCacheInfo(source string) *RelayInfo {
	i := yunxinK3Receipt()
	s := i.ZTAPIPublicationSnapshot
	s.SourceModel, s.PublicName, i.OriginModelName = source, "zt-"+source, "zt-"+source
	s.BillingDimensions = []string{"cache_read", "input_tokens", "output_tokens"}
	physical, gpt := types.ZTAPIYunxinAutoCacheRoute(source)
	i.UpstreamModelName = physical
	i.ZTAPIYunxinCachePath = "/hub/v1/chat/completions"
	if gpt {
		i.ZTAPIYunxinCachePath = "/hub/v1/responses"
		i.FinalRequestRelayFormat = types.RelayFormatOpenAIResponses
	}
	return i
}

func TestYunxinIncludedWriteRoutes(t *testing.T) {
	const wire = `{"usage":{"total_tokens":3357,"cached_tokens":0,"prompt_tokens":3255,"completion_tokens":102,"prompt_tokens_details":{"cached_tokens":0,"cache_write_tokens":3072},"completion_tokens_details":{"reasoning_tokens":44}}}`
	for _, m := range []string{"kimi-k3.1-pro", "kimi-k3.1-pro-highspeed", "deepseek-v4-pro", "deepseek-v4-flash", "glm-5", "glm-5.1", "glm-5.2", "glm-5.3", "glm-5.3-flash"} {
		t.Run(m, func(t *testing.T) {
			info := autoCacheInfo(m)
			u := ObserveZTAPIOpenAIChatUsage(nil, info, []byte(wire), http.Header{})
			require.NotNil(t, u)
			require.Zero(t, u.PromptTokensDetails.CachedCreationTokens)
			require.EqualValues(t, 3072, info.ZTAPIUsageLastSnapshot["yunxin_auto_write"])
			require.EqualValues(t, 3255, usageDimension(t, ValidateZTAPIUsageDimensions(nil, info, u), "input_tokens").Quantity)
		})
	}
	for _, h := range []http.Header{
		{"Msh-Usage-Cache-Write-Tokens-5m": {"3072"}},
		{"Msh-Usage-Cache-Write-Tokens-5m": {"3071"}, "Msh-Usage-Cache-Write-Tokens-1h": {"1"}},
		{"Msh-Usage-Cache-Write-Tokens-5m": {"3071"}, "Msh-Usage-Cache-Write-Tokens-1h": {"0"}},
		{"Msh-Usage-Cache-Write-Tokens-12h": {"1"}},
	} {
		require.Nil(t, ObserveZTAPIOpenAIChatUsage(nil, autoCacheInfo("kimi-k3.1-pro"), []byte(wire), h))
	}
	for _, bad := range []string{
		strings.Replace(wire, "3072", "3256", 1),
		strings.Replace(wire, "3357", "3300", 1),
		strings.Replace(wire, `"total_tokens":3357,`, "", 1),
		strings.Replace(wire, "3072", `3072,"cache_creation":{"ephemeral_1h_input_tokens":1}`, 1),
		strings.Replace(wire, "3072", `3072,"cache_write_tokens":3072`, 1),
	} {
		require.Nil(t, ObserveZTAPIOpenAIChatUsage(nil, autoCacheInfo("kimi-k3.1-pro"), []byte(bad), http.Header{}))
	}
}

func TestYunxinIncludedTTLRequiresVerifiedOriginAndExactSplit(t *testing.T) {
	const wire = `{"usage":{"input_tokens":16594,"total_tokens":16663,"output_tokens":69,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens_details":{"ttl_12h_tokens":0,"ttl_30m_tokens":16510}},"output_tokens_details":{"reasoning_tokens":0}}}`
	for _, m := range []string{"gpt-5.6-luna", "gpt-6-luna", "gpt-6.1-terra"} {
		for _, w := range []string{wire, strings.Replace(wire, `"cached_tokens":0`, `"cached_tokens":84,"cache_write_tokens":16510`, 1)} {
			i := autoCacheInfo(m)
			u := ObserveZTAPIOpenAIUsage(nil, i, []byte(w))
			require.NotNil(t, u)
			require.Zero(t, u.PromptTokensDetails.CachedCreationTokens)
			require.EqualValues(t, 16510, i.ZTAPIUsageLastSnapshot["yunxin_auto_write"])
			require.EqualValues(t, 16594-u.PromptTokensDetails.CachedTokens, usageDimension(t, ValidateZTAPIUsageDimensions(nil, i, u), "input_tokens").Quantity)
		}
	}
	fresh := func() *RelayInfo { return autoCacheInfo("gpt-5.6-luna") }
	for _, bad := range []string{
		strings.Replace(wire, `"cached_tokens":0`, `"cached_tokens":85`, 1),
		strings.Replace(wire, `"cached_tokens":0`, `"cached_tokens":0,"cache_write_tokens":0`, 1),
		strings.Replace(wire, `"ttl_12h_tokens":0,`, "", 1),
		strings.Replace(wire, `"ttl_12h_tokens":0`, `"ttl_12h_tokens":1`, 1),
		strings.Replace(wire, "16510", `16510,"ttl_extra":0`, 1),
		strings.Replace(wire, "16510", `16510,"ttl_12h_tokens":0`, 1),
		strings.Replace(wire, "16510", `"16510"`, 1),
		strings.Replace(wire, "16510", `-1`, 1),
		strings.Replace(wire, "16663", `16662`, 1),
		strings.Replace(wire, `"total_tokens":16663,`, "", 1),
	} {
		require.Nil(t, ObserveZTAPIOpenAIUsage(nil, fresh(), []byte(bad)))
	}
	for _, alter := range []func(*RelayInfo){
		func(i *RelayInfo) { i.ChannelId = 13 },
		func(i *RelayInfo) { i.ChannelId = 14 },
		func(i *RelayInfo) { i.ChannelId = 8 },
		func(i *RelayInfo) { i.UpstreamModelName = "gpt-5.6-luna" },
		func(i *RelayInfo) { i.ChannelBaseUrl += "/wrong" },
		func(i *RelayInfo) { i.ZTAPIYunxinCachePath = "/hub/v1/chat/completions" },
		func(i *RelayInfo) { i.ZTAPIPublicationSnapshot.AllowedChannelIDs = []int{2, 13} },
	} {
		i := fresh()
		alter(i)
		require.Nil(t, ObserveZTAPIOpenAIUsage(nil, i, []byte(wire)))
	}
}
