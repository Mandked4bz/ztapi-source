//go:build s89offline

package model

import (
	"encoding/json"
	"github.com/QuantumNous/new-api/types"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"os"
	"strings"
	"time"
)

// Isolated fixture only. Never sign with real environment material.
func SeedOfflineNano(db *gorm.DB, source string) error {
	return SeedOfflineNanoAt(db, source, "0.08")
}

func SeedOfflineNanoAt(db *gorm.DB, source, rawSaleUSD string) error {
	spec, ok := DefaultNanoSquareSpec(rawSaleUSD)
	if !ok {
		return ErrZTAPIProfitPricing
	}
	return SeedOfflineNanoSpecs(db, source, []NanoVerifiedSpec{spec})
}

func SeedOfflineNanoSpecs(db *gorm.DB, source string, specs []NanoVerifiedSpec) error {
	alias := "zt-" + source
	normalized, specsOK := NormalizeNanoVerifiedSpecs(specs)
	if db == nil || db.Dialector.Name() != "sqlite" || os.Getenv("ZTAPI_PROFIT_PUBLICATION_HMAC") != strings.Repeat("4c", 32) || !NanoSKU(alias) || !specsOK {
		return ErrZTAPIProfitPricing
	}
	if err := db.AutoMigrate(&NanoReceipt{}, &NanoGate{}); err != nil {
		return err
	}
	at := time.Now().Unix()
	cfg := ZTAPIModelConfig{SourceModel: source, PublicName: &alias, Family: ZTAPIModelFamilyGemini, Protocol: ZTAPIProtocolOpenAICompatible, ProviderFamily: ZTAPIProviderGoogle, EnabledGroups: `["default"]`, Version: 1, CreatedAt: at, UpdatedAt: at}
	if e := db.Create(&cfg).Error; e != nil {
		return e
	}
	c := ZTAPIModelPriceSource{ModelConfigID: cfg.ID, SourceModel: source, PricePolicy: NanoPolicy, Currency: "CNY", SpendTier: "nano-banana-pro", ImageUnitCost: "0.2", BillingDimensions: `["image_count"]`, PlatformCNYPerUnit: "6.63", SaleMultiplier: "1", SourceDocumentChecksum: nanoProof, Version: 1, OperatorID: 1, QuotationEffectiveAt: at, CreatedAt: at}
	if e := db.Create(&c).Error; e != nil {
		return e
	}
	s := ZTAPIModelPublicationSnapshot{ModelConfigID: cfg.ID, ModelVersion: 1, SourceModel: source, PublicName: alias, Protocol: cfg.Protocol, ProviderFamily: cfg.ProviderFamily, EnabledGroups: cfg.EnabledGroups, AllowedChannelIDs: "[16]", PriceSourceID: c.ID, PricePolicy: NanoPolicy, SaleMultiplier: "1", CreatedAt: at}
	evidence, evOK := nanoEvidenceForSpecs(&s, normalized)
	if !evOK {
		return ErrZTAPIProfitPricing
	}
	s.ProfitEvidenceJSON = evidence
	var e error
	s.ProfitEvidenceMAC, e = ztapiProfitPublicationMAC(s.ProfitEvidenceJSON)
	if e != nil {
		return e
	}
	if e = db.Create(&s).Error; e != nil {
		return e
	}
	if e = db.Create(&NanoGate{Public: alias}).Error; e != nil {
		return e
	}
	InvalidateZTAPIAliasCache()
	return db.Model(&cfg).Updates(map[string]any{"published": true, "publication_snapshot_id": s.ID}).Error
}

