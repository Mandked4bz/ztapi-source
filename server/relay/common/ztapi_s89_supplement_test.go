package common

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/types"
)

// Numeric projections only: neither conversation data nor supplier identifiers.
func TestS89SupplementChat(t *testing.T) {
	for _, tt := range []struct {
		src                  string
		stream               bool
		p, c, text, thinking int
	}{
		{"gemini-4-hydrogen", false, 10327, 37, 19, 18}, {"gemini-4-hydrogen", false, 10370, 5, 5, 0},
		{"gemini-4-neon", false, 10327, 54, 19, 35}, {"gemini-4-neon", false, 10370, 5, 5, 0},
		{"gemini-4-hydrogen", true, 10307, 109, 2, 107}, {"gemini-4-neon", true, 10307, 130, 2, 128},
		{"gemini-helium", false, 10255, 45, 2, 43}, {"gemini-helium", true, 10255, 54, 2, 52},
	} {
		t.Run(fmt.Sprintf("%s-%d", tt.src, tt.c), func(t *testing.T) {
			info := func() *RelayInfo {
				return &RelayInfo{IsStream: tt.stream, RelayFormat: types.RelayFormatOpenAI, ChannelMeta: &ChannelMeta{ChannelId: 15, ChannelType: constant.ChannelTypeOpenAI, ChannelBaseUrl: types.QianxingGeminiOrigin, UpstreamModelName: tt.src}, ZTAPIPublicationSnapshot: &ZTAPIPublicationSnapshot{
					SourceModel: tt.src, PublicName: "zt-" + tt.src, PriceSourceID: 1, PriceSourceVersion: 1, QianxingCostSourceID: 2, Modality: "text", AllowedChannelIDs: []int{15}, VisionInlineInputChannelIDs: []int{15}, BillingDimensions: []string{"input_tokens", "output_tokens", "cache_read", "cache_write"}, SaleUSD: map[string]string{"input_tokens": "1", "output_tokens": "5", "cache_read": "0.05", "cache_write": "1.25"}}}
			}
			wire := fmt.Sprintf(`{"usage":{"prompt_tokens":%[1]d,"completion_tokens":%[2]d,"total_tokens":%[3]d,"billing_usage":{"gemini_usage_metadata":{"promptTokenCount":%[1]d,"toolUsePromptTokenCount":0,"candidatesTokenCount":%[4]d,"totalTokenCount":%[3]d,"thoughtsTokenCount":%[5]d,"cachedContentTokenCount":0}},"prompt_tokens_details":{"cached_tokens":0,"text_tokens":%[1]d,"audio_tokens":0,"image_tokens":0},"completion_tokens_details":{"text_tokens":%[4]d,"audio_tokens":0,"image_tokens":0,"reasoning_tokens":%[5]d},"input_tokens":0,"output_tokens":0,"claude_cache_creation_5_m_tokens":0,"claude_cache_creation_1_h_tokens":0}}`, tt.p, tt.c, tt.p+tt.c, tt.text, tt.thinking)
			u := ObserveZTAPIOpenAIChatUsage(nil, info(), []byte(wire), http.Header{})
			// Synthetic composite from the recorded text envelope and vision subset.
			vision := strings.Replace(wire, fmt.Sprintf(`"text_tokens":%d,"audio_tokens":0,"image_tokens":0`, tt.p), fmt.Sprintf(`"text_tokens":%d,"audio_tokens":0,"image_tokens":1089`, tt.p-1089), 1)
			vision = strings.Replace(vision, `"input_tokens":0`, `"input_tokens":0,"input_tokens_details":{"image_tokens":1089}`, 1)
			img := ObserveZTAPIOpenAIChatUsage(nil, info(), []byte(vision), http.Header{})
			if img == nil || img.PromptTokens != tt.p || img.PromptTokensDetails.ImageTokens != 0 || (img.InputTokensDetails != nil && img.InputTokensDetails.ImageTokens != 0) {
				t.Fatal("vision subset rejected or double billed")
			}
			for _, bad := range []string{
				strings.Replace(vision, `,"cachedContentTokenCount":0`, "", 1),
				strings.Replace(vision, `"cachedContentTokenCount":0`, `"cachedContentTokenCount":4096`, 1),
				strings.ReplaceAll(vision, ":1089", ":1090"),
				strings.Replace(vision, ":1089", ":1088", 1),
				strings.Replace(vision, `"audio_tokens":0`, `"audio_tokens":1`, 1),
				strings.Replace(vision, `"cached_tokens":0`, `"cached_tokens":1`, 1),
			} {
				if ObserveZTAPIOpenAIChatUsage(nil, info(), []byte(bad), http.Header{}) != nil {
					t.Fatal("unsafe composite accepted")
				}
			}
			if u == nil || u.PromptTokens != tt.p || u.CompletionTokens != tt.c || u.CompletionTokenDetails.ReasoningTokens != tt.thinking {
				t.Fatal("numeric contract rejected or drifted")
			}
			for _, bad := range []string{`"cachedContentTokenCount":1`, `"cachedContentTokenCount":0,"cc":2`, `"cachedContentTokenCount":0,"unknown":0`, `"cachedContentTokenCount":null`, `"cachedContentTokenCount":0,"cachedContentTokenCount":0`} {
				if ObserveZTAPIOpenAIChatUsage(nil, info(), []byte(strings.Replace(wire, `"cachedContentTokenCount":0`, bad, 1)), http.Header{}) != nil {
					t.Fatalf("unsafe %s", bad)
				}
			}
			for _, key := range []string{"promptTokenCount", "totalTokenCount", "thoughtsTokenCount", "toolUsePromptTokenCount", "candidatesTokenCount", "reasoning_tokens"} {
				if ObserveZTAPIOpenAIChatUsage(nil, info(), []byte(strings.Replace(wire, `"`+key+`":`, `"`+key+`":9`, 1)), http.Header{}) != nil {
					t.Fatal(key)
				}
			}
		})
	}
}
