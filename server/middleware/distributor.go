package middleware

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

type ModelRequest struct {
	Model string `json:"model"`
	Group string `json:"group,omitempty"`
}

func ztapiSnapshotGroupAllowed(groups []string, group string) bool {
	group = strings.TrimSpace(group)
	if group == "" || group == "auto" {
		return true
	}
	return slices.Contains(groups, "all") || slices.Contains(groups, group)
}

func loadZTAPIPublicationSnapshot(publicName, sourceModel, group string) (*relaycommon.ZTAPIPublicationSnapshot, error) {
	return loadZTAPIPublicationSnapshotForPin(publicName, sourceModel, group, workbenchPublicationPin{})
}

type workbenchPublicationPin struct {
	model      string
	version    uint64
	snapshotID int64
	channel    int
}

const workbenchPublicationPinKey = "ztapi_workbench_publication_pin"
const workbenchBoundSnapshotKey = "ztapi_workbench_bound_snapshot"

func PinZTAPIWorkbenchPublication(c *gin.Context, model string, version uint64, snapshotID int64, channel int) {
	c.Set(workbenchPublicationPinKey, workbenchPublicationPin{model, version, snapshotID, channel})
	common.SetContextKey(c, constant.ContextKeyTokenSpecificChannelId, strconv.Itoa(channel))
}

func workbenchPin(c *gin.Context) workbenchPublicationPin {
	raw, _ := c.Get(workbenchPublicationPinKey)
	pin, _ := raw.(workbenchPublicationPin)
	return pin
}

// BindZTAPIWorkbenchSnapshot is used after the Workbench router has verified
// the active route. Its price can be from the already-owned immutable hold.
func BindZTAPIWorkbenchSnapshot(c *gin.Context, snapshot *relaycommon.ZTAPIPublicationSnapshot) {
	c.Set(workbenchBoundSnapshotKey, snapshot.Clone())
}

func boundWorkbenchSnapshot(c *gin.Context) *relaycommon.ZTAPIPublicationSnapshot {
	value, _ := c.Get(workbenchBoundSnapshotKey)
	snapshot, _ := value.(*relaycommon.ZTAPIPublicationSnapshot)
	return snapshot.Clone()
}

func loadZTAPIPublicationSnapshotForPin(publicName, sourceModel, group string, pin workbenchPublicationPin) (*relaycommon.ZTAPIPublicationSnapshot, error) {
	publication, err := model.GetZTAPIRuntimePublication(publicName)
	if err != nil {
		return nil, err
	}
	if publication.SourceModel != sourceModel {
		return nil, errors.New("ZTAPI publication changed during authorization")
	}
	return snapshotZTAPIPublicationForPin(publication, publicName, group, pin)
}

func snapshotZTAPIPublicationForPin(publication *model.ZTAPIRuntimePublication, publicName, group string, pin workbenchPublicationPin) (*relaycommon.ZTAPIPublicationSnapshot, error) {
	if !ztapiSnapshotGroupAllowed(publication.Groups, group) {
		return nil, model.ErrZTAPIModelGroupForbidden
	}
	if pin.model != "" {
		if pin.model != publicName || publication.Version != pin.version || publication.SnapshotID != pin.snapshotID ||
			!slices.Contains(publication.AllowedChannelIDs, pin.channel) {
			return nil, errors.New("workbench publication pin changed")
		}
		publication.AllowedChannelIDs = []int{pin.channel}
	}
	return ztapiPublicationSnapshotFromRuntime(*publication, group), nil
}

func LoadZTAPIWorkbenchPublication(c *gin.Context, public string) (*relaycommon.ZTAPIPublicationSnapshot, error) {
	group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	if group == "" || group == "auto" {
		return nil, model.ErrZTAPIModelGroupForbidden
	}
	if err := model.CheckZTAPIHealthModelAvailable(public); err != nil {
		return nil, err
	}
	if bound := boundWorkbenchSnapshot(c); bound != nil {
		if bound.PublicName != public || bound.AuthorizedGroup != group {
			return nil, model.ErrZTAPIModelNotPublic
		}
		return bound, nil
	}
	publication, err := model.GetZTAPIRuntimePublication(public)
	if err != nil {
		return nil, err
	}
	if publication.PublicName != public {
		return nil, model.ErrZTAPIModelNotPublic
	}
	return snapshotZTAPIPublicationForPin(publication, public, group, workbenchPin(c))
}

