package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/types"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

func BuildZTAPIQianxingReferralTransition(ctx context.Context, tx *gorm.DB, old ZTAPIReferralCostAttestation,
	preHash string, preKeys []string, now time.Time) (transition, final ZTAPIReferralCostAttestation, err error) {
	return buildZTAPIQianxingReferralTransition(ctx, tx, old, preHash, preKeys, now, 16)
}
func BuildZTAPIClaude56ReferralTransition(ctx context.Context, tx *gorm.DB, old ZTAPIReferralCostAttestation,
	preHash string, preKeys []string, now time.Time) (transition, final ZTAPIReferralCostAttestation, err error) {
	return buildZTAPIQianxingReferralTransition(ctx, tx, old, preHash, preKeys, now, 18)
}
func buildZTAPIQianxingReferralTransition(ctx context.Context, tx *gorm.DB, old ZTAPIReferralCostAttestation, preHash string, preKeys []string, now time.Time, expected int) (transition, final ZTAPIReferralCostAttestation, err error) {
	if old.Version != 1 || old.CatalogSHA256 != preHash || !slices.Equal(old.PriceGate.RequiredKeys, preKeys) ||
		old.VerifiedAt <= 0 || old.VerifiedAt > now.Unix() || old.ExpiresAt <= now.Unix() || old.TransitionCatalogSHA256 != "" ||
		!old.PlatformFeeKnown || old.FinanceCapability != "referral-v1" {
		return transition, final, errors.New("Qianxing transition requires an exact and current old attestation")
	}
	if verdict, checkErr := EvaluateZTAPIReferralPriceGate(old.PriceGate); checkErr != nil || !verdict.Allowed {
		return transition, final, errors.New("old attestation does not pass referral policy")
	}
	hash, keys, err := ZTAPIReferralCatalogIdentity(ctx, tx)
	if err != nil {
		return transition, final, err
	}
	var rows []ZTAPIModelPublicationSnapshot
	if err = tx.Where("id IN (SELECT publication_snapshot_id FROM ztapi_model_configs WHERE published = ?) AND qianxing_cost_source_id > 0", true).Find(&rows).Error; err != nil {
		return transition, final, err
	}
	if len(rows) != expected || (expected == 18 && len(keys) != len(preKeys)+10) || hash == preHash {
		return transition, final, errors.New("Qianxing target attestation catalog is not the approved change")
	}
	items := make(map[string]ZTAPIReferralPriceGateItem, len(keys))
	for _, item := range old.PriceGate.Items {
		items[item.Key] = item
	}
	for _, row := range rows {
		if expected == 18 && !types.IsZTAPIQianxingClaude56(row.SourceModel) {
			continue
		}
		var costSource ZTAPIModelPriceSource
		if err = tx.First(&costSource, row.QianxingCostSourceID).Error; err != nil {
			return transition, final, err
		}
		fresh, err := ztapiQianxingReferralItems(row, costSource)
		if err != nil {
			return transition, final, err
		}
		for _, item := range fresh {
			items[item.Key] = item
		}
	}
	gate := old.PriceGate
	gate.RequiredKeys, gate.Items = keys, make([]ZTAPIReferralPriceGateItem, 0, len(keys))
	for _, key := range keys {
		item, ok := items[key]
		if !ok {
			return transition, final, fmt.Errorf("missing validated supplier cost for %s", key)
		}
		gate.Items = append(gate.Items, item)
	}
	if verdict, err := EvaluateZTAPIReferralPriceGate(gate); err != nil || !verdict.Allowed {
		return transition, final, fmt.Errorf("target attestation fails referral margin: %v", verdict.BlockedReasons)
	}
	transition = old
	transition.TransitionCatalogSHA256, transition.TransitionPriceGate = hash, &gate
	transition.TransitionExpiresAt = min(old.ExpiresAt, now.Add(30*time.Minute).Unix())
	final = old
	final.CatalogSHA256, final.PriceGate = hash, gate
	return transition, final, nil
}

func ztapiQianxingReferralItems(row ZTAPIModelPublicationSnapshot, source ZTAPIModelPriceSource) ([]ZTAPIReferralPriceGateItem, error) {
	base := ztapiQianxingBaseQuote(row.SourceModel)
	routes := row.ChannelIDs()
	ratio := decimal.RequireFromString("0.20")
	isGemini := source.SpendTier == types.QianxingGeminiGroup
	if isGemini {
		ratio = decimal.RequireFromString("0.80")
	} else if source.SpendTier == "claude-max" {
		ratio = decimal.RequireFromString("1.40")
	}
	fx := decimal.RequireFromString("6.63")
	var retail []ztapiABFrozenSaleRule
	if len(routes) != 1 || json.Unmarshal([]byte(row.TokenPriceRulesJSON), &retail) != nil || len(retail) != len(base) ||
		len(base) == 0 || !ztapiSameDecimal(row.SaleMultiplier, "1") {
		return nil, errors.New("Qianxing bound retail does not match supplier tiers")
	}
	out := make([]ZTAPIReferralPriceGateItem, 0, 8)
	for tier, rule := range retail {
		if (len(base) == 2 && !slices.Equal(rule.Conditions, []string{ztapiQianxingCodexConditions[tier]})) ||
			(len(base) == 1 && len(rule.Conditions) != 0) {
			return nil, fmt.Errorf("retail and supplier context tiers disagree for %s", row.PublicName)
		}
		b := base[tier]
		price := map[string]string{"input_tokens": b.input, "output_tokens": b.output, "cache_read": b.read}
		if len(base) == 2 {
			// Unexpected nonzero TTL still fails receipt admission; attestation
			// nevertheless uses the costlier supplier tier, never zero cost.
			price["cache_write"] = b.longWrite
		} else if isGemini {
			price["cache_write"] = b.write
		} else {
			price["cache_write_5m"], price["cache_write_1h"] = b.write, b.longWrite
		}
		if len(price) != len(rule.Sale) {
			return nil, fmt.Errorf("missing retail billing dimensions for %s", row.PublicName)
		}
		for dimension, sale := range rule.Sale {
			p, ok := price[dimension]
			if !ok {
				return nil, fmt.Errorf("unpriced dimension on %s: %s", row.PublicName, dimension)
			}
			cash := decimal.RequireFromString(p).Mul(ratio).DivRound(fx, 16)
			if !isGemini {
				cash = cash.RoundCeil(10)
			}
			out = append(out, ZTAPIReferralPriceGateItem{
				Key:             fmt.Sprintf("%s/%s/channel:%d/tier:%d/%s", row.SourceModel, row.Protocol, routes[0], tier+1, dimension),
				CustomerRevenue: sale, SupplierCostUpperBound: cash.String(), UsageUpperBound: "1",
				BonusRate: "0.05", GroupMultiplier: "1", CashMultiplier: "1", PlatformFee: "0",
				Evidence:          fmt.Sprintf("Qianxing formal account and metered supplier evidence SHA-256 %s; source %d", source.SourceDocumentChecksum, source.ID),
				ModelMappingKnown: true, CostKnown: true, UsageKnown: true, PlatformFeeKnown: true,
			})
		}
	}
	return out, nil
}
