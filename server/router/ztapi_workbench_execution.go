package router

import (
	"crypto/subtle"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/openaicompat"
	"github.com/gin-gonic/gin"
)

const (
	workbenchResponsesProtocol = "responses"
	workbenchMessagesProtocol  = "messages"
)

func bindWorkbenchUpstream(pin WorkbenchAcceptanceModel) model.ZTAPIWorkbenchExecution {
	e := bindWorkbenchUpstreamEvidence(pin)
	if common.ZTAPIRC70TextOnlyPublic(pin.Model) {
		// Preserve the historical pin and receipt on disk. Only the effective
		// capability of the current runtime is narrowed by the RC70 decision.
		e.ImageInputs, e.ImageReceiptSHA256, e.ImageProbeBodySHA256 = "", "", ""
		e.MaxInputTokensPerImage = 0
	}
	return e
}

func bindWorkbenchUpstreamEvidence(pin WorkbenchAcceptanceModel) model.ZTAPIWorkbenchExecution {
	e := *pin.Execution
	e.PinnedChannelID = pin.ChannelID
	if pin.UpstreamOrigin == "https://fast.qianxing.pro" {
		e.PinnedUpstreamOrigin = pin.UpstreamOrigin
	}
	return e
}

func validWorkbenchExecutionBase(pin WorkbenchAcceptanceModel) bool {
	e := pin.Execution
	return e != nil && e.Role == "project" && e.PriceSourceID > 0 && e.PriceSourceVersion > 0 && validWorkbenchDigest(e.ReceiptSHA256) &&
		workbenchAcceptanceModelName.MatchString(e.SourceModel) && workbenchAcceptanceModelName.MatchString(e.UpstreamModel) &&
		validWorkbenchDispatchBinding(pin) && validWorkbenchDigest(pin.CredentialSHA256)
}

func validJointWorkbenchPin(pin WorkbenchAcceptanceModel) bool {
	if !validWorkbenchExecutionBase(pin) || pin.Execution.IsRC39VisionMetering() {
		return false
	}
	bound := bindWorkbenchUpstreamEvidence(pin)
	e := &bound
	if e.ImageInputs != "" || e.MaxInputTokensPerImage != 0 || e.ImageReceiptSHA256 != "" || e.ImageProbeBodySHA256 != "" {
		// A text or general supplier receipt cannot authorize image metering.
		if !e.UsesInlineImages() || (e.ImageProbeBodySHA256 == "" && (!validWorkbenchDigest(e.ImageReceiptSHA256) || e.ImageReceiptSHA256 == e.ReceiptSHA256)) ||
			e.ImageProbeBodySHA256 != "" && (!validWorkbenchDigest(e.ImageProbeBodySHA256) || e.ImageReceiptSHA256 != "") {
			return false
		}
	}
	origin, _ := url.Parse(pin.UpstreamOrigin)
	if origin.RawPath != "" || (origin.Path != "" && origin.Path != "/hub") {
		return false
	}
	if _, ok := model.ApprovedJointPlatformExecutionPin(pin.Model, pin.ChannelID, pin.UpstreamOrigin, *e); ok {
		return true
	}
	if e.PinnedUpstreamOrigin != "" {
		return false
	}
	if pin.Model == model.ZTAPIWorkbenchKimiResponsesModel || e.SourceModel == model.ZTAPIWorkbenchKimiResponsesSource ||
		e.UpstreamModel == model.ZTAPIWorkbenchKimiResponsesSource {
		return pin.Model == model.ZTAPIWorkbenchKimiResponsesModel && pin.ChannelID == model.ZTAPIWorkbenchKimiResponsesChannel &&
			pin.UpstreamOrigin == model.ZTAPIWorkbenchKimiResponsesOrigin && e.ClientProtocol == workbenchResponsesProtocol &&
			e.UpstreamProtocol == "chat-completions" && e.SourceModel == model.ZTAPIWorkbenchKimiResponsesSource &&
			e.UpstreamModel == model.ZTAPIWorkbenchKimiResponsesSource
	}
	switch e.ClientProtocol {
	case workbenchMessagesProtocol:
		if e.UsesNativeSonnetMessages() {
			return pin.Model == model.ZTAPIWorkbenchNativeSonnetModel &&
				pin.ChannelID == model.ZTAPIWorkbenchNativeSonnetChannel && origin.Path == ""
		}
		return e.UpstreamProtocol == "chat-completions" &&
			pin.Model == model.ZTAPIWorkbenchOpusBetaModel && pin.ChannelID == model.ZTAPIWorkbenchOpusBetaChannel &&
			pin.UpstreamOrigin == model.ZTAPIWorkbenchOpusBetaOrigin &&
			e.SourceModel == model.ZTAPIWorkbenchOpusBetaSource && e.UpstreamModel == model.ZTAPIWorkbenchOpusBetaMapping
	case workbenchResponsesProtocol:
		return e.UpstreamProtocol == workbenchResponsesProtocol &&
			!openaicompat.ShouldResponsesUseChatCompletions(e.UpstreamModel)
	default:
		return false
	}
}

