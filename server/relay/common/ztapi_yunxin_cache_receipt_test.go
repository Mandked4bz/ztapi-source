package common

import (
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

func yunxinK3Receipt() *RelayInfo {
	info := cacheUsageInfo()
	info.FinalRequestRelayFormat = types.RelayFormatOpenAI
	info.OriginModelName = "zt-kimi-k3"
	info.ChannelMeta = &ChannelMeta{ChannelId: 2, ChannelBaseUrl: "https://ai.yunxinapi.com/hub", UpstreamModelName: "kimi-k3-prime"}
	snap := info.ZTAPIPublicationSnapshot
	snap.SourceModel, snap.PublicName, snap.Modality = "kimi-k3", info.OriginModelName, "text"
	snap.AllowedChannelIDs = []int{2}
	snap.PricePolicy, snap.PriceSourceID, snap.PriceSourceVersion = types.ZTAPIYunxinBTierPolicy20261210, 1, 6
	snap.BillingDimensions = []string{"input_tokens", "output_tokens", "cache_read", "cache_write_5m", "cache_write_1h"}
	delete(snap.SaleUSD, "cache_write")
	return info
}

func TestYunxinK3AbsentWriteRequiresBalancedReceipt(t *testing.T) {
	const wire = `{"usage":{"total_tokens":3383,"prompt_tokens":3255,"completion_tokens":128,"prompt_tokens_details":{"cached_tokens":0},"completion_tokens_details":{"reasoning_tokens":49}}}`
	for _, raw := range []string{wire, `{"usage":{"total_tokens":4086,"prompt_tokens":3315,"completion_tokens":771,"prompt_tokens_details":{"cached_tokens":0},"completion_tokens_details":{"reasoning_tokens":630}}}`} {
		info := yunxinK3Receipt()
		u := ObserveZTAPIOpenAIChatUsage(nil, info, []byte(raw), http.Header{})
		require.NotNil(t, u)
		require.Zero(t, u.PromptTokensDetails.CachedCreationTokens)
		require.False(t, ValidateZTAPIUsageDimensions(nil, info, u).Pending)
	}
	for _, tc := range []struct {
		name, from, to string
		hdr            http.Header
	}{
		{"no read", "\"cached_tokens\":0", "", nil},
		{"no total", "\"total_tokens\":3383,", "", nil},
		{"wrong total", "3383", "3384", nil},
		{"wrong counter", "prompt_tokens\"", "input_tokens\"", nil},
		{"read overflow", "\"cached_tokens\":0", "\"cached_tokens\":3256", nil},
		{"reasoning overflow", "49", "129", nil},
		{"unknown ttl", "", "", http.Header{"Msh-Usage-Cache-Write-Tokens-12h": {"1"}}},
		{"partial", "", "", http.Header{"Msh-Usage-Cache-Write-Tokens-5m": {"0"}}},
		{"orphan headers", "", "", http.Header{"Msh-Usage-Cache-Write-Tokens-5m": {"0"}, "Msh-Usage-Cache-Write-Tokens-1h": {"0"}}},
		{"ambiguous write", "\"cached_tokens\":0", "\"cached_tokens\":0,\"cache_write_tokens\":20", nil},
		{"empty split", "\"cached_tokens\":0", "\"cached_tokens\":0,\"cache_creation\":{}", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			i := yunxinK3Receipt()
			u := ObserveZTAPIOpenAIChatUsage(nil, i, []byte(strings.Replace(wire, tc.from, tc.to, 1)), tc.hdr)
			require.True(t, u == nil || ValidateZTAPIUsageDimensions(nil, i, u).Pending)
		})
	}
	require.Nil(t, ObserveZTAPIOpenAIUsage(nil, yunxinK3Receipt(), []byte(wire)))
	for _, mutate := range []func(*RelayInfo){
		func(i *RelayInfo) { i.ZTAPIPublicationSnapshot.BillingDimensions[4] = "cache_write" },
		func(i *RelayInfo) { i.ZTAPIPublicationSnapshot.QianxingCostSourceID = 1 },
		func(i *RelayInfo) { i.ChannelId = 13 },
		func(i *RelayInfo) { i.ChannelBaseUrl += ".bad" },
		func(i *RelayInfo) { i.UpstreamModelName = "kimi-k3" },
		func(i *RelayInfo) { i.ZTAPIPublicationSnapshot.AllowedChannelIDs = []int{2, 4} },
		func(i *RelayInfo) { i.ZTAPIPublicationSnapshot.PriceSourceVersion = 5 },
		func(i *RelayInfo) { i.FinalRequestRelayFormat = types.RelayFormatOpenAIResponses },
	} {
		i := yunxinK3Receipt()
		mutate(i)
		require.Nil(t, ObserveZTAPIOpenAIChatUsage(nil, i, []byte(wire), nil))
	}
}

