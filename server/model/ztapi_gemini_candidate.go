package model

import (
	"encoding/json"
	"github.com/QuantumNous/new-api/types"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const geminiCandidatePolicy = "qianxing_gemini_candidate_20270101"
const geminiReceiptDigest = "4d1b6f9e9ab9ad6514c46db3a70024bd18ad76ac3390f3c8d82ec09fdb9d459d"

// The quoted cache buckets are ceilings for a pricing stress test only.
// Neither the live meter nor reconciliation accepts a positive cache value.
func geminiRetail(cost ZTAPIModelPriceSource) ZTAPIModelPriceSource {
	cost.PricePolicy = geminiCandidatePolicy
	cost.FXMode = ZTAPIFXModePlatformV1
	sales := map[string]string{}
	for k, v := range map[string]string{"input_tokens": cost.InputPerMillion, "output_tokens": cost.OutputPerMillion, "cache_read": cost.CacheReadPerMillion, "cache_write": cost.CacheWritePerMillion} {
		sales[k] = decimal.RequireFromString(v).Div(decimal.NewFromInt(2)).String()
	}
	raw, _ := json.Marshal([]ztapiABFrozenSaleRule{{Sale: sales}})
	cost.TokenPriceRulesJSON = string(raw)
	return cost
}
func verifyGeminiRetail(s *ZTAPIModelPriceSource) error {
	if !types.IsQianxingGemini(s.SourceModel) || s.SourceDocumentChecksum != geminiReceiptDigest || s.Version != 1 || s.Currency != "CNY" || s.FXMode != ZTAPIFXModePlatformV1 || !ztapiSameDecimal(s.CNYPerUSD, "6.63") || !ztapiSameDecimal(s.SaleMultiplier, "1") || s.MediaPriceContractJSON != "" {
		return ErrZTAPIProfitPricing
	}
	q, e := BuildZTAPIQianxingProcurementSource(s.SourceModel, s.ModelConfigID, s.OperatorID, s.QuotationEffectiveAt, geminiReceiptDigest)
	if e != nil || !ztapiQianxingQuoteMatches(*s, geminiRetail(q)) {
		return ErrZTAPIProfitPricing
	}
	return nil
}
func validateGeminiBase(db *gorm.DB, r *ZTAPIModelPublicationSnapshot, cost *ZTAPIModelPriceSource) error {
	var s ZTAPIModelPriceSource
	if e := db.First(&s, r.PriceSourceID).Error; e != nil {
		return e
	}
	if !types.QianxingGeminiBinding(r.SourceModel, r.PublicName, r.ChannelIDs()) || cost.SourceDocumentChecksum != geminiReceiptDigest || s.SourceModel != r.SourceModel || s.ModelConfigID != r.ModelConfigID || s.OperatorID != cost.OperatorID || s.QuotationEffectiveAt != cost.QuotationEffectiveAt || r.PricePolicy != geminiCandidatePolicy || s.PricePolicy != geminiCandidatePolicy || r.TokenPriceRulesJSON != s.TokenPriceRulesJSON || r.QianxingRetailSnapshotID != 0 || r.MediaPriceContractJSON != "" || r.ImageProtocolContractJSON != "" || r.ImageSaleContractJSON != "" || r.CacheWritePricingMode != "" || r.CacheReadRatio != .05 || r.CacheCreationRatio != 1.25 || !ztapiSameDecimal(r.SaleMultiplier, "1") || verifyGeminiRetail(&s) != nil {
		return ErrZTAPIProfitPricing
	}
	return nil
}
func signedGeminiTariff(base ZTAPIModelPublicationSnapshot, row *ZTAPIModelPublicationSnapshot) bool {
	if row == nil || !types.QianxingGeminiBinding(base.SourceModel, base.PublicName, base.ChannelIDs()) {
		return false
	}
	var proof ztapiProfitPublicationEvidence
	if json.Unmarshal([]byte(row.ProfitEvidenceJSON), &proof) != nil || proof.FX != "7" || len(proof.Buckets) != 4 {
		return false
	}
	source, err := BuildZTAPIQianxingProcurementSource(base.SourceModel, base.ModelConfigID, proof.OperatorID, proof.IssuedAt, geminiReceiptDigest)
	if err != nil {
		return false
	}
	rates := ztapiPriceSourceValues(&source)
	expected := map[string]bool{}
	for _, dimension := range []string{"input_tokens", "output_tokens", "cache_read", "cache_write"} {
		amount, err := decimal.NewFromString(rates[dimension])
		if err != nil || !amount.IsPositive() {
			return false
		}
		cost := amount.DivRound(decimal.New(663, -2), 16)
		retail := amount.Div(decimal.NewFromInt(2))
		pct, ok := ZTAPIProfitPercent(cost, retail, decimal.NewFromInt(7))
		if !ok {
			return false
		}
		key := base.SourceModel + "/" + base.Protocol + "/channel:15/tier:1/" + dimension
		for _, b := range proof.Buckets {
			if b.Key == key && b.CostU == cost.String() && b.SaleU == retail.String() && b.MeetsFloor && b.ProfitPct == pct.String() {
				expected[key] = true
			}
		}
	}
	if len(expected) != 4 {
		return false
	}
	return base.PricePolicy == geminiCandidatePolicy && row.TokenPriceRulesJSON == base.TokenPriceRulesJSON && row.InputPricePerMillion == base.InputPricePerMillion && row.OutputPricePerMillion == base.OutputPricePerMillion
}