func validJointPlatformModels(models []WorkbenchAcceptanceModel) bool {
	if len(models) < 2 || len(models) > 64 {
		return false
	}
	seen := make(map[string]bool, len(models))
	for _, pin := range models {
		if seen[pin.Model] || !validJointWorkbenchPin(pin) || pin.Execution.ImageProbeBodySHA256 != "" {
			return false
		}
		bound := bindWorkbenchUpstreamEvidence(pin)
		if !model.ApprovedWorkbenchVisionReceipt(pin.Model, pin.ChannelID, pin.SnapshotID, pin.Version, bound) {
			return false
		}
		if _, ok := model.ApprovedJointPlatformExecutionPin(pin.Model, pin.ChannelID, pin.UpstreamOrigin, bound); !ok {
			return false
		}
		seen[pin.Model] = true
	}
	return seen[model.ZTAPIWorkbenchOpusBetaModel] && seen["zt-gpt-6.1-sol"]
}

func workbenchDeepSeekReleasePin(pin WorkbenchAcceptanceModel) bool {
	e := pin.Execution
	return pin.Model == model.ZTAPIWorkbenchDeepSeekModel && pin.ChannelID == model.ZTAPIWorkbenchDeepSeekChannel &&
		pin.UpstreamOrigin == model.ZTAPIWorkbenchDeepSeekOrigin && e != nil && e.UsesNativeDeepSeekResponses()
}

func jointWorkbenchProvider(pin WorkbenchAcceptanceModel, cap model.ZTAPIWorkbenchPilotPolicy, now time.Time) string {
	e := pin.Execution
	if e == nil {
		return ""
	}
	if cap.RC39VisionMetering {
		_, family, _ := cap.BindRC39VisionExecution(*e, now)
		return family
	}
	if cap.BatchID == "" {
		if fam, ok := model.ApprovedJointPlatformExecutionPin(pin.Model, pin.ChannelID, pin.UpstreamOrigin, *e); ok {
			return fam
		}
	}
	if e.ClientProtocol == workbenchMessagesProtocol {
		return model.ZTAPIProviderAnthropic
	}
	family, source := "", ""
	switch pin.Model {
	case model.ZTAPIWorkbenchKimiResponsesModel:
		family, source = model.ZTAPIProviderMoonshot, model.ZTAPIWorkbenchKimiResponsesSource
	case "zt-gemini-3.5-flash":
		family, source = model.ZTAPIProviderGoogle, "gemini-3.5-flash"
	case model.ZTAPIWorkbenchDeepSeekModel:
		if workbenchDeepSeekReleasePin(pin) && !cap.MeteringSample && cap.ValidAt(now) && cap.PublicModel == pin.Model &&
			cap.ChannelID == pin.ChannelID && cap.UpstreamModel == e.UpstreamModel {
			return model.ZTAPIProviderDeepSeek
		}
		family, source = model.ZTAPIProviderDeepSeek, model.ZTAPIWorkbenchDeepSeekSource
	case "zt-glm-5.3":
		family, source = model.ZTAPIProviderGLM, "glm-5.3"
	default:
		if strings.HasPrefix(pin.Model, "zt-deepseek-") || strings.HasPrefix(pin.Model, "zt-glm-") || strings.HasPrefix(pin.Model, "zt-kimi-") {
			return ""
		}
		return model.ZTAPIProviderOpenAI
	}
	if e.SourceModel != source || !cap.MeteringSample || !cap.ValidAt(now) || cap.PublicModel != pin.Model ||
		cap.ChannelID != pin.ChannelID || cap.UpstreamModel != e.UpstreamModel {
		return ""
	}
	return family
}

