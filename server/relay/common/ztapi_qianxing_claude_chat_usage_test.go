package common

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

func TestZTAPIQianxingClaudeChatZeroOutputAlias(t *testing.T) {
	const raw = `{"usage":{"prompt_tokens":652,"input_tokens":652,"completion_tokens":2747,"output_tokens":0,"total_tokens":3399,"claude_cache_creation_5_m_tokens":0,"claude_cache_creation_1_h_tokens":0}}`
	for _, tc := range []struct {
		name, old, replacement string
		alter                  func(*RelayInfo)
	}{
		{name: "bridged responses"},
		{name: "direct chat", alter: func(info *RelayInfo) { info.FinalRequestRelayFormat = types.RelayFormatOpenAI }},
		{name: "wrong upstream endpoint", alter: func(info *RelayInfo) { info.UpstreamRequestPath = "/v1/messages" }},
		{name: "wrong channel", alter: func(info *RelayInfo) { info.ChannelId = 4 }},
		{name: "wrong provider", alter: func(info *RelayInfo) { info.ChannelBaseUrl = "https://other.example" }},
		{name: "other model", alter: func(info *RelayInfo) { info.UpstreamModelName = "claude-opus-5" }},
		{name: "no frozen Qianxing cost", alter: func(info *RelayInfo) { info.ZTAPIPublicationSnapshot.QianxingCostSourceID = 0 }},
		{name: "nonzero mismatch", old: `"output_tokens":0`, replacement: `"output_tokens":2`},
		{name: "input mismatch", old: `"input_tokens":652`, replacement: `"input_tokens":653`},
		{name: "missing input alias", old: `"input_tokens":652,`},
		{name: "missing total", old: `"total_tokens":3399,`},
		{name: "invalid total", old: `"total_tokens":3399`, replacement: `"total_tokens":3398`},
		{name: "unknown cache", old: `"total_tokens":3399`, replacement: `"total_tokens":3399,"unpriced_cache_tokens":4`},
		{name: "conflicting cache", old: `"total_tokens":3399`, replacement: `"total_tokens":3399,"cache_write_5m_tokens":5`},
		{name: "case variant", old: `"output_tokens":0`, replacement: `"output_tokens":0,"OUTPUT_TOKENS":1`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := uniformCacheWriteInfo()
			s := info.ZTAPIPublicationSnapshot
			s.SourceModel, s.PublicName, s.Modality = "claude-opus-5-5", "zt-claude-opus-5.5", "text"
			s.AllowedChannelIDs, s.PriceSourceID, s.QianxingCostSourceID = []int{14}, 12, 15
			info.ChannelMeta = &ChannelMeta{ChannelId: 14, ChannelType: constant.ChannelTypeOpenAI, ChannelBaseUrl: "https://fast.qianxing.pro", UpstreamModelName: "claude-opus-5-5"}
			info.UpstreamRequestPath = "/v1/chat/completions"
			info.FinalRequestRelayFormat = types.RelayFormatOpenAIResponses
			if tc.alter != nil {
				tc.alter(info)
			}
			input := raw
			if tc.old != "" {
				input = strings.Replace(raw, tc.old, tc.replacement, 1)
			}
			got := ObserveZTAPIOpenAIUsage(nil, info, []byte(input))
			if tc.name != "bridged responses" && tc.name != "direct chat" {
				require.Nil(t, got)
				require.True(t, ValidateZTAPIUsageDimensions(nil, info, &dto.Usage{}).Pending)
				return
			}
			require.NotNil(t, got)
			require.Equal(t, 2747, got.OutputTokens)
			result := ValidateZTAPIUsageDimensions(nil, info, got)
			require.False(t, result.Pending)
			require.Equal(t, int64(652), usageDimension(t, result, "input_tokens").Quantity)
			require.Equal(t, int64(2747), usageDimension(t, result, "output_tokens").Quantity)
		})
	}
}
