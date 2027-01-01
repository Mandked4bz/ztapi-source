package model

import (
	"errors"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/shopspring/decimal"
)

const ZTAPIPricePolicyYunxinImage20261211 ZTAPIPricePolicy = types.ZTAPIYunxinImagePolicy20261211

const ZTAPIWorkbenchImageKeyPrefix = "workbench-image-v1-"
const ZTAPIWorkbenchImageMaxTTL = 10800
const ZTAPIWorkbenchImageMaxQuota = 500000

func IsZTAPIWorkbenchNativeImage(alias string) bool {
	if NanoSKU(alias) {
		return true
	}
	for _, identity := range ztapiYunxinImageIdentities20261211 {
		if alias == identity.public {
			return true
		}
	}
	return false
}

func (token *Token) IsZTAPIWorkbenchImageTask() bool {
	return token != nil && strings.HasPrefix(token.Name, ZTAPIWorkbenchImageKeyPrefix)
}

func (token *Token) ValidZTAPIWorkbenchImageTaskScope(now int64) bool {
	return token.IsZTAPIWorkbenchImageTask() && token.WorkbenchOnly && !token.UnlimitedQuota && token.ModelLimitsEnabled &&
		!token.CrossGroupRetry && token.Group == "default" && IsZTAPIWorkbenchNativeImage(token.ModelLimits) &&
		token.CreatedTime > 0 && token.CreatedTime <= now && token.ExpiredTime > now && token.ExpiredTime-token.CreatedTime <= ZTAPIWorkbenchImageMaxTTL &&
		token.RemainQuota > 0 && token.RemainQuota <= ZTAPIWorkbenchImageMaxQuota
}

type ztapiYunxinImageIdentity struct {
	id     int
	public string
	cell   string
}

const ZTAPIYunxinImage2PublicName = "zt-gp-image-2"
const ZTAPIYunxinImage2Spelling = "zt-gpt-image-2"

// The client spelling is not a published alias or a separate model.
func IsZTAPIYunxinImage2SpellingPublication(id int, publicName, sourceModel, modality, policy string) bool {
	return id == 85 && publicName == ZTAPIYunxinImage2PublicName && sourceModel == "gpt-image-2" &&
		modality == ZTAPIModalityImage && policy == types.ZTAPIYunxinImagePolicy20261211
}

var ztapiYunxinImageIdentities20261211 = map[string]ztapiYunxinImageIdentity{
	"gpt-image-2":            {85, ZTAPIYunxinImage2PublicName, "D18"},
	"gpt-image-2.5-flare":    {119, "zt-gpt-image-2.5-flare", "D17"},
	"gpt-image-2.5-sunburst": {120, "zt-gpt-image-2.5-sunburst", "D16"},
}

func buildZTAPIYunxinImagePrice20261211(source string, configID, operator int) (ZTAPIModelPriceSource, error) {
	identity, ok := ztapiYunxinImageIdentities20261211[source]
	if !ok || identity.id != configID || operator <= 0 {
		return ZTAPIModelPriceSource{}, errors.New("unverified Yunxin image price identity")
	}
	parse := decimal.RequireFromString
	upper, platform := parse("6.72"), parse("6.63")
	discount, retail := parse("0.40"), parse("0.78")
	contract := types.ZTAPIMediaPriceContract{Version: 1, Modality: ZTAPIModalityImage}
	for bucket, benchmark := range types.ZTAPIYunxinImageOfficialTokenPrices20261211() {
		usd := parse(benchmark)
		contract.Rules = append(contract.Rules, types.ZTAPIMediaPriceRule{ID: bucket, Conditions: map[string]string{"token_bucket": bucket},
			BillingUnit: types.ZTAPIMediaBillingUnitUSDPerMillionTokens,
			CostUSD:     map[string]string{bucket: usd.Mul(discount).Mul(upper).Div(platform).RoundCeil(10).String()},
			SaleUSD:     map[string]string{bucket: usd.Mul(retail).String()}, SourceCells: map[string]string{bucket: identity.cell}})
	}
	raw, err := common.Marshal(contract)
	if err != nil {
		return ZTAPIModelPriceSource{}, err
	}
	media, err := types.CanonicalizeZTAPIMediaPriceContract(string(raw))
	if err != nil {
		return ZTAPIModelPriceSource{}, err
	}
	value := ZTAPIModelPriceSource{
		ModelConfigID: configID, SourceModel: source, PricePolicy: string(ZTAPIPricePolicyYunxinImage20261211),
		ResourceType: "pool", SpendTier: "B", QuotationGrade: "B", QuotationCell: identity.cell, OperatorID: operator,
		Currency: "CNY", FXMode: ZTAPIFXModePlatformV1, CNYPerUSD: platform.StringFixed(10),
		PlatformCNYPerUnit: platform.StringFixed(10), UpstreamCNYPerUSD: upper.StringFixed(10), SaleMultiplier: "1.0000000000",
		BillingDimensions: `["input_tokens","output_tokens"]`, MediaPriceContractJSON: media,
		SourceDocumentChecksum: ZTAPIYunxinBTierWorkbook20261210SHA256, QuotationEffectiveAt: ZTAPIYunxinBTierObservedAt20261210,
	}
	clearZTAPIPriceSourceCosts(&value)
	// Scalar prices are previews only; authoritative billing uses the media matrix.
	value.InputPerMillion = parse("5").Mul(discount).Mul(upper).StringFixed(10)
	value.OutputPerMillion = parse("30").Mul(discount).Mul(upper).StringFixed(10)
	return value, nil
}