func (p workbenchAcceptancePolicy) jointDirectRoute(c *gin.Context, pin WorkbenchAcceptanceModel, group string) bool {
	return p.jointDirectRouteWithRuntime(c, pin, group, nil)
}

func (p workbenchAcceptancePolicy) jointDirectRouteWithRuntime(c *gin.Context, pin WorkbenchAcceptanceModel, group string, preloaded map[string]model.ZTAPIRuntimePublication) bool {
	return p.jointAuthorizedPublication(c, pin, group, preloaded) != nil
}

func (p workbenchAcceptancePolicy) followsWorkbenchPublication() bool {
	return p.allActiveUsers && p.jointExecution && !p.rc39VisionMetering && len(p.jointCaps) == 0
}

func (p workbenchAcceptancePolicy) jointAuthorizedPublication(c *gin.Context, pin WorkbenchAcceptanceModel, group string, preloaded map[string]model.ZTAPIRuntimePublication) *model.ZTAPIRuntimePublication {
	e := pin.Execution
	if e == nil || !e.IsRC39VisionMetering() && !validJointWorkbenchPin(pin) {
		return nil
	}
	follows := p.followsWorkbenchPublication() && !e.IsRC39VisionMetering() && e.ImageProbeBodySHA256 == ""
	var pub *model.ZTAPIRuntimePublication
	if preloaded != nil {
		item, ok := preloaded[pin.Model]
		if !ok {
			return nil
		}
		pub = &item
	} else {
		var err error
		if follows {
			pub, err = model.GetZTAPIWorkbenchCurrentPublication(c.Request.Context(), pin.Model)
		} else {
			pub, err = model.GetZTAPIRuntimePublication(pin.Model)
		}
		if err != nil {
			return nil
		}
	}
	if pub.PublicName != pin.Model || pub.Protocol != model.ZTAPIProtocolOpenAICompatible || pub.SourceModel != e.SourceModel ||
		pub.PriceSourceID <= 0 || pub.PriceSourceVersion == 0 {
		return nil
	}
	if follows {
		if pub.Version < pin.Version || pub.SnapshotID < pin.SnapshotID ||
			(pub.Modality != model.ZTAPIModalityText && pub.Modality != "multimodal") ||
			pub.MediaPriceContractJSON != "" || pub.ImageSaleContractJSON != "" || pub.ImageProtocolContract != nil || pub.VideoProtocolContract != nil ||
			!model.ApprovedWorkbenchVisionReceipt(pin.Model, pin.ChannelID, pin.SnapshotID, pin.Version, *e) {
			return nil
		}
	} else if pub.Version != pin.Version || pub.SnapshotID != pin.SnapshotID || pub.Modality != model.ZTAPIModalityText ||
		pub.PriceSourceID != e.PriceSourceID || pub.PriceSourceVersion != e.PriceSourceVersion {
		return nil
	}
	family := jointWorkbenchProvider(pin, p.jointCaps[pin.Model], time.Now())
	if follows {
		// Unlike account-scoped probes, the platform never opts into a route
		// based on provider-name fallback or an unapproved origin.
		approved, ok := model.ApprovedJointPlatformExecutionPin(pin.Model, pin.ChannelID, pin.UpstreamOrigin, *e)
		if !ok {
			return nil
		}
		family = approved
	}
	if family == "" || pub.ProviderFamily != family {
		return nil
	}
	channel, err := model.ZTAPIWorkbenchCurrentDirectChannel(c.Request.Context(), pub, group, pin.ChannelID)
	if err != nil || !jointWorkbenchChannelMatches(channel, pin) {
		return nil
	}
	return pub
}