func LoadZTAPIWorkbenchPublicationFromRuntime(c *gin.Context, public string, publication model.ZTAPIRuntimePublication) (*relaycommon.ZTAPIPublicationSnapshot, error) {
	group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	if group == "" || group == "auto" {
		return nil, model.ErrZTAPIModelGroupForbidden
	}
	if err := model.CheckZTAPIWorkbenchCatalogHealth(c.Request.Context(), public); err != nil {
		return nil, err
	}
	if publication.PublicName != public {
		return nil, model.ErrZTAPIModelNotPublic
	}
	cloned := publication
	cloned.AllowedChannelIDs = append([]int(nil), publication.AllowedChannelIDs...)
	cloned.Groups = append([]string(nil), publication.Groups...)
	return snapshotZTAPIPublicationForPin(&cloned, public, group, workbenchPin(c))
}

func ztapiPublicationSnapshotFromRuntime(publication model.ZTAPIRuntimePublication, group string) *relaycommon.ZTAPIPublicationSnapshot {
	var guardID int64
	if publication.PricePolicy == string(model.ZTAPIPricePolicyTokenQuotaGuardV1) {
		guardID = publication.SnapshotID
	}
	return (&relaycommon.ZTAPIPublicationSnapshot{
		GuardSnapshotID:             guardID,
		PricePolicy:                 publication.PricePolicy,
		PublicationID:               publication.ModelConfigID,
		Version:                     publication.Version,
		PublicName:                  publication.PublicName,
		SourceModel:                 publication.SourceModel,
		Modality:                    publication.Modality,
		PriceSourceID:               publication.PriceSourceID,
		QianxingCostSourceID:        publication.QianxingCostSourceID,
		XcloudCostSourceID:          publication.XcloudCostSourceID,
		PriceSourceVersion:          publication.PriceSourceVersion,
		SaleMultiplier:              publication.SaleMultiplier,
		BillingDimensions:           publication.BillingDimensions,
		SaleUSD:                     publication.SaleUSD,
		TokenPriceRulesJSON:         publication.TokenPriceRulesJSON,
		MediaPriceContractJSON:      publication.MediaPriceContractJSON,
		ImageSaleContractJSON:       publication.ImageSaleContractJSON,
		AllowedGroups:               publication.Groups,
		AllowedChannelIDs:           append([]int(nil), publication.AllowedChannelIDs...),
		VisionInlineInputChannelIDs: publication.VisionInlineInputChannelIDs(),
		AuthorizedGroup:             group,
		InputPricePerMillion:        publication.InputPricePerMillion,
		OutputPricePerMillion:       publication.OutputPricePerMillion,
		CacheReadRatio:              publication.CacheReadRatio,
		CacheCreationRatio:          publication.CacheCreationRatio,
		CacheCreation5mRatio:        publication.CacheCreation5mRatio,
		CacheCreation1hRatio:        publication.CacheCreation1hRatio,
		ImageRatio:                  publication.ImageRatio,
		AudioRatio:                  publication.AudioRatio,
		AudioCompletionRatio:        publication.AudioCompletionRatio,
		ImageProtocolContract:       publication.ImageProtocolContract,
		VideoProtocolContract:       publication.VideoProtocolContract,
	}).Clone()
}

func enforceTokenModelAccess(c *gin.Context, requestedModel string) bool {
	return enforceTokenModelAccessForPublication(c, requestedModel, false)
}

func enforceTokenModelAccessForPublication(c *gin.Context, requestedModel string, verifiedWorkbenchHold bool) bool {
	if !common.GetContextKeyBool(c, constant.ContextKeyTokenModelLimitEnabled) {
		return true
	}
	publicMatchingModel := strings.TrimSpace(requestedModel)
	if publicMatchingModel == "" {
		abortWithOpenAiMessage(c, http.StatusBadRequest, i18n.T(c, i18n.MsgDistributorModelNameRequired))
		return false
	}

	if !verifiedWorkbenchHold {
		if _, publicAlias := model.ResolveZTAPIPublicAlias(requestedModel); !publicAlias {
			abortWithOpenAiMessage(c, http.StatusForbidden, i18n.T(c, i18n.MsgDistributorTokenModelForbidden, map[string]any{"Model": requestedModel}))
			return false
		}
	}

	value, exists := common.GetContextKey(c, constant.ContextKeyTokenModelLimit)
	if !exists {
		abortWithOpenAiMessage(c, http.StatusForbidden, i18n.T(c, i18n.MsgDistributorTokenNoModelAccess))
		return false
	}
	tokenModelLimit, ok := value.(map[string]bool)
	if !ok {
		tokenModelLimit = map[string]bool{}
	}
	_, publicAllowed := tokenModelLimit[publicMatchingModel]
	if !publicAllowed {
		abortWithOpenAiMessage(c, http.StatusForbidden, i18n.T(c, i18n.MsgDistributorTokenModelForbidden, map[string]any{"Model": requestedModel}))
		return false
	}
	return true
}

