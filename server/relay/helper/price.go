package helper

import (
	"fmt"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

func modelPriceNotConfiguredError(modelName string, userId int) error {
	if model.IsAdmin(userId) {
		return fmt.Errorf(
			"模型 %s 的价格未配置。请前往「系统设置 → 运营设置」开启自用模式，或在「系统设置 → 分组与模型定价设置」中为该模型配置价格；"+
				"Model %s price not configured. Go to System Settings → Operation Settings to enable self-use mode, or configure the model price in System Settings → Group & Model Pricing.",
			modelName, modelName,
		)
	}
	return fmt.Errorf(
		"模型 %s 的价格尚未由管理员配置，暂时无法使用，请联系站点管理员开启该模型；"+
			"Model %s has not been priced by the administrator yet. Please contact the site administrator to enable this model.",
		modelName, modelName,
	)
}

// https://docs.claude.com/en/docs/build-with-claude/prompt-caching#1-hour-cache-duration
const claudeCacheCreation1hMultiplier = 6 / 3.75

// HandleGroupRatio checks for "auto_group" in the context and updates the group ratio and relayInfo.UsingGroup if present
func HandleGroupRatio(ctx *gin.Context, relayInfo *relaycommon.RelayInfo) types.GroupRatioInfo {
	groupRatioInfo := types.GroupRatioInfo{
		GroupRatio:        1.0, // default ratio
		GroupSpecialRatio: -1,
	}
	if snapshot := relayInfo.ZTAPIPublicationSnapshot; snapshot != nil {
		usingGroup := snapshot.AuthorizedGroup
		if autoGroup, exists := ctx.Get("auto_group"); exists {
			if candidate, ok := autoGroup.(string); ok {
				for _, allowed := range snapshot.AllowedGroups {
					if allowed == "all" || allowed == candidate {
						usingGroup = candidate
						break
					}
				}
			}
		}
		if usingGroup != "" {
			relayInfo.UsingGroup = usingGroup
		}
		return groupRatioInfo
	}

	// check auto group
	autoGroup, exists := ctx.Get("auto_group")
	if exists {
		logger.LogDebug(ctx, "final group: %s", autoGroup)
		relayInfo.UsingGroup = autoGroup.(string)
	}

	// check user group special ratio
	userGroupRatio, ok := ratio_setting.GetGroupGroupRatio(relayInfo.UserGroup, relayInfo.UsingGroup)
	if ok {
		// user group special ratio
		groupRatioInfo.GroupSpecialRatio = userGroupRatio
		groupRatioInfo.GroupRatio = userGroupRatio
		groupRatioInfo.HasSpecialRatio = true
	} else {
		// normal group ratio
		groupRatioInfo.GroupRatio = ratio_setting.GetGroupRatio(relayInfo.UsingGroup)
	}

	return groupRatioInfo
}

func ModelPriceHelper(c *gin.Context, info *relaycommon.RelayInfo, promptTokens int, meta *types.TokenCountMeta) (types.PriceData, error) {
	modelPrice, usePrice := ratio_setting.GetModelPrice(info.OriginModelName, false)
	var ztapiInputPrice float64
	var ztapiOutputPrice float64
	publicationSnapshot := info.ZTAPIPublicationSnapshot
	useZTAPIPricing := publicationSnapshot != nil
	guardPricing := useZTAPIPricing && publicationSnapshot.PricePolicy == types.ZTAPITokenQuotaGuardPolicyV1
	nativeGuard := guardPricing &&
		IsXcloudNativeClaudeRoute(info, common.GetContextKeyInt(c, constant.ContextKeyChannelType),
			common.GetContextKeyInt(c, constant.ContextKeyChannelId), common.GetContextKeyString(c, constant.ContextKeyChannelBaseUrl), publicationSnapshot.SourceModel)
	tieredPricing := !useZTAPIPricing && billing_setting.GetBillingMode(info.OriginModelName) == billing_setting.BillingModeTieredExpr
	textOutput := reservesTextOutput(info)
	outputTokens := 0
	if meta != nil {
		outputTokens = meta.MaxTokens
	}
	if useZTAPIPricing || !usePrice || tieredPricing {
		if promptTokens < 0 || outputTokens < 0 {
			return types.PriceData{}, fmt.Errorf("negative token estimate")
		}
		if textOutput {
			var err error
			promptTokens, outputTokens, err = estimateTextReservationTokens(info.Request, promptTokens, outputTokens)
			if err != nil {
				return types.PriceData{}, err
			}
			if useZTAPIPricing && publicationSnapshot.QianxingCostSourceID > 0 && types.QianxingGeminiBinding(publicationSnapshot.SourceModel, publicationSnapshot.PublicName, publicationSnapshot.AllowedChannelIDs) {
				outputTokens = max(outputTokens, ZTAPIReasoningOutputFloor)
			} else if useZTAPIPricing && !nativeGuard {
				outputTokens = max(outputTokens, ZTAPIReasoningOutputFloorFor(publicationSnapshot.SourceModel,
					common.GetContextKeyInt(c, constant.ContextKeyChannelType) == constant.ChannelTypeOpenAI))
			}
		}
	}
	if useZTAPIPricing {
		if publicationSnapshot.PublicName != info.OriginModelName {
			return types.PriceData{}, fmt.Errorf("ZTAPI pricing snapshot model mismatch: got %s, want %s", publicationSnapshot.PublicName, info.OriginModelName)
		}
		if publicationSnapshot.TokenPriceRulesJSON != "" && (guardPricing || !textOutput) {
			if _, _, err := relaycommon.SelectZTAPIFrozenTokenTier(publicationSnapshot, &dto.Usage{
				PromptTokens: promptTokens, CompletionTokens: outputTokens,
			}); err != nil {
				return types.PriceData{}, fmt.Errorf("request is outside the frozen quoted token envelope: %w", err)
			}
		}
		ztapiInputPrice = publicationSnapshot.InputPricePerMillion
		ztapiOutputPrice = publicationSnapshot.OutputPricePerMillion
		inputOnly := publicationSnapshot.Modality == model.ZTAPIModalityEmbedding
		if !validReservationAmount(ztapiInputPrice) || ztapiInputPrice == 0 ||
			!validReservationAmount(ztapiOutputPrice) || (!inputOnly && ztapiOutputPrice == 0) {
			return types.PriceData{}, fmt.Errorf("ZTAPI pricing snapshot contains invalid sale pricing")
		}
		if inputOnly {
			quotedInput, err := decimal.NewFromString(publicationSnapshot.SaleUSD[model.ZTAPIBillingDimensionInputTokens])
			if publicationSnapshot.PriceSourceID <= 0 || publicationSnapshot.PriceSourceVersion == 0 ||
				len(publicationSnapshot.BillingDimensions) != 1 || publicationSnapshot.BillingDimensions[0] != model.ZTAPIBillingDimensionInputTokens ||
				err != nil || !quotedInput.IsPositive() ||
				!quotedInput.Round(8).Equal(decimal.NewFromFloat(ztapiInputPrice).Round(8)) || ztapiOutputPrice != 0 {
				return types.PriceData{}, fmt.Errorf("ZTAPI embedding snapshot requires an input-only quote")
			}
		}
		if !inputOnly && (publicationSnapshot.CacheReadRatio <= 0 ||
			publicationSnapshot.CacheCreationRatio <= 0 ||
			publicationSnapshot.CacheCreation5mRatio <= 0 ||
			publicationSnapshot.CacheCreation1hRatio <= 0 ||
			publicationSnapshot.ImageRatio <= 0 ||
			publicationSnapshot.AudioRatio <= 0 ||
			publicationSnapshot.AudioCompletionRatio <= 0) {
			return types.PriceData{}, fmt.Errorf("ZTAPI pricing snapshot contains invalid modality pricing")
		}
	}
	if useZTAPIPricing {
		modelPrice = 0
		usePrice = false
	}

	groupRatioInfo := HandleGroupRatio(c, info)
	if useZTAPIPricing {
		groupRatioInfo = types.GroupRatioInfo{GroupRatio: 1, GroupSpecialRatio: -1}
	}

	// Check if this model uses tiered_expr billing
	if tieredPricing {
		return modelPriceHelperTiered(c, info, promptTokens, outputTokens, groupRatioInfo)
	}

	var preConsumedQuota int
	var modelRatio float64
	var completionRatio float64
	var cacheRatio float64
	var imageRatio float64
	var cacheCreationRatio float64
	var cacheCreationRatio5m float64
	var cacheCreationRatio1h float64
	var audioRatio float64
	var audioCompletionRatio float64
	var freeModel bool
	if !usePrice {
		if useZTAPIPricing {
			modelRatio = ztapiInputPrice / 2
			completionRatio = ztapiOutputPrice / ztapiInputPrice
			cacheRatio = publicationSnapshot.CacheReadRatio
			cacheCreationRatio = publicationSnapshot.CacheCreationRatio
			cacheCreationRatio5m = publicationSnapshot.CacheCreation5mRatio
			cacheCreationRatio1h = publicationSnapshot.CacheCreation1hRatio
			imageRatio = publicationSnapshot.ImageRatio
			audioRatio = publicationSnapshot.AudioRatio
			audioCompletionRatio = publicationSnapshot.AudioCompletionRatio
		} else {
			var success bool
			var matchName string
			modelRatio, success, matchName = ratio_setting.GetModelRatio(info.OriginModelName)
			if !success {
				acceptUnsetRatio := info.IsChannelTest || info.UserSetting.AcceptUnsetRatioModel
				if !acceptUnsetRatio {
					return types.PriceData{}, modelPriceNotConfiguredError(matchName, info.UserId)
				}
			}
			completionRatio = ratio_setting.GetCompletionRatio(info.OriginModelName)
			cacheRatio, _ = ratio_setting.GetCacheRatio(info.OriginModelName)
			cacheCreationRatio, _ = ratio_setting.GetCreateCacheRatio(info.OriginModelName)
			cacheCreationRatio5m = cacheCreationRatio
			cacheCreationRatio1h = cacheCreationRatio * claudeCacheCreation1hMultiplier
			imageRatio, _ = ratio_setting.GetImageRatio(info.OriginModelName)
			audioRatio = ratio_setting.GetAudioRatio(info.OriginModelName)
			audioCompletionRatio = ratio_setting.GetAudioCompletionRatio(info.OriginModelName)
		}
		switch {
		case guardPricing:
			// The guard below is the reservation authority for this policy.
		case useZTAPIPricing && textOutput:
			var err error
			preConsumedQuota, err = relaycommon.ZTAPIReasoningOutputReservationQuota(publicationSnapshot, promptTokens, outputTokens)
			if err != nil {
				return types.PriceData{}, fmt.Errorf("cannot reserve from the frozen quoted token prices: %w", err)
			}
		default:
			if !validReservationAmount(modelRatio) || !validReservationAmount(groupRatioInfo.GroupRatio) ||
				(textOutput && !validReservationAmount(completionRatio)) {
				return types.PriceData{}, fmt.Errorf("invalid token reservation price ratio")
			}
			input := float64(max(promptTokens, common.PreConsumedQuota))
			output := float64(outputTokens)
			if textOutput {
				output *= completionRatio
			}
			quota := (input + output) * (modelRatio * groupRatioInfo.GroupRatio)
			if textOutput {
				quota = math.Ceil(quota)
			}
			if err := checkReservationQuota(quota); err != nil {
				return types.PriceData{}, err
			}
			preConsumedQuota = int(quota)
		}
	} else {
		if meta != nil && meta.ImagePriceRatio != 0 {
			modelPrice = modelPrice * meta.ImagePriceRatio
		}
		preConsumedQuota = int(modelPrice * common.QuotaPerUnit * groupRatioInfo.GroupRatio)
	}

	if guardPricing {
		if common.QuotaPerUnit != 500000 || info.UsingGroup != "default" || len(publicationSnapshot.AllowedChannelIDs) != 1 || info.IsChannelTest {
			return types.PriceData{}, fmt.Errorf("invalid token guard reservation scope")
		}
		if nativeGuard && info.RelayFormat == types.RelayFormatClaude {
			req, ok := info.Request.(*dto.ClaudeRequest)
			if !ok || req == nil {
				return types.PriceData{}, fmt.Errorf("native guard requires a Messages request")
			}
			// Apply the reservation budget only to the guard's estimate, not
			// to the native request forwarded by the adaptor.
			estimated := *req
			maxTokens := uint(outputTokens)
			estimated.MaxTokens = &maxTokens
			body, err := common.Marshal(&estimated)
			if err != nil {
				return types.PriceData{}, err
			}
			preConsumedQuota, err = nativeGuardHold(publicationSnapshot, publicationSnapshot.AllowedChannelIDs[0], promptTokens, body, false)
			if err != nil {
				return types.PriceData{}, err
			}
			if preConsumedQuota < 0 {
				return types.PriceData{}, fmt.Errorf("native guard reservation exceeds supported quota")
			}
		} else {
			units := make(map[string]int64, len(publicationSnapshot.BillingDimensions))
			for _, dim := range publicationSnapshot.BillingDimensions {
				units[dim] = 0
			}
			units["input_tokens"] = int64(max(promptTokens, common.PreConsumedQuota))
			units["output_tokens"] = int64(outputTokens)
			_, hold, err := model.ZTAPIFrozenGuardQuote(publicationSnapshot, publicationSnapshot.AllowedChannelIDs[0], units)
			if err != nil {
				return types.PriceData{}, err
			}
			if hold < 0 || hold > int64(math.MaxInt) {
				return types.PriceData{}, fmt.Errorf("guard reservation exceeds supported quota")
			}
			preConsumedQuota = int(hold)
		}
	}
	if !operation_setting.GetQuotaSetting().EnableFreeModelPreConsume {
		// if model price or ratio is 0, do not pre-consume quota
		if groupRatioInfo.GroupRatio == 0 {
			preConsumedQuota = 0
			freeModel = true
		} else if usePrice {
			if modelPrice == 0 {
				preConsumedQuota = 0
				freeModel = true
			}
		} else {
			if modelRatio == 0 {
				preConsumedQuota = 0
				freeModel = true
			}
		}
	}

	priceData := types.PriceData{
		FreeModel:            freeModel,
		ModelPrice:           modelPrice,
		ModelRatio:           modelRatio,
		CompletionRatio:      completionRatio,
		GroupRatioInfo:       groupRatioInfo,
		UsePrice:             usePrice,
		CacheRatio:           cacheRatio,
		ImageRatio:           imageRatio,
		AudioRatio:           audioRatio,
		AudioCompletionRatio: audioCompletionRatio,
		CacheCreationRatio:   cacheCreationRatio,
		CacheCreation5mRatio: cacheCreationRatio5m,
		CacheCreation1hRatio: cacheCreationRatio1h,
		QuotaToPreConsume:    preConsumedQuota,
	}

	if common.DebugEnabled {
		logger.LogDebug(c, "model_price_helper result: %s", priceData.ToSetting())
	}
	info.PriceData = priceData
	return priceData, nil
}

const defaultPreConsumeOutputTokens = 4096

func reservesTextOutput(info *relaycommon.RelayInfo) bool {
	if snapshot := info.ZTAPIPublicationSnapshot; snapshot != nil {
		switch snapshot.Modality {
		case model.ZTAPIModalityEmbedding, model.ZTAPIModalityImage, model.ZTAPIModalityVideo:
			return false
		}
	}
	switch info.RelayMode {
	case relayconstant.RelayModeEmbeddings, relayconstant.RelayModeModerations, relayconstant.RelayModeRerank,
		relayconstant.RelayModeImagesGenerations, relayconstant.RelayModeImagesEdits,
		relayconstant.RelayModeAudioSpeech, relayconstant.RelayModeAudioTranscription, relayconstant.RelayModeAudioTranslation:
		return false
	}
	switch info.Request.(type) {
	case *dto.EmbeddingRequest, *dto.GeminiEmbeddingRequest, *dto.GeminiBatchEmbeddingRequest,
		*dto.ImageRequest, *dto.AudioRequest, *dto.RerankRequest:
		return false
	}
	return true
}

func estimateTextReservationTokens(request dto.Request, prompt, output int) (int, int, error) {
	// The controller can supply fast metadata when tokenization is disabled.
	// Read the protocol budget directly, without changing the settlement
	// fallback input estimate or forwarding a different output limit.
	switch r := request.(type) {
	case interface {
		EstimatePreConsumeTokens(defaultOutput int) (extraInput, output int, err error)
	}:
		extra, limit, err := r.EstimatePreConsumeTokens(defaultPreConsumeOutputTokens)
		if err != nil {
			return 0, 0, err
		}
		if extra == math.MaxInt || prompt > math.MaxInt-extra {
			return 0, 0, fmt.Errorf("input token estimate exceeds supported range")
		}
		prompt += extra
		output = limit
	case *dto.ClaudeRequest:
		var limit uint
		for _, value := range []*uint{r.MaxTokens, r.MaxTokensToSample} {
			if value != nil {
				limit = max(limit, *value)
			}
		}
		if limit > uint(math.MaxInt) {
			return 0, 0, fmt.Errorf("output token limit exceeds supported range")
		}
		output = max(output, int(limit))
	}
	if output == 0 {
		output = defaultPreConsumeOutputTokens
	}
	return prompt, output, nil
}

func validReservationAmount(value float64) bool {
	return value >= 0 && !math.IsInf(value, 0)
}

func checkReservationQuota(quota float64) error {
	if !validReservationAmount(quota) || quota >= float64(uint(math.MaxInt)+1) {
		return fmt.Errorf("reservation exceeds supported quota")
	}
	return nil
}

// ModelPriceHelperPerCall 按次/按量计费的 PriceHelper (MJ、Task)
func ModelPriceHelperPerCall(c *gin.Context, info *relaycommon.RelayInfo) (types.PriceData, error) {
	groupRatioInfo := HandleGroupRatio(c, info)

	// A ZTAPI video model is priced by its frozen media contract. The durable
	// reservation replaces this quota before anything is pre-consumed, and
	// these models are deliberately absent from the legacy ratio table, so
	// falling through to it refused every customer's video as unpriced.
	if snapshot := info.ZTAPIPublicationSnapshot; snapshot != nil && !info.IsChannelTest &&
		snapshot.Modality == model.ZTAPIModalityVideo {
		return types.PriceData{UsePrice: true, GroupRatioInfo: groupRatioInfo}, nil
	}

	modelPrice, success := ratio_setting.GetModelPrice(info.OriginModelName, true)
	usePrice := success
	var modelRatio float64

	if !success {
		defaultPrice, ok := ratio_setting.GetDefaultModelPriceMap()[info.OriginModelName]
		if ok {
			modelPrice = defaultPrice
			usePrice = true
		} else {
			var ratioSuccess bool
			var matchName string
			modelRatio, ratioSuccess, matchName = ratio_setting.GetModelRatio(info.OriginModelName)
			acceptUnsetRatio := false
			if info.UserSetting.AcceptUnsetRatioModel {
				acceptUnsetRatio = true
			}
			if !ratioSuccess && !acceptUnsetRatio {
				return types.PriceData{}, modelPriceNotConfiguredError(matchName, info.UserId)
			}
		}
	}

	var quota int
	freeModel := false

	if usePrice {
		quota = int(modelPrice * common.QuotaPerUnit * groupRatioInfo.GroupRatio)
		if !operation_setting.GetQuotaSetting().EnableFreeModelPreConsume {
			if groupRatioInfo.GroupRatio == 0 || modelPrice == 0 {
				quota = 0
				freeModel = true
			}
		}
	} else {
		// 按量计费：以模型倍率的一半作为预扣额度
		quota = int(modelRatio / 2 * common.QuotaPerUnit * groupRatioInfo.GroupRatio)
		modelPrice = -1
		if !operation_setting.GetQuotaSetting().EnableFreeModelPreConsume {
			if groupRatioInfo.GroupRatio == 0 || modelRatio == 0 {
				quota = 0
				freeModel = true
			}
		}
	}

	priceData := types.PriceData{
		FreeModel:      freeModel,
		ModelPrice:     modelPrice,
		ModelRatio:     modelRatio,
		UsePrice:       usePrice,
		Quota:          quota,
		GroupRatioInfo: groupRatioInfo,
	}
	return priceData, nil
}

func HasModelBillingConfig(modelName string) bool {
	if _, ok := ratio_setting.GetModelPrice(modelName, false); ok {
		return true
	}
	if _, ok, _ := ratio_setting.GetModelRatio(modelName); ok {
		return true
	}
	if billing_setting.GetBillingMode(modelName) != billing_setting.BillingModeTieredExpr {
		return false
	}
	expr, ok := billing_setting.GetBillingExpr(modelName)
	return ok && strings.TrimSpace(expr) != ""
}

func modelPriceHelperTiered(c *gin.Context, info *relaycommon.RelayInfo, promptTokens, estimatedCompletionTokens int, groupRatioInfo types.GroupRatioInfo) (types.PriceData, error) {
	exprStr, ok := billing_setting.GetBillingExpr(info.OriginModelName)
	if !ok {
		return types.PriceData{}, fmt.Errorf("model %s is configured as tiered_expr but has no billing expression", info.OriginModelName)
	}

	requestInput, err := ResolveIncomingBillingExprRequestInput(c, info)
	if err != nil {
		return types.PriceData{}, err
	}

	rawCost, trace, err := billingexpr.RunExprWithRequest(exprStr, billingexpr.TokenParams{
		P:   float64(promptTokens),
		C:   float64(estimatedCompletionTokens),
		Len: float64(promptTokens),
	}, requestInput)
	if err != nil {
		return types.PriceData{}, fmt.Errorf("model %s tiered expr run failed: %w", info.OriginModelName, err)
	}

	// Expression coefficients are $/1M tokens prices; convert to quota the same way per-call billing does.
	quotaBeforeGroup := rawCost / 1_000_000 * common.QuotaPerUnit
	groupedQuota := quotaBeforeGroup * groupRatioInfo.GroupRatio
	if !validReservationAmount(quotaBeforeGroup) || !validReservationAmount(groupRatioInfo.GroupRatio) {
		return types.PriceData{}, fmt.Errorf("invalid tiered token reservation quota")
	}
	if err := checkReservationQuota(math.Round(groupedQuota)); err != nil {
		return types.PriceData{}, err
	}
	preConsumedQuota := billingexpr.QuotaRound(groupedQuota)

	freeModel := false
	if !operation_setting.GetQuotaSetting().EnableFreeModelPreConsume {
		if groupRatioInfo.GroupRatio == 0 {
			preConsumedQuota = 0
			freeModel = true
		}
	}

	exprHash := billingexpr.ExprHashString(exprStr)
	snapshot := &billingexpr.BillingSnapshot{
		BillingMode:               billing_setting.BillingModeTieredExpr,
		ModelName:                 info.OriginModelName,
		ExprString:                exprStr,
		ExprHash:                  exprHash,
		GroupRatio:                groupRatioInfo.GroupRatio,
		EstimatedPromptTokens:     promptTokens,
		EstimatedCompletionTokens: estimatedCompletionTokens,
		EstimatedQuotaBeforeGroup: quotaBeforeGroup,
		EstimatedQuotaAfterGroup:  preConsumedQuota,
		EstimatedTier:             trace.MatchedTier,
		QuotaPerUnit:              common.QuotaPerUnit,
		ExprVersion:               billingexpr.ExprVersion(exprStr),
	}
	info.TieredBillingSnapshot = snapshot
	info.BillingRequestInput = &requestInput

	priceData := types.PriceData{
		FreeModel:         freeModel,
		GroupRatioInfo:    groupRatioInfo,
		QuotaToPreConsume: preConsumedQuota,
	}

	logger.LogDebug(c, "model_price_helper_tiered result: model=%s preConsume=%d quotaBeforeGroup=%.2f groupRatio=%.2f tier=%s", info.OriginModelName, preConsumedQuota, quotaBeforeGroup, groupRatioInfo.GroupRatio, trace.MatchedTier)

	info.PriceData = priceData
	return priceData, nil
}