func jointWorkbenchChannelMatches(channel *model.Channel, pin WorkbenchAcceptanceModel) bool {
	e := pin.Execution
	if channel == nil || e == nil || channel.Type != constant.ChannelTypeOpenAI || channel.ChannelInfo.IsMultiKey ||
		channel.BaseURL == nil || strings.TrimSuffix(*channel.BaseURL, "/") != pin.UpstreamOrigin ||
		!workbenchCredentialMatches(channel.Key, pin.CredentialSHA256) ||
		model.ZTAPIWorkbenchMappedModel(channel.GetModelMapping(), e.SourceModel) != e.UpstreamModel ||
		!emptyWorkbenchChannelOverride(channel.ParamOverride) || !emptyWorkbenchChannelOverride(channel.HeaderOverride) ||
		channel.OpenAIOrganization != nil && *channel.OpenAIOrganization != "" {
		return false
	}
	var setting dto.ChannelSettings
	if channel.Setting != nil && *channel.Setting != "" &&
		!decodeWorkbenchChannelSetting(*channel.Setting, &setting) {
		return false
	}
	var other dto.ChannelOtherSettings
	if channel.OtherSettings != "" && !decodeWorkbenchChannelSetting(channel.OtherSettings, &other) {
		return false
	}
	if setting.PassThroughBodyEnabled || setting.Proxy != "" || setting.SystemPrompt != "" || setting.SystemPromptOverride ||
		setting.ForceFormat || setting.ThinkingToContent || len(setting.ZTAPIHealthCredentialHeaders) != 0 ||
		other.AllowSpeed || other.AllowInferenceGeo || other.AllowServiceTier {
		return false
	}
	return true
}

func decodeWorkbenchChannelSetting(raw string, dst any) bool {
	return common.RejectDuplicateJsonObjectMembers(strings.NewReader(raw)) == nil &&
		common.DecodeJsonStrict(strings.NewReader(raw), dst) == nil
}

func emptyWorkbenchChannelOverride(raw *string) bool {
	return raw == nil || strings.TrimSpace(*raw) == "" || strings.TrimSpace(*raw) == "{}"
}

func workbenchCredentialMatches(key, digest string) bool {
	return strings.TrimSpace(key) != "" && !strings.ContainsAny(key, "\r\n") &&
		subtle.ConstantTimeCompare([]byte(common.HashZTAPIKey(key)), []byte(digest)) == 1
}

func (p workbenchAcceptancePolicy) modelProtocol(id string) string {
	if p.jointExecution {
		if e := p.models[id].Execution; e != nil {
			return e.ClientProtocol
		}
		// Transition-only models need a route before the request-scoped
		// publication pin is available. This does not grant admission.
		if p.qianxing != nil {
			switch id {
			case "zt-gpt-6.3-astra":
				return workbenchResponsesProtocol
			case "zt-claude-opus-5.6", "zt-claude-sonnet-5.6":
				return workbenchMessagesProtocol
			}
		}
		return ""
	}
	if p.messagesChannelType != 0 {
		return workbenchMessagesProtocol
	}
	return workbenchResponsesProtocol
}

func workbenchRouteProtocol(path string) string {
	switch path {
	case "/__workbench_budget/reserve", "/__workbench_budget/responses",
		"/__workbench_budget/responses/subscribe", "/__workbench_budget/responses/cancel":
		return workbenchResponsesProtocol
	case "/__workbench_budget/messages/reserve", "/__workbench_budget/messages",
		"/__workbench_budget/messages/subscribe", "/__workbench_budget/messages/cancel":
		return workbenchMessagesProtocol
	default:
		return ""
	}
}

func jointSelectedChannelMatches(c *gin.Context, pin WorkbenchAcceptanceModel) bool {
	return common.GetContextKeyInt(c, constant.ContextKeyChannelType) == constant.ChannelTypeOpenAI &&
		model.ZTAPIWorkbenchMappedModel(common.GetContextKeyString(c, constant.ContextKeyChannelModelMapping), pin.Model) == pin.Execution.UpstreamModel &&
		len(common.GetContextKeyStringMap(c, constant.ContextKeyChannelParamOverride)) == 0 &&
		len(common.GetContextKeyStringMap(c, constant.ContextKeyChannelHeaderOverride)) == 0 &&
		common.GetContextKeyString(c, constant.ContextKeyChannelOrganization) == ""
}
