package common

import (
	"fmt"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/types"
	"net/http"
	"strings"
	"testing"
)

func TestS89Chat(t *testing.T) {
	for _, tt := range []struct {
		source       string
		p, c, img, r int
	}{
		{"gemini-4-hydrogen", 43, 43, 0, 41},
		{"gemini-4-neon", 43, 76, 0, 74},
		{"gemini-helium", 43, 64, 0, 62},
		{"gemini-4-hydrogen", 1142, 29, 1089, 27},
		{"gemini-4-neon", 1142, 46, 1089, 44},
		{"gemini-helium", 1142, 95, 1089, 93},
	} {
		newInfo := func() *RelayInfo {
			return &RelayInfo{RelayFormat: types.RelayFormatOpenAI, ChannelMeta: &ChannelMeta{ChannelId: 15, ChannelType: constant.ChannelTypeOpenAI, ChannelBaseUrl: types.QianxingGeminiOrigin, UpstreamModelName: tt.source}, ZTAPIPublicationSnapshot: &ZTAPIPublicationSnapshot{
				SourceModel: tt.source, PublicName: "zt-" + tt.source, PriceSourceID: 1, PriceSourceVersion: 1, QianxingCostSourceID: 2, Modality: "text", AllowedChannelIDs: []int{15}, VisionInlineInputChannelIDs: []int{15}, BillingDimensions: []string{"input_tokens", "output_tokens", "cache_read", "cache_write"}, SaleUSD: map[string]string{"input_tokens": "1", "output_tokens": "5", "cache_read": "0.05", "cache_write": "1.25"}}}
		}
		wire := fmt.Sprintf(`{"usage":{"prompt_tokens":%d,"completion_tokens":%d,"total_tokens":%d,"input_tokens":0,"output_tokens":0,"prompt_tokens_details":{"image_tokens":%d},"completion_tokens_details":{"reasoning_tokens":%d}}}`, tt.p, tt.c, tt.p+tt.c, tt.img, tt.r)
		info := newInfo()
		u := ObserveZTAPIOpenAIChatUsage(nil, info, []byte(wire), http.Header{})
		if u == nil || u.PromptTokens != tt.p || u.CompletionTokens != tt.c || u.InputTokens != tt.p || u.OutputTokens != tt.c || u.PromptTokensDetails.ImageTokens != 0 {
			t.Fatalf("missing or double-counted %s %d: %+v", tt.source, tt.img, u)
		}
		for _, bad := range []string{strings.Replace(wire, `"input_tokens":0`, `"input_tokens":5`, 1), strings.Replace(wire, `"output_tokens":0`, `"cache_write_tokens":10`, 1), strings.Replace(wire, `"reasoning_tokens":`, `"reasoning_tokens":9000`, 1), strings.Replace(wire, `"total_tokens":`, `"total_tokens":99`, 1), `{"usage":{"prompt_tokens":12,"completion_tokens":0,"total_tokens":12}}`} {
			if ObserveZTAPIOpenAIChatUsage(nil, newInfo(), []byte(bad), http.Header{}) != nil {
				t.Fatalf("unsafe: %s", bad)
			}
		}
		for _, id := range []int{2, 4, 13, 14} {
			x := newInfo()
			x.ChannelId = id
			if ObserveZTAPIOpenAIChatUsage(nil, x, []byte(wire), http.Header{}) != nil {
				t.Fatal("escaped route", id)
			}
		}
		if ObserveZTAPIOpenAIUsage(nil, newInfo(), []byte(wire)) != nil {
			t.Fatal("raw route")
		}
	}
}