func TestYunxinUnpricedThreeBucketWritesRemainVisible(t *testing.T) {
	for _, name := range []string{"kimi-k3.1-pro", "kimi-k3.1-pro-highspeed", "deepseek-v4-pro", "deepseek-v4-flash", "glm-5", "glm-5.1", "glm-5.2", "glm-5.3", "glm-5.3-flash"} {
		t.Run(name, func(t *testing.T) {
			info := yunxinK3Receipt()
			snap := info.ZTAPIPublicationSnapshot
			snap.SourceModel, snap.PublicName, info.OriginModelName = name, "zt-"+name, "zt-"+name
			snap.BillingDimensions = []string{"input_tokens", "output_tokens", "cache_read"}
			delete(snap.SaleUSD, "cache_write_5m")
			delete(snap.SaleUSD, "cache_write_1h")
			info.UpstreamModelName = name
			if !strings.HasPrefix(name, "glm-") {
				info.UpstreamModelName += "-prime"
			}
			const receipt = `{"usage":{"total_tokens":3357,"cached_tokens":0,"prompt_tokens":3255,"completion_tokens":102,"prompt_tokens_details":{"cached_tokens":0,"cache_write_tokens":3072},"completion_tokens_details":{"reasoning_tokens":44}}}`
			usage := ObserveZTAPIOpenAIChatUsage(nil, info, []byte(receipt), http.Header{})
			require.NotNil(t, usage)
			result := ValidateZTAPIUsageDimensions(nil, info, usage)
			require.True(t, result.Pending)
			require.Contains(t, result.MissingDimensions, "cache_write")
			require.EqualValues(t, 183, usageDimension(t, result, "input_tokens").Quantity)
			require.EqualValues(t, 3072, usage.PromptTokensDetails.CachedCreationTokens)
			for _, bad := range []string{
				strings.Replace(receipt, "3072", "3256", 1),
				strings.Replace(receipt, "3072", "-1", 1),
				strings.Replace(receipt, "3072", "null", 1),
				strings.Replace(receipt, "3072", `3072,"cache_write_tokens":3072`, 1),
				strings.Replace(receipt, "3072", `3072,"cached_creation_tokens":3071`, 1),
				strings.Replace(receipt, "3357", "3358", 1),
			} {
				i := *info
				i.ZTAPIUsageLastSnapshot = nil
				i.ZTAPIMetering = nil
				u := ObserveZTAPIOpenAIChatUsage(nil, &i, []byte(bad), http.Header{})
				require.True(t, u == nil || len(ValidateZTAPIUsageDimensions(nil, &i, u).InvalidDimensions) > 0)
			}
		})
	}
}

func TestYunxinTTLCountersNeverAuthorizeTheirOwnPrice(t *testing.T) {
	const wire = `{"usage":{"input_tokens":16594,"total_tokens":16663,"output_tokens":69,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens_details":{"ttl_12h_tokens":0,"ttl_30m_tokens":16510}},"output_tokens_details":{"reasoning_tokens":0}}}`
	for _, name := range []string{"gpt-5.6-luna", "gpt-6-luna", "gpt-6.1-terra"} {
		t.Run(name, func(t *testing.T) {
			for _, data := range []string{
				wire,
				strings.Replace(wire, `"cached_tokens":0`, `"cached_tokens":85`, 1),
				strings.Replace(wire, `"cached_tokens":0`, `"cached_tokens":0,"cache_write_tokens":16509`, 1),
				strings.Replace(wire, `"ttl_12h_tokens":0,`, "", 1),
				strings.Replace(wire, "16510", `16510,"ttl_12h_tokens":0`, 1),
				strings.Replace(wire, "16510", `16510,"ttl_extra_tokens":0`, 1),
				strings.Replace(wire, "16510", "9223372036854775808", 1),
				strings.Replace(wire, "16510", "-1", 1),
				strings.Replace(wire, "16510", "null", 1),
				strings.Replace(wire, "16510", `"16510"`, 1),
				strings.Replace(wire, "16510", "1.5", 1),
			} {
				info := uniformCacheWriteInfo()
				s := info.ZTAPIPublicationSnapshot
				s.SourceModel, s.PublicName, s.AllowedChannelIDs, s.Modality = name, "zt-"+name, []int{2}, "text"
				s.WorkbenchSnapshotID = 1618
				info.ChannelMeta = &ChannelMeta{ChannelId: 2, ChannelBaseUrl: "https://ai.yunxinapi.com/hub", UpstreamModelName: name + "-hc"}
				info.FinalRequestRelayFormat = types.RelayFormatOpenAIResponses
				require.Nil(t, ObserveZTAPIOpenAIUsage(nil, info, []byte(data)))
				require.NotEmpty(t, info.ZTAPIMetering.UsageIntegrityReasons)
			}
		})
	}
}
