package model

import (
	"encoding/json"
	"errors"
	"slices"

	"github.com/QuantumNous/new-api/types"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const (
	ztapiClaude56Policy       ZTAPIPricePolicy = "qianxing_claude56_78_20261224"
	ztapiClaude56LaunchAction                  = "model.qianxing_claude56_20261224"
	ztapiClaude56Proof                         = "300663fbf68e2f3040640cfebd72432ebbb25b5d2f98dc5808538e37f97998b3"
)

// This is a new, independently quoted model, not a reprice of a historical
// Yunxin snapshot. Keep its retail source separate from the procurement row.
func ztapiClaude56Retail(source string, configID, operatorID int, at int64) (ZTAPIModelPriceSource, error) {
	if !types.IsZTAPIQianxingClaude56(source) {
		return ZTAPIModelPriceSource{}, errors.New("not a Claude 5.6 launch model")
	}
	q, err := BuildZTAPIQianxingProcurementSource(source, configID, operatorID, at, ztapiClaude56Proof)
	if err != nil {
		return q, err
	}
	q.PricePolicy = string(ztapiClaude56Policy)
	q.FXMode = ZTAPIFXModePlatformV1
	base := ztapiQianxingBaseQuote(source)[0]
	prices := map[string]string{"input_tokens": base.input, "output_tokens": base.output, "cache_read": base.read, "cache_write_5m": base.write, "cache_write_1h": base.longWrite}
	for k, v := range prices {
		prices[k] = decimal.RequireFromString(v).Mul(decimal.RequireFromString("0.78")).StringFixed(10)
	}
	raw, err := json.Marshal([]ztapiABFrozenSaleRule{{Sale: prices}})
	q.TokenPriceRulesJSON = string(raw)
	return q, err
}

func validateZTAPIClaude56Retail(s *ZTAPIModelPriceSource) error {
	expected, err := ztapiClaude56Retail(s.SourceModel, s.ModelConfigID, s.OperatorID, s.QuotationEffectiveAt)
	if err != nil || !ztapiQianxingQuoteMatches(*s, expected) || s.SourceDocumentChecksum != ztapiClaude56Proof ||
		s.PricePolicy != expected.PricePolicy || s.FXMode != expected.FXMode || s.Currency != "CNY" || !ztapiSameDecimal(s.CNYPerUSD, "6.63") ||
		!ztapiSameDecimal(s.PlatformCNYPerUnit, "6.63") || !ztapiSameDecimal(s.SaleMultiplier, "1") || s.MediaPriceContractJSON != "" || s.QuotationCell != "" || s.Version != 1 {
		return errors.New("invalid Claude 5.6 retail evidence")
	}
	return nil
}

func validateZTAPIClaude56Publication(db *gorm.DB, row *ZTAPIModelPublicationSnapshot, cost *ZTAPIModelPriceSource) error {
	invalid := errors.New("invalid Claude 5.6 publication")
	if row.QianxingRetailSnapshotID != 0 || row.PricePolicy != string(ztapiClaude56Policy) || row.Protocol != ZTAPIProtocolOpenAICompatible ||
		row.ProviderFamily != ZTAPIProviderAnthropic || !slices.Equal(row.Groups(), []string{"default"}) || !slices.Equal(row.ChannelIDs(), []int{14}) ||
		row.CacheReadRatio != .05 || row.CacheCreationRatio != 1.25 || row.CacheCreation5mRatio != 1.25 || row.CacheCreation1hRatio != 2 ||
		row.ImageRatio != 1 || row.AudioRatio != 1 || row.AudioCompletionRatio != 1 || !ztapiSameDecimal(row.SaleMultiplier, "1") ||
		row.CacheWritePricingMode != "" || row.MediaPriceContractJSON != "" || row.ImageSaleContractJSON != "" || row.ImageProtocolContractJSON != "" ||
		cost.SourceDocumentChecksum != ztapiClaude56Proof || !ztapiSameDecimal(cost.CNYPerUSD, "6.63") || !ztapiSameDecimal(cost.SaleMultiplier, "1") {
		return invalid
	}
	var retail ZTAPIModelPriceSource
	if err := db.First(&retail, row.PriceSourceID).Error; err != nil {
		return err
	}
	if retail.ModelConfigID != row.ModelConfigID || retail.SourceModel != row.SourceModel || retail.TokenPriceRulesJSON != row.TokenPriceRulesJSON ||
		retail.OperatorID != cost.OperatorID || retail.QuotationEffectiveAt != cost.QuotationEffectiveAt || validateZTAPIClaude56Retail(&retail) != nil {
		return invalid
	}
	preview, err := BuildZTAPIModelPricePreview(&retail)
	if err != nil || !ztapiStoredPriceMatchesPreview(row.InputPricePerMillion, preview.InputSaleUSDPerMillion) ||
		!ztapiStoredPriceMatchesPreview(row.OutputPricePerMillion, preview.OutputSaleUSDPerMillion) {
		return invalid
	}
	return nil
}
