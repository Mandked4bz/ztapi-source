package relay

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	appconstant "github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/openaicompat"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

func ResponsesHelper(c *gin.Context, info *relaycommon.RelayInfo) (newAPIError *types.NewAPIError) {
	info.InitChannelMeta(c)
	if info.RelayMode == relayconstant.RelayModeResponsesCompact {
		switch info.ApiType {
		case appconstant.APITypeOpenAI, appconstant.APITypeCodex:
		default:
			return types.NewErrorWithStatusCode(
				fmt.Errorf("unsupported endpoint %q for api type %d", "/v1/responses/compact", info.ApiType),
				types.ErrorCodeInvalidRequest,
				http.StatusBadRequest,
				types.ErrOptionWithSkipRetry(),
			)
		}
	}

	var responsesReq *dto.OpenAIResponsesRequest
	switch req := info.Request.(type) {
	case *dto.OpenAIResponsesRequest:
		responsesReq = req
	case *dto.OpenAIResponsesCompactionRequest:
		responsesReq = &dto.OpenAIResponsesRequest{
			Model:              req.Model,
			Input:              req.Input,
			Instructions:       req.Instructions,
			PreviousResponseID: req.PreviousResponseID,
		}
	default:
		return types.NewErrorWithStatusCode(
			fmt.Errorf("invalid request type, expected dto.OpenAIResponsesRequest or dto.OpenAIResponsesCompactionRequest, got %T", info.Request),
			types.ErrorCodeInvalidRequest,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}

	request, err := common.DeepCopy(responsesReq)
	if err != nil {
		return types.NewError(fmt.Errorf("failed to copy request to GeneralOpenAIRequest: %w", err), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}

	err = helper.ModelMappedHelper(c, info, request)
	if err != nil {
		return types.NewError(err, types.ErrorCodeChannelModelMappedError, types.ErrOptionWithSkipRetry())
	}
	if err = helper.ValidateAndNormalizeZTAPIReasoningEffort(info, request); err != nil {
		return types.NewErrorWithStatusCode(err, types.ErrorCode(helper.ZTAPIInvalidReasoningEffortCode), http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}

	if info.RelayMode == relayconstant.RelayModeResponses && selectXcloudNativeClaudeMessages(info) {
		usage, apiErr := responsesViaClaudeMessages(c, info, request)
		if usage != nil {
			// A receipt can be complete even when delivery failed.
			service.PostTextConsumeQuota(c, info, usage, nil)
		}
		return apiErr
	}

	adaptor := GetAdaptor(info.ApiType)
	if adaptor == nil {
		return types.NewError(fmt.Errorf("invalid api type: %d", info.ApiType), types.ErrorCodeInvalidApiType, types.ErrOptionWithSkipRetry())
	}
	adaptor.Init(info)
	if info.ZTAPIPublicationSnapshot != nil && info.RelayMode == relayconstant.RelayModeResponses &&
		info.ApiType == appconstant.APITypeOpenAI &&
		(relaycommon.QianxingGeminiRoute(info) || openaicompat.ShouldResponsesUseChatCompletions(info.UpstreamModelName) || isResponsesChatOnlyRoute(info.ChannelId, info.UpstreamModelName)) {
		usage, apiErr := responsesViaChatCompletions(c, info, adaptor, request)
		if usage != nil {
			// A failed client stream can still have a confirmed supplier usage
			// receipt. Settle it once rather than leaving the reservation pending.
			service.PostTextConsumeQuota(c, info, usage, nil)
		}
		if apiErr != nil {
			return apiErr
		}
		return nil
	}
	var requestBody io.Reader
	passThrough := info.ZTAPIPublicationSnapshot == nil && (model_setting.GetGlobalSettings().PassThroughRequestEnabled || info.ChannelSetting.PassThroughBodyEnabled)
	if passThrough {
		storage, err := common.GetBodyStorage(c)
		if err != nil {
			return types.NewError(err, types.ErrorCodeReadRequestBodyFailed, types.ErrOptionWithSkipRetry())
		}
		if body, bodyErr := storage.Bytes(); bodyErr == nil {
			relaycommon.CaptureReasoningEffortForwardedJSON(info, body, info.GetFinalRequestRelayFormat())
		}
		requestBody = common.ReaderOnly(storage)
	} else {
		convertedRequest, err := adaptor.ConvertOpenAIResponsesRequest(c, info, *request)
		if err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		relaycommon.AppendRequestConversionFromRequest(info, convertedRequest)
		jsonData, err := common.Marshal(convertedRequest)
		if err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}

		// remove disabled fields for OpenAI Responses API
		jsonData, err = relaycommon.RemoveDisabledFields(jsonData, info.ChannelOtherSettings, info.ChannelSetting.PassThroughBodyEnabled)
		if err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}

		// apply param override
		if len(info.ParamOverride) > 0 {
			jsonData, err = relaycommon.ApplyParamOverrideWithRelayInfo(jsonData, info)
			if err != nil {
				return newAPIErrorFromParamOverride(err)
			}
		}
		jsonData, err = helper.ValidateAndNormalizeZTAPIReasoningJSON(info, jsonData, info.GetFinalRequestRelayFormat())
		if err != nil {
			return types.NewErrorWithStatusCode(err, types.ErrorCode(helper.ZTAPIInvalidReasoningEffortCode), http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		relaycommon.CaptureReasoningEffortForwardedJSON(info, jsonData, info.GetFinalRequestRelayFormat())
		if apiErr := helper.ValidateZTAPIHostedToolPricing(info, jsonData); apiErr != nil {
			return apiErr
		}

		logger.LogDebug(c, "request body bytes: %d", len(jsonData))
		body, size, closer, err := relaycommon.NewOutboundJSONBody(jsonData)
		if err != nil {
			return types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
		}
		defer closer.Close()
		jsonData = nil
		info.UpstreamRequestBodySize = size
		requestBody = body
	}

	var httpResp *http.Response
	attemptStarted := time.Now()
	resp, err := adaptor.DoRequest(c, info, requestBody)
	if err != nil {
		return types.NewOpenAIError(err, types.ErrorCodeDoRequestFailed, http.StatusInternalServerError)
	}

	statusCodeMappingStr := c.GetString("status_code_mapping")

	if resp != nil {
		httpResp = resp.(*http.Response)

		if httpResp.StatusCode != http.StatusOK {
			newAPIError = service.RelayErrorHandler(c.Request.Context(), httpResp, false)
			if isExplicitResponsesEndpointUnsupported(info, request, httpResp.StatusCode, newAPIError) {
				markResponsesChatOnlyRoute(info.ChannelId, info.UpstreamModelName)
			}
			if shouldFallbackResponsesToChat(c, info, request, httpResp.StatusCode, newAPIError) {
				usage, apiErr := responsesViaChatCompletions(c, info, adaptor, request)
				if usage != nil {
					service.PostTextConsumeQuota(c, info, usage, nil)
				}
				if apiErr != nil {
					return apiErr
				}
				return nil
			}
			// reset status code 重置状态码
			service.ResetStatusCode(newAPIError, statusCodeMappingStr)
			return newAPIError
		}
	}

	usage, newAPIError := adaptor.DoResponse(c, httpResp, info)
	if newAPIError != nil {
		if usageDto, ok := usage.(*dto.Usage); ok && usageDto != nil && info.ZTAPIPublicationSnapshot != nil {
			service.RecordZTAPIResponsesFailureDelivery(c, info, time.Since(attemptStarted))
			service.PostTextConsumeQuota(c, info, usageDto, nil)
		}
		// reset status code 重置状态码
		service.ResetStatusCode(newAPIError, statusCodeMappingStr)
		return newAPIError
	}

	usageDto := usage.(*dto.Usage)
	if info.RelayMode == relayconstant.RelayModeResponsesCompact {
		originModelName := info.OriginModelName
		originPriceData := info.PriceData

		_, err := helper.ModelPriceHelper(c, info, info.GetEstimatePromptTokens(), &types.TokenCountMeta{})
		if err != nil {
			info.OriginModelName = originModelName
			info.PriceData = originPriceData
			return types.NewError(err, types.ErrorCodeModelPriceError, types.ErrOptionWithSkipRetry(), types.ErrOptionWithStatusCode(http.StatusBadRequest))
		}
		service.PostTextConsumeQuota(c, info, usageDto, nil)

		info.OriginModelName = originModelName
		info.PriceData = originPriceData
		return nil
	}

	if strings.HasPrefix(info.OriginModelName, "gpt-4o-audio") {
		service.PostAudioConsumeQuota(c, info, usageDto, "")
	} else {
		service.PostTextConsumeQuota(c, info, usageDto, nil)
	}
	return nil
}

const (
	responsesChatOnlyRouteTTL        = time.Hour
	maxResponsesChatOnlyRouteEntries = 512
)

var (
	responsesChatOnlyRoutesMu sync.Mutex
	responsesChatOnlyRoutes   = map[string]int64{}
)

func responsesChatOnlyRouteKey(channelID int, upstreamModel string) string {
	model := strings.ToLower(strings.TrimSpace(upstreamModel))
	if channelID <= 0 || model == "" {
		return ""
	}
	return fmt.Sprintf("%d:%s", channelID, model)
}

func isResponsesChatOnlyRoute(channelID int, upstreamModel string) bool {
	key := responsesChatOnlyRouteKey(channelID, upstreamModel)
	if key == "" {
		return false
	}
	nowUnix := time.Now().Unix()
	responsesChatOnlyRoutesMu.Lock()
	defer responsesChatOnlyRoutesMu.Unlock()
	exp, ok := responsesChatOnlyRoutes[key]
	if !ok {
		return false
	}
	if exp <= nowUnix {
		delete(responsesChatOnlyRoutes, key)
		return false
	}
	return true
}

func markResponsesChatOnlyRoute(channelID int, upstreamModel string) {
	key := responsesChatOnlyRouteKey(channelID, upstreamModel)
	if key == "" {
		return
	}
	nowUnix := time.Now().Unix()
	expUnix := nowUnix + int64(responsesChatOnlyRouteTTL/time.Second)
	responsesChatOnlyRoutesMu.Lock()
	defer responsesChatOnlyRoutesMu.Unlock()
	if len(responsesChatOnlyRoutes) >= maxResponsesChatOnlyRouteEntries {
		for k, exp := range responsesChatOnlyRoutes {
			if exp <= nowUnix {
				delete(responsesChatOnlyRoutes, k)
			}
		}
		if len(responsesChatOnlyRoutes) >= maxResponsesChatOnlyRouteEntries {
			clear(responsesChatOnlyRoutes)
		}
	}
	responsesChatOnlyRoutes[key] = expUnix
}

func isNonNativeResponsesCandidateModel(upstreamModel string) bool {
	upstream := strings.ToLower(strings.TrimSpace(upstreamModel))
	return strings.HasPrefix(upstream, "glm-") ||
		strings.HasPrefix(upstream, "deepseek-") ||
		strings.HasPrefix(upstream, "qwen") ||
		strings.HasPrefix(upstream, "minimax")
}

func isExplicitResponsesEndpointUnsupported(
	info *relaycommon.RelayInfo,
	request *dto.OpenAIResponsesRequest,
	statusCode int,
	apiErr *types.NewAPIError,
) bool {
	if info == nil || info.ZTAPIPublicationSnapshot == nil || request == nil {
		return false
	}
	if info.RelayMode != relayconstant.RelayModeResponses || info.ApiType != appconstant.APITypeOpenAI {
		return false
	}
	if strings.TrimSpace(request.PreviousResponseID) != "" || !isNonNativeResponsesCandidateModel(info.UpstreamModelName) {
		return false
	}
	switch statusCode {
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return true
	case http.StatusBadRequest:
		if apiErr == nil {
			return false
		}
		msg := strings.ToLower(apiErr.Error())
		return strings.Contains(msg, "unsupported endpoint") ||
			strings.Contains(msg, "not support responses") ||
			strings.Contains(msg, "invalid url")
	default:
		return false
	}
}

func shouldFallbackResponsesToChat(
	c *gin.Context,
	info *relaycommon.RelayInfo,
	request *dto.OpenAIResponsesRequest,
	statusCode int,
	apiErr *types.NewAPIError,
) bool {
	if c == nil || c.Writer.Written() || info == nil || info.ZTAPIPublicationSnapshot == nil || request == nil {
		return false
	}
	// Durable billing records one immutable attempt per (settlement_id, channel_id).
	// Re-dispatching on the same channel in-place would trigger ErrZTAPISettlementConflict
	// and suppress cross-channel failover; instead let Relay fail over or release cleanly,
	// while markResponsesChatOnlyRoute routes subsequent requests via Chat before dispatch.
	if service.IsZTAPIDurableBilling(info) {
		return false
	}
	if info.RelayMode != relayconstant.RelayModeResponses || info.ApiType != appconstant.APITypeOpenAI {
		return false
	}
	if strings.TrimSpace(request.PreviousResponseID) != "" || !isNonNativeResponsesCandidateModel(info.UpstreamModelName) {
		return false
	}
	switch statusCode {
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return true
	case http.StatusBadRequest, http.StatusServiceUnavailable:
		if apiErr == nil {
			return false
		}
		msg := strings.ToLower(apiErr.Error())
		return strings.Contains(msg, "model_route_unavailable") ||
			strings.Contains(msg, "no available channel") ||
			strings.Contains(msg, "unsupported endpoint") ||
			strings.Contains(msg, "not support responses") ||
			strings.Contains(msg, "invalid url")
	default:
		return false
	}
}
