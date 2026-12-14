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
		if err != nil || info.ZTAPIPublicationSnapshot == nil {
			return
		}
		if s := info.ZTAPIPublicationSnapshot; s.QianxingCostSourceID != 0 {
			if !model.ValidateZTAPIQianxingFrozenRoute(s.PublicName, s.SourceModel, info.UpstreamModelName,
				info.ChannelBaseUrl, info.ChannelId, s.AllowedChannelIDs, s.PriceSourceID, s.QianxingCostSourceID) {
				err = errors.New("qianxing_frozen_route_mismatch")
			}
			return
		}
		if types.IsZTAPIXcloud20261128Policy(info.ZTAPIPublicationSnapshot.PricePolicy) {
			allowed := info.ZTAPIPublicationSnapshot.AllowedChannelIDs
			if len(allowed) != 1 || allowed[0] != info.ChannelId {
				err = errors.New("xcloud_frozen_singleton_route_mismatch")
				return
			}
			err = model.ValidateZTAPIXcloudRoute20261128(info.ZTAPIPublicationSnapshot.SourceModel,
				info.ChannelId, info.ChannelBaseUrl, info.UpstreamModelName)
			return
		}
		if info.ZTAPIPublicationSnapshot.PricePolicy == types.ZTAPIYunxinBTierPolicy20261210 {
			allowed := info.ZTAPIPublicationSnapshot.AllowedChannelIDs
			if len(allowed) != 1 && info.ZTAPIPublicationSnapshot.XcloudCostSourceID <= 0 {
				err = errors.New("yunxin_b_tier_singleton_route_mismatch")
				return
			}
			err = model.ValidateZTAPIYunxinBTierPublicationRoute20261211(info.ZTAPIPublicationSnapshot.SourceModel, allowed,
				info.ChannelId, info.ChannelBaseUrl, info.UpstreamModelName)
			return
		}
		if info.ZTAPIPublicationSnapshot.SourceModel == model.ZTAPIGLM53FlashSource {
			err = model.ValidateZTAPIEnterpriseGLM53FlashRoute(info.ChannelId, info.ChannelBaseUrl, info.UpstreamModelName)
			return
		}
		switch info.ZTAPIPublicationSnapshot.PricePolicy {
		case string(model.ZTAPIPricePolicySupplierAdmission20261019):
			err = model.ValidateZTAPISupplierAdmissionRouteWithXcloud20261029(info.ZTAPIPublicationSnapshot.SourceModel,
				info.ChannelId, info.ChannelBaseUrl, info.UpstreamModelName)
		case string(model.ZTAPIPricePolicyXcloudGLM53):
			err = model.ValidateZTAPIXcloudGLM53Route(info.ZTAPIPublicationSnapshot.SourceModel,
				info.ChannelId, info.ChannelBaseUrl, info.UpstreamModelName)
		case string(model.ZTAPIPricePolicyXcloud20261114):
			err = model.ValidateZTAPIXcloudRoute20261114(info.ZTAPIPublicationSnapshot.SourceModel,
				info.ChannelId, info.ChannelBaseUrl, info.UpstreamModelName)
		case string(model.ZTAPIPricePolicyYunxinFullCostGuard20261210):
			allowed := info.ZTAPIPublicationSnapshot.AllowedChannelIDs
			if len(allowed) != 1 || allowed[0] != info.ChannelId {
				err = errors.New("yunxin_guard_singleton_route_mismatch")
				return
			}
			err = model.ValidateZTAPIYunxinFullCostGuardRoute20261210(info.ZTAPIPublicationSnapshot.SourceModel,
				info.ChannelId, info.ChannelBaseUrl, info.UpstreamModelName)
		case string(model.ZTAPIPricePolicyReduction20261107), string(model.ZTAPIPricePolicyReferralFloor20261107):
			if info.ZTAPIPublicationSnapshot.SourceModel == "claude-fable-5" {
				err = model.ValidateZTAPIFablePublishedRoute(info.ChannelId, info.ChannelBaseUrl, info.UpstreamModelName, info.ZTAPIPublicationSnapshot.AllowedChannelIDs)
			}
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
