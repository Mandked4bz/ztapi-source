package model

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestYunxinIncludedCostProof(t *testing.T) {
	for _, tc := range []struct {
		name     string
		cfg      int
		policy   string
		input    int64
		output   int64
		write    int64
		expected string
	}{
		{"kimi-k3.1-pro", 161, string(ZTAPIPricePolicyYunxinBTier20261210), 3255, 102, 3072, "0.005422809954751"},
		{"gpt-5.6-luna", 81, string(ZTAPIPricePolicyReduction20261107), 16594, 69, 16510, "0.000965492084223"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := ZTAPIModelPriceSource{ModelConfigID: tc.cfg, SourceModel: tc.name, PricePolicy: tc.policy, PlatformCNYPerUnit: "6.63", Currency: "CNY"}
			src.ID, src.Version = 80, 2
			units := map[string]int64{"input_tokens": tc.input, "output_tokens": tc.output}
			q, ok := ZTAPIYunxinIncludedQuote(&src, "tier_0", tc.write, units)
			require.True(t, ok)
			snap, err := json.Marshal(map[string]any{"SourceModel": tc.name, "PublicName": "zt-" + tc.name, "PublicationID": tc.cfg, "PriceSourceID": 80, "PriceSourceVersion": 2, "PricePolicy": tc.policy, "AllowedChannelIDs": []int{2}})
			require.NoError(t, err)
			usage, err := json.Marshal(map[string]any{"yunxin_included_write": q})
			require.NoError(t, err)
			cost, ok := ReadZTAPIYunxinIncludedQuote(src, string(snap), string(usage), units)
			require.True(t, ok)
			require.Equal(t, tc.expected, cost.StringFixed(15))
			units["input_tokens"]++
			_, ok = ReadZTAPIYunxinIncludedQuote(src, string(snap), string(usage), units)
			require.False(t, ok)
		})
	}
}

func TestYunxinIncludedPriceCoverage(t *testing.T) {
	for source, cfg := range map[string]int{"glm-5": 25, "glm-5.1": 27, "glm-5.2": 28, "glm-5.3": 29, "glm-5.3-flash": 45, "kimi-k3.1-pro": 161, "kimi-k3.1-pro-highspeed": 162, "deepseek-v4-pro": 7, "deepseek-v4-flash": 5, "gpt-5.6-luna": 81, "gpt-6-luna": 135, "gpt-6.1-terra": 158} {
		policy := string(ZTAPIPricePolicyYunxinBTier20261210)
		switch cfg {
		case 25, 27:
			policy = string(ZTAPIPricePolicyReferralFloor20261107)
		case 81:
			policy = string(ZTAPIPricePolicyReduction20261107)
		}
		src := ZTAPIModelPriceSource{ModelConfigID: cfg, SourceModel: source, PricePolicy: policy, PlatformCNYPerUnit: "6.63", Currency: "CNY"}
		src.ID = 19
		units := map[string]int64{"input_tokens": 100, "output_tokens": 10, "cache_read": 100}
		short, ok := ZTAPIYunxinIncludedQuote(&src, "tier_0", 90, units)
		require.True(t, ok, source)
		if strings.HasPrefix(source, "gpt-") {
			long, ok := ZTAPIYunxinIncludedQuote(&src, "tier_1", 90, units)
			require.True(t, ok, source)
			require.NotEqual(t, long.CostCNY, short.CostCNY, source)
		}
	}
}
