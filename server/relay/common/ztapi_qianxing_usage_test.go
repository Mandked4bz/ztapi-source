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
