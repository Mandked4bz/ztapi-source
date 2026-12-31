package helper

import (
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
)

// The verified Luna supplier needs Responses for function tools plus reasoning.
// Preserve both controls on the same frozen model/channel instead of dropping one.
func ZTAPIManagedToolsRequireResponses(info *relaycommon.RelayInfo, hasTools bool) bool {
	return hasTools && info != nil && info.ChannelMeta != nil && info.ApiType == constant.APITypeOpenAI &&
		info.ZTAPIPublicationSnapshot != nil && info.ZTAPIPublicationSnapshot.SourceModel == "gpt-5.6-luna"
}

// Qianxing #13 Codex publications are verified on native /v1/responses;
// Qianxing's /v1/chat/completions shim ignores GPT-5/6 max_completion_tokens
// caps and emits unpopulated dto.Usage aliases. Bridge managed Chat/Messages
// entries onto the pinned /v1/responses contract.
func ZTAPIManagedQianxingCodexRequiresResponses(info *relaycommon.RelayInfo) bool {
	if info == nil || info.ChannelMeta == nil || info.ApiType != constant.APITypeOpenAI ||
		info.ChannelType != constant.ChannelTypeOpenAI || info.ZTAPIPublicationSnapshot == nil {
		return false
	}
	s := info.ZTAPIPublicationSnapshot
	return s.Modality == model.ZTAPIModalityText &&
		types.IsZTAPIQianxingCodexModel(s.SourceModel) &&
		model.ValidateZTAPIQianxingFrozenRoute(s.PublicName, s.SourceModel, info.UpstreamModelName,
			info.ChannelBaseUrl, info.ChannelId, s.AllowedChannelIDs, s.PriceSourceID, s.QianxingCostSourceID)
}