func Distribute() func(c *gin.Context) {
	return func(c *gin.Context) {
		var channel *model.Channel
		channelId, ok := common.GetContextKey(c, constant.ContextKeyTokenSpecificChannelId)
		modelRequest, shouldSelectChannel, err := getModelRequest(c)
		if err != nil {
			abortWithOpenAiMessage(c, http.StatusBadRequest, i18n.T(c, i18n.MsgDistributorInvalidRequest, map[string]any{"Error": err.Error()}))
			return
		}
		requestedModel := modelRequest.Model
		identityRequestedModel := requestedModel
		if strings.HasSuffix(requestedModel, ratio_setting.CompactModelSuffix) {
			baseModel := strings.TrimSuffix(requestedModel, ratio_setting.CompactModelSuffix)
			if _, found, resolveErr := model.ResolveZTAPICanonicalPublicName(baseModel); resolveErr == nil && found {
				identityRequestedModel = baseModel
			}
		}
		// Durable circuit state takes precedence over the publication cache and
		// token errors for both public and official aliases.
		if identityRequestedModel != "" {
			if healthErr := model.CheckZTAPIHealthModelAvailable(identityRequestedModel); healthErr != nil {
				logZTAPIPublicationLookupFailure(c, identityRequestedModel, healthErr)
				err := relaycommon.ZTAPIHealthAdmissionError(c.Request.Context(), healthErr, errors.Is(healthErr, model.ErrZTAPIHealthCircuitOpen))
				abortWithOpenAiMessage(c, err.StatusCode, err.Error(), err.GetErrorCode())
				return
			}
		}
		selectionRequestedModel := requestedModel
		canonicalRequestedModel := requestedModel
		var publicationGroups []string
		var publicationSnapshot *relaycommon.ZTAPIPublicationSnapshot
		usingGroup := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
		if bound := boundWorkbenchSnapshot(c); bound != nil {
			// Workbench already verified the active route. Do not re-resolve a
			// mutable price during distribution or acquire another channel.
			if requestedModel != bound.PublicName || usingGroup != bound.AuthorizedGroup ||
				len(bound.AllowedChannelIDs) != 1 || bound.AllowedChannelIDs[0] != workbenchPin(c).channel || bound.SourceModel == "" {
				abortWithOpenAiMessage(c, http.StatusForbidden, "workbench publication binding mismatch")
				return
			}
			// A verified hold may name a publication removed from the current
			// directory by rollback. The token must still authorize its exact name.
			if !enforceTokenModelAccessForPublication(c, bound.PublicName, true) {
				return
			}
			canonicalRequestedModel, selectionRequestedModel = bound.PublicName, bound.SourceModel
			publicationGroups, publicationSnapshot = bound.AllowedGroups, bound
			relaycommon.SetZTAPIPublicationSnapshot(c, bound)
		} else if identityRequestedModel != "" {
			canonical, _, canonicalErr := model.ResolveZTAPICanonicalPublicName(identityRequestedModel)
			if canonicalErr != nil {
				logZTAPIPublicationLookupFailure(c, identityRequestedModel, canonicalErr)
				abortWithOpenAiMessage(c, http.StatusServiceUnavailable, "模型发布状态暂时不可用", types.ErrorCodeModelNotFound)
				return
			}
			canonicalRequestedModel = canonical
			if !enforceTokenModelAccess(c, canonicalRequestedModel) {
				return
			}
			identity, resolveErr := model.ResolveZTAPIRequestIdentity(identityRequestedModel, usingGroup)
			if errors.Is(resolveErr, model.ErrZTAPIModelGroupForbidden) {
				abortWithOpenAiMessage(c, http.StatusForbidden, "该模型未向当前用户组开放")
				return
			}
			if errors.Is(resolveErr, model.ErrZTAPIModelNotPublic) {
				abortWithOpenAiMessage(c, http.StatusNotFound, "模型未发布或不可用", types.ErrorCodeModelNotFound)
				return
			}
			if resolveErr != nil {
				logZTAPIPublicationLookupFailure(c, identityRequestedModel, resolveErr)
				healthErr := relaycommon.ZTAPIHealthAdmissionError(c.Request.Context(), resolveErr, errors.Is(resolveErr, model.ErrZTAPIHealthCircuitOpen))
				abortWithOpenAiMessage(c, healthErr.StatusCode, healthErr.Error(), healthErr.GetErrorCode())
				return
			}
			canonicalRequestedModel = identity.PublicName
			selectionRequestedModel = identity.SourceModel
			// Every admitted ZTAPI model needs a pinned publication; a failed
			// second lookup must not turn into an ungoverned channel selection.
			publicationSnapshot, resolveErr = loadZTAPIPublicationSnapshotForPin(canonicalRequestedModel, identity.SourceModel, usingGroup, workbenchPin(c))
			if errors.Is(resolveErr, model.ErrZTAPIModelGroupForbidden) {
				abortWithOpenAiMessage(c, http.StatusForbidden, "model is not available to the current user group")
				return
			}
			if resolveErr != nil {
				logZTAPIPublicationLookupFailure(c, identityRequestedModel, resolveErr)
				abortWithOpenAiMessage(c, http.StatusServiceUnavailable, "model publication changed during authorization", types.ErrorCodeModelNotFound)
				return
			}
			publicationGroups = publicationSnapshot.AllowedGroups
			if usingGroup == "auto" && len(publicationGroups) > 0 {
				userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
				for _, candidate := range service.GetUserAutoGroup(userGroup) {
					if slices.Contains(publicationGroups, "all") || slices.Contains(publicationGroups, candidate) {
						usingGroup = candidate
						common.SetContextKey(c, constant.ContextKeyUsingGroup, candidate)
						common.SetContextKey(c, constant.ContextKeyAutoGroup, candidate)
						break
					}
				}
				if usingGroup == "auto" {
					abortWithOpenAiMessage(c, http.StatusForbidden, "该模型未向当前用户的自动分组开放")
					return
				}
			}
			if publicationSnapshot != nil {
				publicationSnapshot.AuthorizedGroup = usingGroup
				relaycommon.SetZTAPIPublicationSnapshot(c, publicationSnapshot)
			}
		}
		matchingModel := ratio_setting.FormatMatchingModelName(selectionRequestedModel)
		selectionModel := matchingModel
		if selectionModel == "" {
			selectionModel = requestedModel
		}
		if ok {
			id, err := strconv.Atoi(channelId.(string))
			if err != nil {
				abortWithOpenAiMessage(c, http.StatusBadRequest, i18n.T(c, i18n.MsgDistributorInvalidChannelId))
				return
			}
			channel, err = model.GetChannelById(id, true)
			if err != nil {
				abortWithOpenAiMessage(c, http.StatusBadRequest, i18n.T(c, i18n.MsgDistributorInvalidChannelId))
				return
			}
			if channel.Status != common.ChannelStatusEnabled {
				abortWithOpenAiMessage(c, http.StatusForbidden, i18n.T(c, i18n.MsgDistributorChannelDisabled))
				return
			}
			if publicationSnapshot != nil && !slices.Contains(publicationSnapshot.AllowedChannelIDs, channel.Id) {
				abortWithOpenAiMessage(c, http.StatusForbidden, "specific channel is not authorized for this published model")
				return
			}
			if publicationSnapshot != nil && !model.IsChannelEnabledForGroupModel(usingGroup, selectionModel, channel.Id) {
				abortWithOpenAiMessage(c, http.StatusForbidden, "specific channel is not authorized for the current model group")
				return
			}
		} else {
			// Select a channel for the user. Token model access was checked against
			// the requested public name before publication resolution.

			if shouldSelectChannel {
				if modelRequest.Model == "" {
					abortWithOpenAiMessage(c, http.StatusBadRequest, i18n.T(c, i18n.MsgDistributorModelNameRequired))
					return
				}
				var selectGroup string
				usingGroup = common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
				// check path is /pg/chat/completions
				if strings.HasPrefix(c.Request.URL.Path, "/pg/chat/completions") {
					playgroundRequest := &dto.PlayGroundRequest{}
					err = common.UnmarshalBodyReusable(c, playgroundRequest)
					if err != nil {
						abortWithOpenAiMessage(c, http.StatusBadRequest, i18n.T(c, i18n.MsgDistributorInvalidPlayground, map[string]any{"Error": err.Error()}))
						return
					}
					if playgroundRequest.Group != "" {
						if !service.GroupInUserUsableGroups(usingGroup, playgroundRequest.Group) && playgroundRequest.Group != usingGroup {
							abortWithOpenAiMessage(c, http.StatusForbidden, i18n.T(c, i18n.MsgDistributorGroupAccessDenied))
							return
						}
						usingGroup = playgroundRequest.Group
						common.SetContextKey(c, constant.ContextKeyUsingGroup, usingGroup)
					}
				}

				if preferredChannelID, found := service.GetPreferredChannelByAffinity(c, selectionModel, usingGroup); found {
					affinityUsable := false
					preferred, err := model.CacheGetChannel(preferredChannelID)
					if err == nil && preferred != nil && preferred.Status == common.ChannelStatusEnabled &&
						(publicationSnapshot == nil || slices.Contains(publicationSnapshot.AllowedChannelIDs, preferred.Id)) {
						if usingGroup == "auto" {
							userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
							autoGroups := service.GetUserAutoGroup(userGroup)
							for _, g := range autoGroups {
								if model.IsChannelEnabledForGroupModel(g, selectionModel, preferred.Id) {
									selectGroup = g
									common.SetContextKey(c, constant.ContextKeyAutoGroup, g)
									channel = preferred
									affinityUsable = true
									service.MarkChannelAffinityUsed(c, g, preferred.Id)
									break
								}
							}
						} else if model.IsChannelEnabledForGroupModel(usingGroup, selectionModel, preferred.Id) {
							channel = preferred
							selectGroup = usingGroup
							affinityUsable = true
							service.MarkChannelAffinityUsed(c, usingGroup, preferred.Id)
						}
					}
					if !affinityUsable && !service.ShouldKeepChannelAffinityOnChannelDisabled() {
						service.ClearCurrentChannelAffinityCache(c)
					}
				}

				if channel == nil {
					channel, selectGroup, err = service.CacheGetRandomSatisfiedChannel(&service.RetryParam{
						Ctx:           c,
						ModelName:     selectionModel,
						TokenGroup:    usingGroup,
						AllowedGroups: publicationGroups,
						AllowedChannelIDs: func() []int {
							if publicationSnapshot == nil {
								return nil
							}
							return publicationSnapshot.AllowedChannelIDs
						}(),
						Retry: common.GetPointer(0),
					})
					if err != nil {
						showGroup := usingGroup
						if usingGroup == "auto" {
							showGroup = fmt.Sprintf("auto(%s)", selectGroup)
						}
						message := i18n.T(c, i18n.MsgDistributorGetChannelFailed, map[string]any{"Group": showGroup, "Model": modelRequest.Model, "Error": err.Error()})
						// 如果错误，但是渠道不为空，说明是数据库一致性问题
						//if channel != nil {
						//	common.SysError(fmt.Sprintf("渠道不存在：%d", channel.Id))
						//	message = "数据库一致性已被破坏，请联系管理员"
						//}
						abortWithOpenAiMessage(c, http.StatusServiceUnavailable, message, types.ErrorCodeModelNotFound)
						return
					}
					if channel == nil {
						abortWithOpenAiMessage(c, http.StatusServiceUnavailable, i18n.T(c, i18n.MsgDistributorNoAvailableChannel, map[string]any{"Group": usingGroup, "Model": modelRequest.Model}), types.ErrorCodeModelNotFound)
						return
					}
				}
			}
		}
		common.SetContextKey(c, constant.ContextKeyRequestStartTime, time.Now())
		common.SetContextKey(c, constant.ContextKeySelectionModel, selectionModel)
		if err := SetupContextForSelectedChannel(c, channel, canonicalRequestedModel); err != nil && channel != nil {
			abortWithOpenAiMessage(c, err.StatusCode, err.Error(), err.GetErrorCode())
			return
		}
		c.Next()
		if channel != nil && c.Writer != nil && c.Writer.Status() < http.StatusBadRequest {
			service.RecordChannelAffinity(c, channel.Id)
		}
	}
}

