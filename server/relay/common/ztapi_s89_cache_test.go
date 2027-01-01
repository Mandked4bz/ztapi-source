package common

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/types"
)

func TestS89R1UnverifiedCache(t *testing.T) {
	for _, source := range []string{"gemini-4-hydrogen", "gemini-helium", "gemini-4-neon"} {
		info := &RelayInfo{RelayFormat: types.RelayFormatOpenAI, ChannelMeta: &ChannelMeta{ChannelId: 15, ChannelType: constant.ChannelTypeOpenAI, ChannelBaseUrl: types.QianxingGeminiOrigin, UpstreamModelName: source},
			ZTAPIPublicationSnapshot: &ZTAPIPublicationSnapshot{SourceModel: source, PublicName: "zt-" + source, PriceSourceID: 1, PriceSourceVersion: 1, QianxingCostSourceID: 2, Modality: "text", AllowedChannelIDs: []int{15}, VisionInlineInputChannelIDs: []int{15}, BillingDimensions: []string{"input_tokens", "output_tokens", "cache_read", "cache_write"}, SaleUSD: map[string]string{"input_tokens": "1", "output_tokens": "5", "cache_read": "0.05", "cache_write": "1.25"}}}
		if !QianxingGeminiRoute(info) {
			t.Fatal("fixture mismatch")
		}
		for _, tc := range []struct{ name, fields string }{
			{"hit", `"prompt_tokens_details":{"cached_tokens":32}`},
			{"write", `"input_tokens_details":{"cache_write_tokens":32}`},
			{"ttl", `"cache_creation":{"ephemeral_1h_input_tokens":32}`},
			{"ttl12h", `"input_tokens_details":{"cache_write_tokens_details":{"ttl_12h_tokens":32}}`},
			{"unpriced-subtree", `"diagnostics":{"cache_write_tokens_details":{"new_window":2}}`},
			{"hidden", `"attribution":{"items":[{"cc1h":32}]}`},
			{"invalid-zero", `"cc":"0"`},
			{"upper", `"CR":4`},
			{"cr", `"cr":32`},
			{"cc", `"cc":32`},
			{"cc1h", `"cc1h":32`},
			{"cc12h", `"cc12h":32`},
			{"nested", `"billing_tokens":{"cc":32}`},
			{"buckets", `"buckets":{"cr":32}`},
			{"bad-case", `"CACHED_TOKENS":32`},
		} {
			t.Run(source+"/"+tc.name, func(t *testing.T) {
				x := RelayInfo{RelayFormat: info.RelayFormat, ChannelMeta: info.ChannelMeta, ZTAPIPublicationSnapshot: info.ZTAPIPublicationSnapshot}
				raw := fmt.Sprintf(`{"usage":{"prompt_tokens":2048,"completion_tokens":30,"total_tokens":2078,"input_tokens":0,"output_tokens":0,%s}}`, tc.fields)
				if u := ObserveZTAPIOpenAIChatUsage(nil, &x, []byte(raw), http.Header{}); u != nil {
					t.Fatal("unverified cache accepted")
				}
			})
		}
	}
}