func SeedOfflineGemini(db *gorm.DB, source string) error {
	if db == nil || db.Dialector.Name() != "sqlite" || os.Getenv("ZTAPI_PROFIT_PUBLICATION_HMAC") != strings.Repeat("4c", 32) || !types.IsQianxingGemini(source) {
		return ErrZTAPIProfitPricing
	}
	at := time.Now().Unix()
	alias := "zt-" + source
	cfg := ZTAPIModelConfig{SourceModel: source, PublicName: &alias, Family: ZTAPIModelFamilyGemini, Protocol: ZTAPIProtocolOpenAICompatible, ProviderFamily: ZTAPIProviderGoogle, EnabledGroups: `["default"]`, Version: 1, CreatedAt: at, UpdatedAt: at}
	if e := db.Create(&cfg).Error; e != nil {
		return e
	}
	cost, e := BuildZTAPIQianxingProcurementSource(source, cfg.ID, 1, at, geminiReceiptDigest)
	if e != nil {
		return e
	}
	retail := geminiRetail(cost)
	if e = db.Create(&retail).Error; e != nil {
		return e
	}
	if e = db.Create(&cost).Error; e != nil {
		return e
	}
	p, e := BuildZTAPIModelPricePreview(&retail)
	if e != nil {
		return e
	}
	input, _ := decimal.RequireFromString(p.InputSaleUSDPerMillion).Float64()
	output, _ := decimal.RequireFromString(p.OutputSaleUSDPerMillion).Float64()
	base := ZTAPIModelPublicationSnapshot{ModelConfigID: cfg.ID, ModelVersion: 1, SourceModel: source, PublicName: alias, Protocol: cfg.Protocol, ProviderFamily: cfg.ProviderFamily, EnabledGroups: cfg.EnabledGroups, AllowedChannelIDs: "[15]", PriceSourceID: retail.ID, QianxingCostSourceID: cost.ID, PricePolicy: geminiCandidatePolicy, SaleMultiplier: "1", TokenPriceRulesJSON: retail.TokenPriceRulesJSON, InputPricePerMillion: input, OutputPricePerMillion: output, CacheReadRatio: .05, CacheCreationRatio: 1.25, CacheCreation5mRatio: 1.25, CacheCreation1hRatio: 1.25, ImageRatio: 1, AudioRatio: 1, AudioCompletionRatio: 1, CreatedAt: at}
	if e = db.Create(&base).Error; e != nil {
		return e
	}
	if e = db.First(&base, base.ID).Error; e != nil {
		return e
	}
	if _, e = ztapiQianxingRetailSnapshot(db, &base); e != nil {
		return e
	}
	proof := ztapiProfitPublicationEvidence{BaseID: base.ID, BaseUpdatedAt: at, PreviousID: base.ID, Version: 2, IssuedAt: at, OperatorID: 1, FXPolicyID: 1, FX: "7", BaseSHA256: ztapiProfitBaseSHA(base)}
	for _, k := range p.BillingDimensions {
		c := decimal.RequireFromString(ztapiPriceSourceValues(&cost)[k]).DivRound(decimal.RequireFromString("6.63"), 16)
		s := decimal.RequireFromString(p.SaleUSD[k])
		pct, pass := ZTAPIProfitPercent(c, s, decimal.NewFromInt(7))
		if !pass {
			return ErrZTAPIProfitPricing
		}
		proof.Buckets = append(proof.Buckets, ZTAPIProfitBucket{Key: source + "/" + cfg.Protocol + "/channel:15/tier:1/" + k, CostU: c.String(), SaleU: s.String(), ProfitPct: pct.String(), MeetsFloor: pass})
	}
	next, e := buildZTAPIProfitSnapshot(base, proof)
	if e != nil {
		return e
	}
	raw, e := json.Marshal(proof)
	if e != nil {
		return e
	}
	next.ProfitEvidenceJSON = string(raw)
	next.ProfitEvidenceMAC, e = ztapiProfitPublicationMAC(string(raw))
	if e != nil {
		return e
	}
	if e = db.Create(&next).Error; e != nil {
		return e
	}
	if e = db.First(&next, next.ID).Error; e != nil {
		return e
	}
	if _, _, e = verifiedZTAPIProfitSnapshot(db, &next); e != nil {
		return e
	}
	if !signedGeminiTariff(base, &next) {
		return ErrZTAPIProfitPricing
	}
	if e = db.Model(&cfg).Updates(map[string]any{"published": true, "version": 2, "publication_snapshot_id": next.ID}).Error; e != nil {
		return e
	}
	InvalidateZTAPIAliasCache()
	return nil
}
