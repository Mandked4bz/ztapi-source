package helper

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestZTAPIReasoningAcceptanceLunaToolTransportIsScoped(t *testing.T) {
	info := &relaycommon.RelayInfo{ChannelMeta: &relaycommon.ChannelMeta{ApiType: constant.APITypeOpenAI}, ZTAPIPublicationSnapshot: &relaycommon.ZTAPIPublicationSnapshot{SourceModel: "gpt-5.6-luna"}}
	require.True(t, ZTAPIManagedToolsRequireResponses(info, true))
	require.False(t, ZTAPIManagedToolsRequireResponses(info, false))
	require.False(t, ZTAPIManagedToolsRequireResponses(nil, true))
	require.False(t, ZTAPIManagedToolsRequireResponses(&relaycommon.RelayInfo{}, true))
	for _, source := range []string{"gpt-6.1-sol", "glm-5", "kimi-k2.6", "claude-opus-5", "gpt-5.6-luna-other"} {
		info.ZTAPIPublicationSnapshot.SourceModel = source
		require.False(t, ZTAPIManagedToolsRequireResponses(info, true), source)
	}
}

func TestZTAPIManagedQianxingCodexRequiresResponsesAndStripsSampling(t *testing.T) {
	makeInfo := func(source string) *relaycommon.RelayInfo {
		return &relaycommon.RelayInfo{
			ChannelMeta: &relaycommon.ChannelMeta{
				ChannelId:         13,
				ChannelType:       constant.ChannelTypeOpenAI,
				ApiType:           constant.APITypeOpenAI,
				ChannelBaseUrl:    "https://fast.qianxing.pro",
				UpstreamModelName: source,
			},
			ZTAPIPublicationSnapshot: &relaycommon.ZTAPIPublicationSnapshot{
				PublicName:           "zt-" + source,
				SourceModel:          source,
				Modality:             model.ZTAPIModalityText,
				AllowedChannelIDs:    []int{13},
				PriceSourceID:        1935,
				QianxingCostSourceID: 1983,
			},
		}
	}
	for _, source := range []string{
		"gpt-5.6-sol", "gpt-5.6-terra", "gpt-6-astra", "gpt-6-sol",
		"gpt-6.1-sol", "gpt-6.2-astra", "gpt-6.2-sol", "gpt-6.3-astra",
	} {
		info := makeInfo(source)
		require.True(t, ZTAPIManagedQianxingCodexRequiresResponses(info), source)
		out, err := ValidateAndNormalizeZTAPIReasoningJSON(info, []byte(`{"model":"`+source+`","max_output_tokens":100,"temperature":0.7,"top_p":0.9}`), types.RelayFormatOpenAIResponses)
		require.NoError(t, err)
		require.EqualValues(t, ZTAPIReasoningOutputFloor, gjson.GetBytes(out, "max_output_tokens").Int())
		require.False(t, gjson.GetBytes(out, "temperature").Exists())
		require.False(t, gjson.GetBytes(out, "top_p").Exists())
	}

	for name, mutate := range map[string]func(*relaycommon.RelayInfo){
		"foreign_host": func(i *relaycommon.RelayInfo) { i.ChannelBaseUrl = "https://fast.qianxing.pro.example.org" },
		"non_codex_model": func(i *relaycommon.RelayInfo) {
			i.ZTAPIPublicationSnapshot.SourceModel = "claude-opus-5-6"
			i.ZTAPIPublicationSnapshot.PublicName = "zt-claude-opus-5.6"
			i.UpstreamModelName = "claude-opus-5-6"
		},
		"yunxin_luna": func(i *relaycommon.RelayInfo) {
			i.ZTAPIPublicationSnapshot.SourceModel = "gpt-5.6-luna"
			i.ZTAPIPublicationSnapshot.PublicName = "zt-gpt-5.6-luna"
			i.UpstreamModelName = "gpt-5.6-luna"
		},
		"missing_cost_bind": func(i *relaycommon.RelayInfo) { i.ZTAPIPublicationSnapshot.QianxingCostSourceID = 0 },
		"wrong_channel":     func(i *relaycommon.RelayInfo) { i.ZTAPIPublicationSnapshot.AllowedChannelIDs = []int{2} },
		"wrong_modality":    func(i *relaycommon.RelayInfo) { i.ZTAPIPublicationSnapshot.Modality = "image" },
	} {
		t.Run(name, func(t *testing.T) {
			info := makeInfo("gpt-6.3-astra")
			mutate(info)
			require.False(t, ZTAPIManagedQianxingCodexRequiresResponses(info))
		})
	}
}