// getModelFromRequest 从请求中读取模型信息
// 根据 Content-Type 自动处理：
// - application/json
// - application/x-www-form-urlencoded
// - multipart/form-data
func getModelFromRequest(c *gin.Context) (*ModelRequest, error) {
	if strings.HasPrefix(c.Request.Header.Get("Content-Type"), "application/json") {
		modelRequest, err := getModelFromJSONBody(c)
		if err != nil {
			return nil, errors.New(i18n.T(c, i18n.MsgDistributorInvalidRequest, map[string]any{"Error": err.Error()}))
		}
		return modelRequest, nil
	}

	var modelRequest ModelRequest
	err := common.UnmarshalBodyReusable(c, &modelRequest)
	if err != nil {
		return nil, errors.New(i18n.T(c, i18n.MsgDistributorInvalidRequest, map[string]any{"Error": err.Error()}))
	}
	return &modelRequest, nil
}

func getModelFromJSONBody(c *gin.Context) (*ModelRequest, error) {
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		return nil, err
	}
	requestBody, err := storage.Bytes()
	if err != nil {
		return nil, err
	}
	if !gjson.ValidBytes(requestBody) {
		return nil, errors.New("invalid JSON request body")
	}

	values := gjson.GetManyBytes(requestBody, "model", "group")
	model, err := getJSONStringValue(values[0], "model")
	if err != nil {
		return nil, err
	}
	group, err := getJSONStringValue(values[1], "group")
	if err != nil {
		return nil, err
	}

	if _, seekErr := storage.Seek(0, io.SeekStart); seekErr != nil {
		return nil, seekErr
	}
	c.Request.Body = io.NopCloser(storage)

	return &ModelRequest{
		Model: model,
		Group: group,
	}, nil
}

