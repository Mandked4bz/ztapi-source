package helper

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

func ModelMappedHelper(c *gin.Context, info *common.RelayInfo, request dto.Request) (err error) {
	defer func() {
		if err == nil && info.ZTAPIPublicationSnapshot != nil {
			err = ValidateZTAPIMappedPriceRoute(info.ZTAPIPublicationSnapshot, info.ChannelId, info.ChannelBaseUrl, info.UpstreamModelName)
		}
	}()
	if info.ChannelMeta == nil {
		info.ChannelMeta = &common.ChannelMeta{}
	}

	isResponsesCompact := info.RelayMode == relayconstant.RelayModeResponsesCompact
	originModelName := info.OriginModelName
	mappingModelName := originModelName
	if isResponsesCompact && strings.HasSuffix(originModelName, ratio_setting.CompactModelSuffix) {
		mappingModelName = strings.TrimSuffix(originModelName, ratio_setting.CompactModelSuffix)
	}

	// map model name
	modelMapping := c.GetString("model_mapping")
	if modelMapping != "" && modelMapping != "{}" {
		modelMap := make(map[string]string)
		err := json.Unmarshal([]byte(modelMapping), &modelMap)
		if err != nil {
			return fmt.Errorf("unmarshal_model_mapping_failed")
		}

		// 支持链式模型重定向，最终使用链尾的模型
		currentModel := mappingModelName
		visitedModels := map[string]bool{
			currentModel: true,
		}
		for {
			if mappedModel, exists := modelMap[currentModel]; exists && mappedModel != "" {
				// 模型重定向循环检测，避免无限循环
				if visitedModels[mappedModel] {
					if mappedModel == currentModel {
						if currentModel == info.OriginModelName {
							info.IsModelMapped = false
							return nil
						} else {
							info.IsModelMapped = true
							break
						}
					}
					return errors.New("model_mapping_contains_cycle")
				}
				visitedModels[mappedModel] = true
				currentModel = mappedModel
				info.IsModelMapped = true
			} else {
				break
			}
		}
		if info.IsModelMapped {
			info.UpstreamModelName = currentModel
		}
	}

	if isResponsesCompact {
		finalUpstreamModelName := mappingModelName
		if info.IsModelMapped && info.UpstreamModelName != "" {
			finalUpstreamModelName = info.UpstreamModelName
		}
		info.UpstreamModelName = finalUpstreamModelName
		info.OriginModelName = ratio_setting.WithCompactModelSuffix(finalUpstreamModelName)
	}
	if request != nil {
		request.SetModelName(info.UpstreamModelName)
	}
	return nil
}

// Check the frozen supplier tariff against the physical route. Workbench also
// uses this before listing or reserving, rather than discovering a tariff/route
// mismatch after a hold is already on the wallet.
func ValidateZTAPIMappedPriceRoute(snapshot *common.ZTAPIPublicationSnapshot, channelID int, origin, upstream string) error {
	if snapshot.QianxingCostSourceID != 0 || strings.TrimRight(origin, "/") == "https://fast.qianxing.pro" {
		if !model.ValidateZTAPIQianxingFrozenRoute(snapshot.PublicName, snapshot.SourceModel, upstream, origin,
			channelID, snapshot.AllowedChannelIDs, snapshot.PriceSourceID, snapshot.QianxingCostSourceID) {
			return errors.New("qianxing_frozen_cost_route_mismatch")
		}
		return nil
	}
	if types.IsZTAPIXcloud20261128Policy(snapshot.PricePolicy) {
		if allowed := snapshot.AllowedChannelIDs; len(allowed) != 1 || allowed[0] != channelID {
			return errors.New("xcloud_frozen_singleton_route_mismatch")
		}
		return model.ValidateZTAPIXcloudRoute20261128(snapshot.SourceModel, channelID, origin, upstream)
	}
	if snapshot.PricePolicy == types.ZTAPIYunxinBTierPolicy20261210 {
		if channelID != 2 && snapshot.XcloudCostSourceID <= 0 {
			return errors.New("yunxin_b_tier_alternate_quote_missing")
		}
		return model.ValidateZTAPIYunxinBTierPublicationRoute20261211(snapshot.SourceModel, snapshot.AllowedChannelIDs, channelID, origin, upstream)
	}
	if snapshot.SourceModel == model.ZTAPIGLM53FlashSource {
		return model.ValidateZTAPIEnterpriseGLM53FlashRoute(channelID, origin, upstream)
	}
	switch snapshot.PricePolicy {
	case string(model.ZTAPIPricePolicySupplierAdmission20261019):
		return model.ValidateZTAPISupplierAdmissionRouteWithXcloud20261029(snapshot.SourceModel, channelID, origin, upstream)
	case string(model.ZTAPIPricePolicyXcloudGLM53):
		return model.ValidateZTAPIXcloudGLM53Route(snapshot.SourceModel, channelID, origin, upstream)
	case string(model.ZTAPIPricePolicyXcloud20261114):
		return model.ValidateZTAPIXcloudRoute20261114(snapshot.SourceModel, channelID, origin, upstream)
	case string(model.ZTAPIPricePolicyYunxinFullCostGuard20261210):
		if allowed := snapshot.AllowedChannelIDs; len(allowed) != 1 || allowed[0] != channelID {
			return errors.New("yunxin_guard_singleton_route_mismatch")
		}
		return model.ValidateZTAPIYunxinFullCostGuardRoute20261210(snapshot.SourceModel, channelID, origin, upstream)
	case string(model.ZTAPIPricePolicyReduction20261107), string(model.ZTAPIPricePolicyReferralFloor20261107):
		if snapshot.SourceModel == "claude-fable-5" {
			return model.ValidateZTAPIFablePublishedRoute(channelID, origin, upstream, snapshot.AllowedChannelIDs)
		}
	}
	return nil
}