func BuildZTAPIYunxinImagePriceSource20261211(source string, configID, operator int) (ZTAPIModelPriceSource, error) {
	return buildZTAPIYunxinImagePrice20261211(source, configID, operator)
}

func validateZTAPIYunxinImagePrice20261211(source *ZTAPIModelPriceSource) error {
	if source == nil || source.PricePolicy != string(ZTAPIPricePolicyYunxinImage20261211) {
		return errors.New("missing reviewed Yunxin image price source")
	}
	want, err := buildZTAPIYunxinImagePrice20261211(source.SourceModel, source.ModelConfigID, source.OperatorID)
	if err != nil {
		return err
	}
	if source.MediaPriceContractJSON != want.MediaPriceContractJSON || source.CashMarginBaseSourceID != 0 ||
		!ztapiSameDecimal(source.SaleMultiplier, want.SaleMultiplier) || ztapiABPriceSourceEvidenceMismatch(source, &want) != "" {
		return errors.New("Yunxin image price does not match reviewed cost and retail rates")
	}
	return nil
}

func validateZTAPIYunxinImageSnapshot20261211(source *ZTAPIModelPriceSource, snapshot *ZTAPIModelPublicationSnapshot) error {
	if err := validateZTAPIYunxinImagePrice20261211(source); err != nil {
		return err
	}
	identity := ztapiYunxinImageIdentities20261211[source.SourceModel]
	if snapshot == nil || snapshot.ModelConfigID != identity.id || snapshot.SourceModel != source.SourceModel || snapshot.PublicName != identity.public ||
		snapshot.ProviderFamily != ZTAPIProviderOpenAI || snapshot.Protocol != ZTAPIProtocolOpenAICompatible || !slices.Equal(snapshot.ChannelIDs(), []int{2}) ||
		snapshot.PricePolicy != source.PricePolicy || snapshot.PriceSourceID != source.ID || snapshot.ImageSaleContractJSON != "" ||
		snapshot.VideoProtocolContractJSON != "" || snapshot.MediaPriceContractJSON != source.MediaPriceContractJSON ||
		snapshot.TokenPriceRulesJSON != "" || snapshot.XcloudCostSourceID != 0 || snapshot.CacheWritePricingMode != "" || !ztapiSameDecimal(snapshot.SaleMultiplier, "1") {
		return errors.New("Yunxin image snapshot is outside the verified single-route contract")
	}
	contract, canonical, err := types.ParseZTAPIImageProtocolContract(snapshot.ImageProtocolContractJSON)
	if err != nil || canonical != snapshot.ImageProtocolContractJSON || contract.ProviderModel != source.SourceModel || !types.IsZTAPIYunxinImageUsageProtocol(contract) {
		return errors.New("Yunxin image snapshot lacks the frozen native image protocol")
	}
	return nil
}

func applyZTAPIYunxinImageReference20261211(source string, item *ZTAPIPublicCatalogItem) {
	identity, ok := ztapiYunxinImageIdentities20261211[source]
	if !ok || item.ModelName != identity.public || len(item.PricingRules) != 5 {
		return
	}
	bench := types.ZTAPIYunxinImageOfficialTokenPrices20261211()
	for index := range item.PricingRules {
		rule := &item.PricingRules[index]
		rule.OfficialUSD = ztapiOfficialDimensionsForSale20261107(rule.SaleUSD, bench)
		if rule.OfficialUSD == nil {
			return
		}
	}
	item.OfficialReference = &ZTAPIPublicOfficialReference{URL: "https://developers.openai.com/api/docs/models/" + source,
		Kind: "official_snapshot", CheckedAt: "2026-12-11", OriginalCurrency: "USD", OriginalUnitsPerUSD: "1",
		Note: "\u5b98\u65b9 Standard \u5355\u4ef7\uff1b\u7f13\u5b58\u5206\u6876\u4ec5\u4f5c\u4ef7\u683c\u53c2\u8003\uff0c\u4e0d\u4ee3\u8868\u5df2\u9a8c\u6536\u7f13\u5b58\u80fd\u529b\u3002"}
	if source == "gpt-image-2" {
		item.OfficialReference.Note = "\u5b98\u65b9\u5386\u53f2 Standard \u4ef7\u683c\u5feb\u7167\uff1b\u7f13\u5b58\u5206\u6876\u4ec5\u4f5c\u4ef7\u683c\u53c2\u8003\u3002"
	}
}
