package relay

import (
	"errors"
	"mime"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel/claude"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/openaicompat"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

func responsesViaClaudeMessages(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest) (*dto.Usage, *types.NewAPIError) {
	clientStream := info.IsStream
	info.FinalRequestRelayFormat = types.RelayFormatClaude
	info.AppendRequestConversion(types.RelayFormatClaude)
	info.RequireDeliverableOutput = true
	// Some stateless clients send the Chat spelling. Decode the alias only
	// for this route, without passing it through on native Responses wires.
	if _, cached := c.Get(common.KeyBodyStorage); cached && (request.Reasoning == nil || request.Reasoning.Effort == "") {
		var alias struct {
			Effort string `json:"reasoning_effort"`
		}
		if err := common.UnmarshalBodyReusable(c, &alias); err != nil {
			return nil, types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		if alias.Effort != "" {
			if request.Reasoning == nil {
				request.Reasoning = &dto.Reasoning{}
			}
			request.Reasoning.Effort = alias.Effort
			if err := helper.ValidateAndNormalizeZTAPIReasoningEffort(info, request); err != nil {
				return nil, types.NewErrorWithStatusCode(err, types.ErrorCode(helper.ZTAPIInvalidReasoningEffortCode), http.StatusBadRequest, types.ErrOptionWithSkipRetry())
			}
		}
	}
	conversion, err := openaicompat.ResponsesRequestToChatCompletionsRequest(request)
	if err != nil {
		return nil, types.NewErrorWithStatusCode(err, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	applySystemPromptIfNeeded(c, info, conversion.Request)
	wire, err := claude.ResponsesToMessages(c, *conversion.Request)
	if err != nil {
		return nil, types.NewErrorWithStatusCode(err, types.ErrorCodeConvertRequestFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	data, err := common.Marshal(wire)
	if err == nil {
		data, err = relaycommon.RemoveDisabledFields(data, info.ChannelOtherSettings, info.ChannelSetting.PassThroughBodyEnabled)
	}
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	if len(info.ParamOverride) > 0 {
		data, err = relaycommon.ApplyParamOverrideWithRelayInfo(data, info)
		if err != nil {
			return nil, newAPIErrorFromParamOverride(err)
		}
	}
	data, err = helper.ValidateAndNormalizeZTAPIReasoningJSON(info, data, types.RelayFormatClaude)
	if err != nil {
		return nil, types.NewErrorWithStatusCode(err, types.ErrorCode(helper.ZTAPIInvalidReasoningEffortCode), 400, types.ErrOptionWithSkipRetry())
	}
	if gjson.GetBytes(data, "stream").Type != gjson.True || gjson.GetBytes(data, "stream_options").Exists() ||
		gjson.GetBytes(data, "model").String() != info.UpstreamModelName {
		return nil, types.NewError(errors.New("invalid native Messages override"), types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	relaycommon.CaptureReasoningEffortForwardedJSON(info, data, types.RelayFormatClaude)
	if apiErr := helper.ValidateZTAPIHostedToolPricing(info, data); apiErr != nil {
		return nil, apiErr
	}
	if apiErr := helper.ReserveConvertedClaudeGuardDispatch(info, wire, data, service.CountTextToken); apiErr != nil {
		return nil, apiErr
	}
	body, size, closer, err := relaycommon.NewOutboundJSONBody(data)
	if err != nil {
		return nil, types.NewError(err, types.ErrorCodeConvertRequestFailed, types.ErrOptionWithSkipRetry())
	}
	defer closer.Close()
	info.UpstreamRequestBodySize = size
	adaptor := GetAdaptor(info.ApiType)
	adaptor.Init(info)
	raw, err := adaptor.DoRequest(c, info, body)
	if err != nil {
		var apiErr *types.NewAPIError
		if errors.As(err, &apiErr) {
			return nil, apiErr
		}
		return nil, types.NewError(err, types.ErrorCodeDoRequestFailed, types.ErrOptionWithSkipRetry())
	}
	resp, ok := raw.(*http.Response)
	if !ok || resp == nil || resp.Body == nil {
		return nil, types.NewError(errors.New("missing Messages response"), types.ErrorCodeBadResponse, types.ErrOptionWithSkipRetry())
	}
	if resp.StatusCode != http.StatusOK {
		apiErr := service.RelayErrorHandler(c.Request.Context(), resp, false)
		service.ResetStatusCode(apiErr, c.GetString("status_code_mapping"))
		return nil, apiErr
	}
	if media, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type")); media != "text/event-stream" {
		resp.Body.Close()
		return nil, types.NewErrorWithStatusCode(errors.New("expected Messages event stream"), types.ErrorCodeBadResponse, 502, types.ErrOptionWithSkipRetry())
	}
	if clientStream {
		return claude.ClaudeMessagesToResponsesStreamHandler(c, info, resp, conversion)
	}
	return claude.ClaudeMessagesToResponsesNonStreamHandler(c, info, resp, conversion)
}
