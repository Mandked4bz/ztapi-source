package common

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

const qianxingZeroWriteFixture = `{"usage":{"input_tokens":5757,"output_tokens":5,"total_tokens":5762,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0,"cache_write_tokens_details":{"ttl_30m_tokens":0,"ttl_12h_tokens":0}},"output_tokens_details":{"reasoning_tokens":0}}}`

func TestZTAPIQianxingCodexUsageZeroWrites(t *testing.T) {
	for _, tc := range []struct {
		name   string
		wire   string
		mutate func(*RelayInfo)
		accept bool
	}{
		{name: "default cache wire", wire: qianxingZeroWriteFixture, accept: true},
		{name: "cached read inclusive", wire: strings.Replace(qianxingZeroWriteFixture, `"cached_tokens":0`, `"cached_tokens":4096`, 1), accept: true},
		{name: "nonzero thirty minute write", wire: strings.Replace(qianxingZeroWriteFixture, `"ttl_30m_tokens":0`, `"ttl_30m_tokens":4096`, 1)},
		{name: "nonzero twelve hour write", wire: strings.Replace(qianxingZeroWriteFixture, `"ttl_12h_tokens":0`, `"ttl_12h_tokens":4096`, 1)},
		{name: "nonzero aggregate with zero details", wire: strings.Replace(qianxingZeroWriteFixture, `"cache_write_tokens":0`, `"cache_write_tokens":2`, 1)},
		{name: "nonzero aggregate without details", wire: `{"usage":{"input_tokens":5757,"output_tokens":5,"total_tokens":5762,"input_tokens_details":{"cache_write_tokens":2}}}`},
		{name: "missing bucket", wire: strings.Replace(qianxingZeroWriteFixture, `,"ttl_12h_tokens":0`, "", 1)},
		{name: "extra bucket", wire: strings.Replace(qianxingZeroWriteFixture, `"ttl_12h_tokens":0`, `"ttl_12h_tokens":0,"ttl_24h_tokens":0`, 1)},
		{name: "shadow bucket", wire: strings.Replace(qianxingZeroWriteFixture, `"ttl_12h_tokens":0`, `"ttl_12h_tokens":4096,"ttl_12h_tokens":0`, 1)},
		{name: "foreign origin", wire: qianxingZeroWriteFixture, mutate: func(i *RelayInfo) { i.ChannelBaseUrl = "https://fast.qianxing.pro.example.org" }},
		{name: "misbound channel", wire: qianxingZeroWriteFixture, mutate: func(i *RelayInfo) { i.ZTAPIPublicationSnapshot.AllowedChannelIDs = []int{2} }},
		{name: "unbound procurement", wire: qianxingZeroWriteFixture, mutate: func(i *RelayInfo) { i.ZTAPIPublicationSnapshot.QianxingCostSourceID = 0 }},
		{name: "unmapped physical model", wire: qianxingZeroWriteFixture, mutate: func(i *RelayInfo) { i.UpstreamModelName = "gpt-6.2-astra" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := multimodalReceiptInfo(101, "https://fast.qianxing.pro", "gpt-6.3-astra", "gpt-6.3-astra", types.RelayFormatOpenAIResponses)
			info.ChannelType = constant.ChannelTypeOpenAI
			info.ZTAPIPublicationSnapshot.PriceSourceID = 10
			info.ZTAPIPublicationSnapshot.QianxingCostSourceID = 11
			if tc.mutate != nil {
				tc.mutate(info)
			}
			usage := ObserveZTAPIOpenAIUsage(nil, info, []byte(tc.wire))
			result := ValidateZTAPIUsageDimensions(nil, info, usage)
			require.Equal(t, !tc.accept, result.Pending)
			if tc.accept {
				require.EqualValues(t, 5, usageDimension(t, result, "output_tokens").Quantity)
			} else if tc.name != "shadow bucket" {
				require.Contains(t, info.ZTAPIMetering.UsageIntegrityReasons, "usage_unsupported_cache_field")
			}
		})
	}
}