func getJSONStringValue(result gjson.Result, field string) (string, error) {
	if !result.Exists() || result.Type == gjson.Null {
		return "", nil
	}
	if result.Type != gjson.String {
		return "", fmt.Errorf("field %s must be a string", field)
	}
	return result.String(), nil
}

func getModelRequest(c *gin.Context) (*ModelRequest, bool, error) {
	var modelRequest ModelRequest
	shouldSelectChannel := true
	var err error
	if strings.Contains(c.Request.URL.Path, "/mj/") {
		relayMode := relayconstant.Path2RelayModeMidjourney(c.Request.URL.Path)
		if relayMode == relayconstant.RelayModeMidjourneyTaskFetch ||
			relayMode == relayconstant.RelayModeMidjourneyTaskFetchByCondition ||
			relayMode == relayconstant.RelayModeMidjourneyNotify ||
			relayMode == relayconstant.RelayModeMidjourneyTaskImageSeed {
			shouldSelectChannel = false
		} else {
			midjourneyRequest := dto.MidjourneyRequest{}
			err = common.UnmarshalBodyReusable(c, &midjourneyRequest)
			if err != nil {
				return nil, false, errors.New(i18n.T(c, i18n.MsgDistributorInvalidMidjourney, map[string]any{"Error": err.Error()}))
			}
			midjourneyModel, mjErr, success := service.GetMjRequestModel(relayMode, &midjourneyRequest)
			if mjErr != nil {
				return nil, false, fmt.Errorf("%s", mjErr.Description)
			}
			if midjourneyModel == "" {
				if !success {
					return nil, false, fmt.Errorf("%s", i18n.T(c, i18n.MsgDistributorInvalidParseModel))
				} else {
					// task fetch, task fetch by condition, notify
					shouldSelectChannel = false
				}
			}
			modelRequest.Model = midjourneyModel
		}
		c.Set("relay_mode", relayMode)
	} else if strings.Contains(c.Request.URL.Path, "/suno/") {
		relayMode := relayconstant.Path2RelaySuno(c.Request.Method, c.Request.URL.Path)
		if relayMode == relayconstant.RelayModeSunoFetch ||
			relayMode == relayconstant.RelayModeSunoFetchByID {
			shouldSelectChannel = false
		} else {
			modelName := service.CoverTaskActionToModelName(constant.TaskPlatformSuno, c.Param("action"))
			modelRequest.Model = modelName
		}
		c.Set("platform", string(constant.TaskPlatformSuno))
		c.Set("relay_mode", relayMode)
	} else if strings.Contains(c.Request.URL.Path, "/v1/videos/") && strings.HasSuffix(c.Request.URL.Path, "/remix") {
		relayMode := relayconstant.RelayModeVideoSubmit
		c.Set("relay_mode", relayMode)
		shouldSelectChannel = false
	} else if strings.Contains(c.Request.URL.Path, "/v1/videos") {
		//curl https://api.openai.com/v1/videos \
		//  -H "Authorization: Bearer $OPENAI_API_KEY" \
		//  -F "model=sora-2" \
		//  -F "prompt=A calico cat playing a piano on stage"
		//	-F input_reference="@image.jpg"
		relayMode := relayconstant.RelayModeUnknown
		if c.Request.Method == http.MethodPost {
			relayMode = relayconstant.RelayModeVideoSubmit
			req, err := getModelFromRequest(c)
			if err != nil {
				return nil, false, err
			}
			if req != nil {
				modelRequest.Model = req.Model
			}
		} else if c.Request.Method == http.MethodGet {
			relayMode = relayconstant.RelayModeVideoFetchByID
			shouldSelectChannel = false
			modelRequest.Model = getTaskOriginModelName(c)
		}
		c.Set("relay_mode", relayMode)
	} else if strings.Contains(c.Request.URL.Path, "/v1/video/generations") {
		relayMode := relayconstant.RelayModeUnknown
		if c.Request.Method == http.MethodPost {
			req, err := getModelFromRequest(c)
			if err != nil {
				return nil, false, err
			}
			modelRequest.Model = req.Model
			relayMode = relayconstant.RelayModeVideoSubmit
		} else if c.Request.Method == http.MethodGet {
			relayMode = relayconstant.RelayModeVideoFetchByID
			shouldSelectChannel = false
			modelRequest.Model = getTaskOriginModelName(c)
		}
		if _, ok := c.Get("relay_mode"); !ok {
			c.Set("relay_mode", relayMode)
		}
	} else if strings.HasPrefix(c.Request.URL.Path, "/v1beta/models/") || strings.HasPrefix(c.Request.URL.Path, "/v1/models/") {
		// Gemini API 路径处理: /v1beta/models/gemini-2.0-flash:generateContent
		relayMode := relayconstant.RelayModeGemini
		modelName := extractModelNameFromGeminiPath(c.Request.URL.Path)
		if modelName != "" {
			modelRequest.Model = modelName
		}
		c.Set("relay_mode", relayMode)
	} else if !strings.HasPrefix(c.Request.URL.Path, "/v1/audio/transcriptions") && !strings.Contains(c.Request.Header.Get("Content-Type"), "multipart/form-data") {
		req, err := getModelFromRequest(c)
		if err != nil {
			return nil, false, err
		}
		modelRequest.Model = req.Model
	}
	if strings.HasPrefix(c.Request.URL.Path, "/v1/realtime") {
		//wss://api.openai.com/v1/realtime?model=gpt-4o-realtime-preview-2024-10-01
		modelRequest.Model = c.Query("model")
	}
	if strings.HasPrefix(c.Request.URL.Path, "/v1/moderations") {
		if modelRequest.Model == "" {
			modelRequest.Model = "text-moderation-stable"
		}
	}
	if strings.HasSuffix(c.Request.URL.Path, "embeddings") {
		if modelRequest.Model == "" {
			modelRequest.Model = c.Param("model")
		}
	}
	if strings.HasPrefix(c.Request.URL.Path, "/v1/images/generations") {
		modelRequest.Model = common.GetStringIfEmpty(modelRequest.Model, "dall-e")
	} else if strings.HasPrefix(c.Request.URL.Path, "/v1/images/edits") {
		//modelRequest.Model = common.GetStringIfEmpty(c.PostForm("model"), "gpt-image-1")
		contentType := c.ContentType()
		if slices.Contains([]string{gin.MIMEPOSTForm, gin.MIMEMultipartPOSTForm}, contentType) {
			req, err := getModelFromRequest(c)
			if err == nil && req.Model != "" {
				modelRequest.Model = req.Model
			}
		}
	}
	if strings.HasPrefix(c.Request.URL.Path, "/v1/audio") {
		relayMode := relayconstant.RelayModeAudioSpeech
		if strings.HasPrefix(c.Request.URL.Path, "/v1/audio/speech") {

			modelRequest.Model = common.GetStringIfEmpty(modelRequest.Model, "tts-1")
		} else if strings.HasPrefix(c.Request.URL.Path, "/v1/audio/translations") {
			// 先尝试从请求读取
			if req, err := getModelFromRequest(c); err == nil && req.Model != "" {
				modelRequest.Model = req.Model
			}
			modelRequest.Model = common.GetStringIfEmpty(modelRequest.Model, "whisper-1")
			relayMode = relayconstant.RelayModeAudioTranslation
		} else if strings.HasPrefix(c.Request.URL.Path, "/v1/audio/transcriptions") {
			// 先尝试从请求读取
			if req, err := getModelFromRequest(c); err == nil && req.Model != "" {
				modelRequest.Model = req.Model
			}
			modelRequest.Model = common.GetStringIfEmpty(modelRequest.Model, "whisper-1")
			relayMode = relayconstant.RelayModeAudioTranscription
		}
		c.Set("relay_mode", relayMode)
	}
	if strings.HasPrefix(c.Request.URL.Path, "/pg/chat/completions") {
		// playground chat completions
		req, err := getModelFromRequest(c)
		if err != nil {
			return nil, false, err
		}
		modelRequest.Model = req.Model
		modelRequest.Group = req.Group
		common.SetContextKey(c, constant.ContextKeyTokenGroup, modelRequest.Group)
	}

	if strings.HasPrefix(c.Request.URL.Path, "/v1/responses/compact") && modelRequest.Model != "" {
		modelRequest.Model = ratio_setting.WithCompactModelSuffix(modelRequest.Model)
	}
	return &modelRequest, shouldSelectChannel, nil
}

