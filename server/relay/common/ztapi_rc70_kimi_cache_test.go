package common

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestZTAPIRC70KimiK3ActualCacheReceipt(t *testing.T) {
	raw := []byte(`{"usage":{"prompt_tokens":3236,"completion_tokens":110,"total_tokens":3346,"prompt_tokens_details":{"cached_tokens":0,"cache_creation_input_tokens":3072,"cache_write_tokens":3072,"cache_creation":{"ephemeral_5m_input_tokens":3072,"ephemeral_1h_input_tokens":0}},"completion_tokens_details":{"reasoning_tokens":33}}}`)
	headers := http.Header{"Msh-Usage-Cache-Write-Tokens-5m": []string{"3072"}, "Msh-Usage-Cache-Write-Tokens-1h": []string{"0"}}
	for _, revised := range []bool{false, true} {
		info := cacheUsageInfo()
		snap := info.ZTAPIPublicationSnapshot
		snap.SourceModel = "kimi-k3"
		snap.PublicName = "zt-kimi-k3"
		snap.BillingDimensions = []string{"cache_read", "input_tokens", "output_tokens"}
		snap.SaleUSD = map[string]string{"input_tokens": "2.7450980392", "output_tokens": "13.7254901961", "cache_read": "0.2745098039"}
		if revised {
			snap.BillingDimensions = append(snap.BillingDimensions, "cache_write_5m", "cache_write_1h")
			snap.SaleUSD["cache_write_5m"] = "2.7450980392"
			snap.SaleUSD["cache_write_1h"] = "5.4901960784"
		}
		usage := ObserveZTAPIOpenAIChatUsage(nil, info, raw, headers)
		require.NotNil(t, usage)
		result := ValidateZTAPIUsageDimensions(nil, info, usage)
		require.Equal(t, !revised, result.Pending)
		if !revised {
			require.Contains(t, result.MissingDimensions, "cache_write_5m")
			continue
		}
		require.EqualValues(t, 164, usageDimension(t, result, "input_tokens").Quantity)
		require.EqualValues(t, 110, usageDimension(t, result, "output_tokens").Quantity)
		require.EqualValues(t, 3072, usageDimension(t, result, "cache_write_5m").Quantity)
		require.Len(t, result.Dimensions, 3)
	}
}