func TestZTAPIQianxingCodexChatZeroWritesAndPlaceholderAliases(t *testing.T) {
	const chatZeroWrite = `{"usage":{"prompt_tokens":29,"completion_tokens":125,"total_tokens":154,"prompt_tokens_details":{"cached_tokens":0,"cache_write_tokens":0,"cache_write_tokens_details":{"ttl_30m_tokens":0,"ttl_12h_tokens":0}},"completion_tokens_details":{"reasoning_tokens":20}}}`
	const chatZeroPlaceholders = `{"usage":{"claude_cache_creation_1_h_tokens":0,"claude_cache_creation_5_m_tokens":0,"completion_tokens":113,"completion_tokens_details":{"audio_tokens":0,"image_tokens":0,"reasoning_tokens":12,"text_tokens":0},"input_tokens":0,"output_tokens":0,"prompt_tokens":2058,"prompt_tokens_details":{"audio_tokens":0,"cached_tokens":0,"image_tokens":0,"text_tokens":0},"total_tokens":2171}}`

	for _, tc := range []struct {
		name       string
		wire       string
		mutate     func(*RelayInfo)
		wantInput  int64
		wantOutput int64
		wantReason string
	}{
		{name: "chat zero write details", wire: chatZeroWrite, wantInput: 29, wantOutput: 125},
		{name: "chat zero placeholders on completed turn", wire: chatZeroPlaceholders, wantInput: 2058, wantOutput: 113},
		{
			name:       "aborted zero completion defers to supplier statement",
			wire:       strings.Replace(strings.Replace(chatZeroPlaceholders, `"completion_tokens":113`, `"completion_tokens":0`, 1), `"total_tokens":2171`, `"total_tokens":2058`, 1),
			wantReason: "usage_alias_conflict",
		},
		{
			name:       "nonzero chat ttl_30m rejected",
			wire:       strings.Replace(chatZeroWrite, `"ttl_30m_tokens":0`, `"ttl_30m_tokens":64`, 1),
			wantReason: "usage_incomplete",
		},
		{
			name:       "nonzero chat cache_write rejected",
			wire:       strings.Replace(chatZeroWrite, `"cache_write_tokens":0`, `"cache_write_tokens":4`, 1),
			wantReason: "usage_incomplete",
		},
		{
			name:       "nonzero input alias mismatch rejected",
			wire:       strings.Replace(chatZeroPlaceholders, `"input_tokens":0`, `"input_tokens":19`, 1),
			wantReason: "usage_alias_conflict",
		},
		{
			name:       "nonzero output alias mismatch rejected",
			wire:       strings.Replace(chatZeroPlaceholders, `"output_tokens":0`, `"output_tokens":7`, 1),
			wantReason: "usage_alias_conflict",
		},
		{
			name:       "case variant alias rejected",
			wire:       strings.Replace(chatZeroPlaceholders, `"input_tokens":0`, `"input_tokens":0,"INPUT_TOKENS":0`, 1),
			wantReason: "usage_alias_conflict",
		},
		{
			name:       "total mismatch rejected",
			wire:       strings.Replace(chatZeroPlaceholders, `"total_tokens":2171`, `"total_tokens":2172`, 1),
			wantReason: "usage_alias_conflict",
		},
		{
			name:       "foreign origin rejected",
			wire:       chatZeroWrite,
			mutate:     func(i *RelayInfo) { i.ChannelBaseUrl = "https://api.example.org" },
			wantReason: "usage_incomplete",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := multimodalReceiptInfo(13, "https://fast.qianxing.pro", "gpt-6.3-astra", "gpt-6.3-astra", types.RelayFormatOpenAI)
			info.ChannelType = constant.ChannelTypeOpenAI
			info.ZTAPIPublicationSnapshot.PriceSourceID = 1935
			info.ZTAPIPublicationSnapshot.QianxingCostSourceID = 1983
			if tc.mutate != nil {
				tc.mutate(info)
			}
			usage := ObserveZTAPIOpenAIChatUsage(nil, info, []byte(tc.wire), nil)
			result := ValidateZTAPIUsageDimensions(nil, info, usage)
			if tc.wantReason != "" {
				require.Nil(t, usage)
				require.True(t, result.Pending)
				require.Contains(t, info.ZTAPIMetering.UsageIntegrityReasons, tc.wantReason)
				return
			}
			require.NotNil(t, usage)
			require.False(t, result.Pending)
			require.EqualValues(t, tc.wantInput, usageDimension(t, result, "input_tokens").Quantity)
			require.EqualValues(t, tc.wantOutput, usageDimension(t, result, "output_tokens").Quantity)
		})
	}
}
