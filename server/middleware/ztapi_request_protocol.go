package middleware

import (
	"errors"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

func validateZTAPIRequestProtocol(c *gin.Context, channel *model.Channel, requestedModel string) *types.NewAPIError {
	publication := relaycommon.GetZTAPIPublicationSnapshot(c)
	if channel != nil && channel.Id == model.NanoChannel || publication != nil && (model.NanoSKU(publication.PublicName) || publication.PricePolicy == model.NanoPolicy) {
		if channel != nil && channel.Id == model.NanoChannel && channel.ZTAPIManaged && channel.Type == constant.ChannelTypeOpenAI && channel.GetBaseURL() == types.QianxingGeminiOrigin &&
			publication != nil && publication.PricePolicy == model.NanoPolicy && publication.Modality == "image" && publication.PublicName == "zt-"+publication.SourceModel &&
			len(publication.AllowedChannelIDs) == 1 && publication.AllowedChannelIDs[0] == model.NanoChannel && model.NanoAvailable(model.DB, publication.PublicName) &&
			c.Request.Method == "POST" && (c.Request.URL.Path == "/v1/images/generations" || c.Request.URL.Path == "/v1/images/edits") {
			return nil
		}
		return types.NewErrorWithStatusCode(errors.New("Unverified image route."), "unsupported_model_endpoint", http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	pinned := channel != nil && channel.Id == types.QianxingGeminiChannel
	if pinned || publication != nil && types.IsQianxingGemini(publication.SourceModel) && publication.QianxingCostSourceID > 0 {
		path := c.Request.URL.Path
		chatBridge := path == "/v1/chat/completions" || path == "/v1/messages" || path == "/v1/responses"
		if !pinned || !channel.ZTAPIManaged || channel.Type != constant.ChannelTypeOpenAI || channel.GetBaseURL() != types.QianxingGeminiOrigin ||
			c.Request.Method != http.MethodPost || !chatBridge || publication == nil || publication.Modality != "text" ||
			publication.QianxingCostSourceID <= 0 || publication.XcloudCostSourceID != 0 || publication.PriceSourceVersion == 0 ||
			publication.PriceSourceID <= 0 || publication.PriceSourceID == publication.QianxingCostSourceID ||
			!types.QianxingGeminiBinding(publication.SourceModel, publication.PublicName, publication.AllowedChannelIDs) ||
			!types.QianxingGeminiBinding(publication.SourceModel, publication.PublicName, publication.VisionInlineInputChannelIDs) {
			return types.NewErrorWithStatusCode(errors.New("Managed Gemini requires a pinned Chat bridge."), "unsupported_model_endpoint", http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
	}
	if publication != nil {
		if publication.Modality == "image" {
			contract := publication.ImageProtocolContract
			if contract == nil || contract.ProviderModel != publication.SourceModel {
				return types.NewErrorWithStatusCode(errors.New("The managed image route does not match its frozen protocol contract."),
					"unsupported_model_endpoint", http.StatusBadRequest, types.ErrOptionWithSkipRetry())
			}
			isEdit := c.Request.URL.Path == "/v1/images/edits"
			if isEdit {
				if contract.Version != types.ZTAPIImageProtocolContractVersionV3 || !contract.Capabilities.SupportsEdits || contract.Edit == nil ||
					c.Request.Method != contract.Edit.Method || c.Request.URL.Path != contract.Edit.Path {
					return types.NewErrorWithStatusCode(errors.New("The managed image route does not match its frozen protocol contract."),
						"unsupported_model_endpoint", http.StatusBadRequest, types.ErrOptionWithSkipRetry())
				}
			} else if c.Request.Method != contract.Method || c.Request.URL.Path != contract.Path {
				return types.NewErrorWithStatusCode(errors.New("The managed image route does not match its frozen protocol contract."),
					"unsupported_model_endpoint", http.StatusBadRequest, types.ErrOptionWithSkipRetry())
			}
			expectedChannelType := constant.ChannelTypeOpenAI
			wireProtocol := contract.WireProtocol
			if isEdit {
				wireProtocol = contract.Edit.WireProtocol
			}
			if wireProtocol == types.ZTAPIImageWireProtocolGeminiGenerateContent {
				expectedChannelType = constant.ChannelTypeGemini
			}
			if channel == nil || channel.Type != expectedChannelType {
				return types.NewErrorWithStatusCode(errors.New("The managed image publication requires its verified provider family."),
					"unsupported_model_endpoint", http.StatusBadRequest, types.ErrOptionWithSkipRetry())
			}
			return nil
		}
		embedding := model.ZTAPIModelModality(publication.SourceModel) == model.ZTAPIModalityEmbedding
		if (embedding && c.Request.URL.Path != "/v1/embeddings") || (!embedding && c.Request.URL.Path == "/v1/embeddings") {
			return types.NewErrorWithStatusCode(errors.New("The requested endpoint does not match the published model modality; embedding models require /v1/embeddings."), "unsupported_model_endpoint", http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		if embedding {
			var request struct {
				Input          any    `json:"input"`
				Stream         *bool  `json:"stream"`
				EncodingFormat string `json:"encoding_format"`
				Dimensions     *int   `json:"dimensions"`
			}
			err := common.UnmarshalBodyReusable(c, &request)
			if err == nil {
				_, err = common.ZTAPIEmbeddingInputCount(request.Input)
			}
			if err != nil || request.Stream != nil && *request.Stream || request.EncodingFormat != "" && request.EncodingFormat != "float" || request.Dimensions != nil && *request.Dimensions != 1536 {
				return types.NewErrorWithStatusCode(errors.New("This embedding route requires valid input, non-streaming float encoding and 1536 dimensions."), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
			}
		}
	}
	if publication == nil || !common.IsOpenAIResponseOnlyModel(publication.SourceModel) {
		return nil
	}
	if c.Request.URL.Path == "/v1/responses" {
		return nil
	}
	// Match the relay's actual conversion conditions, including the original
	// client alias. A source-only regex or body passthrough cannot enable it.
	switch c.Request.URL.Path {
	case "/v1/chat/completions", "/pg/chat/completions", "/v1/messages":
		settings := model_setting.GetGlobalSettings()
		if !settings.PassThroughRequestEnabled && !channel.GetSetting().PassThroughBodyEnabled &&
			service.ShouldChatCompletionsUseResponsesGlobal(channel.Id, channel.Type, requestedModel) {
			return nil
		}
	}
	return types.NewErrorWithStatusCode(errors.New("This model requires /v1/responses; the requested endpoint is not supported without an enabled Responses conversion."),
		"unsupported_model_endpoint", http.StatusBadRequest, types.ErrOptionWithSkipRetry())
}