// 修复 #4834: GET /v1/video/generations/:task_id && /v1/video/:task_id 此前不解析 model，
// 当 token 启用「可用模型限制」时，下游 modelLimitEnable 校验会因
// modelRequest.Model 为空而误报 "This token has no access to model"。
// 从已存储的任务记录中回填 OriginModelName 即可让校验走在正确的模型上。
func getTaskOriginModelName(c *gin.Context) string {
	if !common.GetContextKeyBool(c, constant.ContextKeyTokenModelLimitEnabled) {
		return ""
	}

	taskId := c.Param("task_id")
	if taskId == "" {
		// jimeng adapter
		taskId = c.GetString("task_id")
	}
	if taskId == "" {
		return ""
	}

	userId := c.GetInt("id")
	if task, exist, err := model.GetByTaskId(userId, taskId); err == nil && exist && task != nil {
		return task.Properties.OriginModelName
	}
	return ""
}

func SetupContextForSelectedChannel(c *gin.Context, channel *model.Channel, modelName string) *types.NewAPIError {
	c.Set("original_model", modelName) // for retry
	if channel == nil {
		return types.NewError(errors.New("channel is nil"), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
	}
	if err := validateZTAPIRequestProtocol(c, channel, modelName); err != nil {
		return err
	}
	common.SetContextKey(c, constant.ContextKeyChannelId, channel.Id)
	common.SetContextKey(c, constant.ContextKeyChannelName, channel.Name)
	common.SetContextKey(c, constant.ContextKeyChannelType, channel.Type)
	common.SetContextKey(c, constant.ContextKeyChannelCreateTime, channel.CreatedTime)
	common.SetContextKey(c, constant.ContextKeyChannelSetting, channel.GetSetting())
	common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, channel.GetOtherSettings())
	paramOverride := channel.GetParamOverride()
	headerOverride := channel.GetHeaderOverride()
	if mergedParam, applied := service.ApplyChannelAffinityOverrideTemplate(c, paramOverride); applied {
		paramOverride = mergedParam
	}
	common.SetContextKey(c, constant.ContextKeyChannelParamOverride, paramOverride)
	common.SetContextKey(c, constant.ContextKeyChannelHeaderOverride, headerOverride)
	if nil != channel.OpenAIOrganization && *channel.OpenAIOrganization != "" {
		common.SetContextKey(c, constant.ContextKeyChannelOrganization, *channel.OpenAIOrganization)
	}
	common.SetContextKey(c, constant.ContextKeyChannelAutoBan, channel.GetAutoBan())
	mapping := channel.GetModelMapping()
	if bound := boundWorkbenchSnapshot(c); bound != nil && bound.PublicName == modelName &&
		slices.Equal(bound.AllowedChannelIDs, []int{channel.Id}) && workbenchPin(c).channel == channel.Id {
		mapping = model.MergeZTAPIPinnedModelMapping(mapping, modelName, bound.SourceModel)
	} else {
		mapping = model.MergeZTAPIAliasModelMapping(mapping, modelName)
	}
	common.SetContextKey(c, constant.ContextKeyChannelModelMapping, mapping)
	common.SetContextKey(c, constant.ContextKeyChannelStatusCodeMapping, channel.GetStatusCodeMapping())

	key, index, newAPIError := selectChannelKeyForRequest(c, channel)
	if newAPIError != nil {
		return newAPIError
	}
	if channel.ChannelInfo.IsMultiKey {
		common.SetContextKey(c, constant.ContextKeyChannelIsMultiKey, true)
		common.SetContextKey(c, constant.ContextKeyChannelMultiKeyIndex, index)
	} else {
		// 必须设置为 false，否则在重试到单个 key 的时候会导致日志显示错误
		common.SetContextKey(c, constant.ContextKeyChannelIsMultiKey, false)
	}
	// c.Request.Header.Set("Authorization", fmt.Sprintf("Bearer %s", key))
	common.SetContextKey(c, constant.ContextKeyChannelKey, key)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, channel.GetBaseURL())

	common.SetContextKey(c, constant.ContextKeySystemPromptOverride, false)

	// TODO: api_version统一
	switch channel.Type {
	case constant.ChannelTypeAzure:
		c.Set("api_version", channel.Other)
	case constant.ChannelTypeVertexAi:
		c.Set("region", channel.Other)
	case constant.ChannelTypeXunfei:
		c.Set("api_version", channel.Other)
	case constant.ChannelTypeGemini:
		c.Set("api_version", channel.Other)
	case constant.ChannelTypeAli:
		c.Set("plugin", channel.Other)
	case constant.ChannelCloudflare:
		c.Set("api_version", channel.Other)
	case constant.ChannelTypeMokaAI:
		c.Set("api_version", channel.Other)
	case constant.ChannelTypeCoze:
		c.Set("bot_id", channel.Other)
	}
	return nil
}

func selectChannelKeyForRequest(c *gin.Context, channel *model.Channel) (string, int, *types.NewAPIError) {
	credentialPin := strings.TrimSpace(common.GetContextKeyString(c, constant.ContextKeyZTAPIHealthCredentialPin))
	if credentialPin != "" {
		return channel.GetEnabledKeyByZTAPIHealthCredentialVersion(credentialPin)
	}
	excluded := relaycommon.ZTAPIHealthExcludedCredentialVersions(c, channel.Id)
	return channel.GetNextEnabledKeyExcluding(excluded)
}

// extractModelNameFromGeminiPath 从 Gemini API URL 路径中提取模型名
// 输入格式: /v1beta/models/gemini-2.0-flash:generateContent
// 输出: gemini-2.0-flash
func extractModelNameFromGeminiPath(path string) string {
	// 查找 "/models/" 的位置
	modelsPrefix := "/models/"
	modelsIndex := strings.Index(path, modelsPrefix)
	if modelsIndex == -1 {
		return ""
	}

	// 从 "/models/" 之后开始提取
	startIndex := modelsIndex + len(modelsPrefix)
	if startIndex >= len(path) {
		return ""
	}

	// 查找 ":" 的位置，模型名在 ":" 之前
	colonIndex := strings.Index(path[startIndex:], ":")
	if colonIndex == -1 {
		// 如果没有找到 ":"，返回从 "/models/" 到路径结尾的部分
		return path[startIndex:]
	}

	// 返回模型名部分
	return path[startIndex : startIndex+colonIndex]
}
