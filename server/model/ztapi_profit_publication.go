package model

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/types"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const ztapiProfitSnapshotPolicy = "verified_net_profit_v1"

// The original reviewed snapshot is the procurement/protocol authority. The
// signed envelope authorizes only replacement retail buckets, never a route,
// procurement source or modality change. Readers reconstruct the entire row.
type ztapiProfitPublicationEvidence struct {
	BaseID        int64               `json:"base_id"`
	BaseUpdatedAt int64               `json:"base_updated_at"`
	PreviousID    int64               `json:"previous_id"`
	Version       uint64              `json:"version"`
	IssuedAt      int64               `json:"issued_at"`
	OperatorID    int                 `json:"operator_id"`
	FXPolicyID    int64               `json:"fx_policy_id"`
	FX            string              `json:"fx"`
	BaseSHA256    string              `json:"base_sha256"`
	Buckets       []ZTAPIProfitBucket `json:"buckets"`
}

func ztapiProfitPublicationMAC(raw string) (string, error) {
	key, err := hex.DecodeString(os.Getenv("ZTAPI_PROFIT_PUBLICATION_HMAC"))
	if err != nil || len(key) != 32 {
		return "", ErrZTAPIProfitPricing
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("ztapi:verified-profit-publication:v1\x00"))
	mac.Write([]byte(raw))
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func ztapiProfitBaseSHA(base ZTAPIModelPublicationSnapshot) string {
	// Include the fields intentionally hidden from public JSON as well.
	raw, _ := json.Marshal([]any{base, base.SourceModel, base.EnabledGroups, base.AllowedChannelIDs, base.VerificationIDs,
		base.XcloudCostSourceID, base.QianxingCostSourceID, base.QianxingRetailSnapshotID})
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

func verifiedZTAPIProfitSnapshot(db *gorm.DB, row *ZTAPIModelPublicationSnapshot) (*ZTAPIModelPublicationSnapshot, *ztapiProfitPublicationEvidence, error) {
	if row.PricePolicy != ztapiProfitSnapshotPolicy || len(row.ProfitEvidenceJSON) == 0 || len(row.ProfitEvidenceJSON) > 65536 {
		return nil, nil, ErrZTAPIProfitPricing
	}
	mac, err := ztapiProfitPublicationMAC(row.ProfitEvidenceJSON)
	if err != nil || !hmac.Equal([]byte(mac), []byte(row.ProfitEvidenceMAC)) {
		return nil, nil, ErrZTAPIProfitPricing
	}
	var proof ztapiProfitPublicationEvidence
	if json.Unmarshal([]byte(row.ProfitEvidenceJSON), &proof) != nil || proof.BaseID <= 0 || proof.PreviousID < proof.BaseID || proof.Version == 0 || proof.OperatorID <= 0 || proof.IssuedAt <= 0 || proof.FXPolicyID <= 0 {
		return nil, nil, ErrZTAPIProfitPricing
	}
	var base ZTAPIModelPublicationSnapshot
	if err := db.First(&base, proof.BaseID).Error; err != nil {
		return nil, nil, err
	}
	if base.PricePolicy == ztapiProfitSnapshotPolicy || base.ProfitEvidenceJSON != "" || base.ProfitEvidenceMAC != "" || base.ModelVersion >= proof.Version || base.ModelConfigID != row.ModelConfigID || ztapiProfitBaseSHA(base) != proof.BaseSHA256 {
		return nil, nil, ErrZTAPIProfitPricing
	}
	expected, err := buildZTAPIProfitSnapshot(base, proof)
	if err != nil {
		return nil, nil, err
	}
	expected.ID, expected.ProfitEvidenceJSON, expected.ProfitEvidenceMAC = row.ID, row.ProfitEvidenceJSON, row.ProfitEvidenceMAC
	if expected != *row {
		return nil, nil, ErrZTAPIProfitPricing
	}
	return &base, &proof, nil
}

// VerifiedZTAPIProfitBase exposes the reviewed original only after checking a
// complete signed snapshot. Consumers may reuse the original capability and
// procurement authority; they must not use its retail for new reservations.
func VerifiedZTAPIProfitBase(db *gorm.DB, row *ZTAPIModelPublicationSnapshot) (*ZTAPIModelPublicationSnapshot, error) {
	if db == nil || row == nil {
		return nil, ErrZTAPIProfitPricing
	}
	if row.PricePolicy == NanoPolicy {
		if _, err := nanoPublication(db, row); err != nil {
			return nil, err
		}
		return row, nil
	}
	if row.PricePolicy != ztapiProfitSnapshotPolicy && row.ProfitEvidenceJSON == "" && row.ProfitEvidenceMAC == "" {
		return row, nil
	}
	base, _, err := verifiedZTAPIProfitSnapshot(db, row)
	return base, err
}

func buildZTAPIProfitSnapshot(base ZTAPIModelPublicationSnapshot, proof ztapiProfitPublicationEvidence) (ZTAPIModelPublicationSnapshot, error) {
	row := base
	fx, err := ztapiProfitDecimal(proof.FX)
	if err != nil || len(base.ChannelIDs()) != 1 || base.SaleMultiplier != "1.0000000000" && base.SaleMultiplier != "1" || base.CacheWritePricingMode != "" || base.ImageSaleContractJSON != "" {
		return row, ErrZTAPIProfitPricing
	}
	prefix := base.SourceModel + "/" + base.Protocol + "/channel:" + strconv.Itoa(base.ChannelIDs()[0]) + "/"
	sales := make(map[string]string, len(proof.Buckets))
	costs := make(map[string]decimal.Decimal, len(proof.Buckets))
	for _, bucket := range proof.Buckets {
		key, ok := strings.CutPrefix(bucket.Key, prefix)
		cost, e1 := ztapiProfitDecimal(bucket.CostU)
		sale, e2 := ztapiProfitDecimal(bucket.SaleU)
		_, pass := ZTAPIProfitPercent(cost, sale, fx)
		if !ok || key == "" || sales[key] != "" || e1 != nil || e2 != nil || !sale.Equal(sale.Round(8)) || (!pass && !(cost.IsZero() && sale.IsZero())) || cost.IsZero() != sale.IsZero() {
			return row, ErrZTAPIProfitPricing
		}
		sales[key], costs[key] = sale.String(), cost
	}
	used := 0
	if base.TokenPriceRulesJSON != "" && base.MediaPriceContractJSON == "" {
		var rules []ztapiABFrozenSaleRule
		if json.Unmarshal([]byte(base.TokenPriceRulesJSON), &rules) != nil || len(rules) == 0 {
			return row, ErrZTAPIProfitPricing
		}
		for i := range rules {
			for dim := range rules[i].Sale {
				key := "tier:" + strconv.Itoa(i+1) + "/" + dim
				if sales[key] == "" {
					return row, ErrZTAPIProfitPricing
				}
				rules[i].Sale[dim] = sales[key]
				used++
			}
		}
		raw, err := json.Marshal(rules)
		if err != nil {
			return row, err
		}
		row.TokenPriceRulesJSON = string(raw)
		input, e1 := ztapiProfitDecimal(rules[0].Sale[ZTAPIBillingDimensionInputTokens])
		output, e2 := ztapiProfitDecimal(rules[0].Sale[ZTAPIBillingDimensionOutputTokens])
		if e1 != nil || e2 != nil || !input.IsPositive() || !output.IsPositive() {
			return row, ErrZTAPIProfitPricing
		}
		row.InputPricePerMillion, _ = input.Float64()
		row.OutputPricePerMillion, _ = output.Float64()
		if !decimal.NewFromFloat(row.InputPricePerMillion).Equal(input) || !decimal.NewFromFloat(row.OutputPricePerMillion).Equal(output) {
			return row, ErrZTAPIProfitPricing
		}
		for dim, ratio := range map[string]*float64{
			ZTAPIBillingDimensionCacheRead:    &row.CacheReadRatio,
			ZTAPIBillingDimensionCacheWrite:   &row.CacheCreationRatio,
			ZTAPIBillingDimensionCacheWrite5m: &row.CacheCreation5mRatio,
			ZTAPIBillingDimensionCacheWrite1h: &row.CacheCreation1hRatio,
		} {
			if raw, ok := rules[0].Sale[dim]; ok {
				price, err := ztapiProfitDecimal(raw)
				if err != nil {
					return row, err
				}
				// Explicit zero cache buckets are still governed by the frozen
				// rules. Keep a positive legacy fallback for preconsume guards.
				if price.IsPositive() {
					*ratio, _ = price.DivRound(input, 8).Float64()
					if *ratio <= 0 {
						return row, ErrZTAPIProfitPricing
					}
				}
			}
		}
	} else if base.MediaPriceContractJSON != "" && base.TokenPriceRulesJSON == "" {
		media, err := types.ParseZTAPIMediaPriceContract(base.MediaPriceContractJSON)
		if err != nil || media.Version != 1 || media.Modality != "image" || media.SaleMultiplier != "" {
			return row, ErrZTAPIProfitPricing
		}
		media.Version, media.ProfitFX = 2, fx.String()
		for i := range media.Rules {
			for dim := range media.Rules[i].SaleUSD {
				key := "spec:" + media.Rules[i].ID + "/" + dim
				originalCost, err := ztapiProfitDecimal(media.Rules[i].CostUSD[dim])
				if sales[key] == "" || err != nil || costs[key].LessThan(originalCost) {
					return row, ErrZTAPIProfitPricing
				}
				media.Rules[i].SaleUSD[dim] = sales[key]
				used++
			}
		}
		raw, err := json.Marshal(media)
		if err != nil {
			return row, err
		}
		row.MediaPriceContractJSON, err = types.CanonicalizeZTAPIMediaPriceContract(string(raw))
		if err != nil {
			return row, err
		}
	} else {
		return row, ErrZTAPIProfitPricing
	}
	if used == 0 || used != len(sales) {
		return row, ErrZTAPIProfitPricing
	}
	row.ID, row.ModelVersion, row.CreatedAt, row.PricePolicy = 0, proof.Version, proof.IssuedAt, ztapiProfitSnapshotPolicy
	return row, nil
}

func attachZTAPIProfitGate(ctx context.Context, db *gorm.DB, gate *ZTAPIReferralPriceGateInput) error {
	fxRow, err := CurrentZTAPIFXPolicy(db.WithContext(ctx))
	if err != nil || fxRow == nil {
		return ErrZTAPIProfitPricing
	}
	market, e1 := ztapiProfitDecimal(fxRow.MarketCNYPerUSDT)
	upstream, e2 := ztapiProfitDecimal(fxRow.UpstreamCNYPerUSD)
	if e1 != nil || e2 != nil || !ztapiFXRateInRange(market) || !ztapiFXRateInRange(upstream) {
		return ErrZTAPIProfitPricing
	}
	gate.profitFX = decimal.Max(market, upstream)
	gate.profitSales = map[string]string{}
	items := map[string]ZTAPIReferralPriceGateItem{}
	for _, item := range gate.Items {
		items[item.Key] = item
	}
	var configs []ZTAPIModelConfig
	if err := db.Where("published = ?", true).Find(&configs).Error; err != nil {
		return err
	}
	for _, cfg := range configs {
		var row ZTAPIModelPublicationSnapshot
		if err := db.First(&row, cfg.PublicationSnapshotID).Error; err != nil {
			return err
		}
		if row.PricePolicy != ztapiProfitSnapshotPolicy {
			continue
		}
		_, proof, err := verifiedZTAPIProfitSnapshot(db, &row)
		if err != nil {
			return err
		}
		for _, bucket := range proof.Buckets {
			item, ok := items[bucket.Key]
			if !ok || gate.profitSales[bucket.Key] != "" {
				return ErrZTAPIProfitPricing
			}
			verified, err := ztapiProfitBucket(item, gate.profitFX)
			if err != nil || !ztapiSameDecimal(verified.CostU, bucket.CostU) {
				return ErrZTAPIProfitPricing
			}
			gate.profitSales[bucket.Key] = bucket.SaleU
		}
	}
	return nil
}

// Apply only after the readers with this exact verifier have been deployed.
// Serialize the whole batch with catalogue/FX updates and recheck the envelope
// within the transaction; nothing from the preview is trusted as an input cost.
func ApplyZTAPIProfitPricing(ctx context.Context, db *gorm.DB, operatorID int, fxPolicyID int64, targets []ZTAPIProfitTarget, at time.Time) ([]ZTAPIModelPublicationSnapshot, error) {
	if db == nil || operatorID <= 0 || fxPolicyID <= 0 || len(targets) == 0 || len(targets) > 100 {
		return nil, ErrZTAPIProfitPricing
	}
	if _, err := ztapiProfitPublicationMAC(""); err != nil {
		return nil, err
	}
	targets = append([]ZTAPIProfitTarget(nil), targets...)
	sort.Slice(targets, func(i, j int) bool { return targets[i].ModelConfigID < targets[j].ModelConfigID })
	rows := make([]ZTAPIModelPublicationSnapshot, 0, len(targets))
	err := withZTAPICatalogWriteDB(db.WithContext(ctx), func(tx *gorm.DB) error {
		catalog, err := ReadZTAPIProfitCatalog(ctx, tx, at)
		if err != nil || catalog.Basis.FXPolicyID != fxPolicyID {
			return ErrZTAPIProfitPricing
		}
		fx, err := ztapiProfitDecimal(catalog.Basis.FX)
		if err != nil {
			return err
		}
		for i, target := range targets {
			if target.ModelConfigID <= 0 || i > 0 && targets[i-1].ModelConfigID == target.ModelConfigID {
				return ErrZTAPIProfitPricing
			}
			var cfg ZTAPIModelConfig
			if err := tx.First(&cfg, target.ModelConfigID).Error; err != nil || !cfg.Published || cfg.Version != target.ExpectedVersion || cfg.Version == ^uint64(0) {
				return ErrZTAPIModelVersionConflict
			}
			var current ZTAPIModelPublicationSnapshot
			if err := tx.First(&current, cfg.PublicationSnapshotID).Error; err != nil {
				return err
			}
			base, updatedAt := &current, cfg.UpdatedAt
			if current.PricePolicy == ztapiProfitSnapshotPolicy {
				var prior *ztapiProfitPublicationEvidence
				base, prior, err = verifiedZTAPIProfitSnapshot(tx, &current)
				if err != nil {
					return err
				}
				updatedAt = prior.BaseUpdatedAt
			}
			buckets, err := PreviewZTAPIProfitTarget(catalog.Buckets[cfg.SourceModel], fx, target)
			if err != nil {
				return err
			}
			proof := ztapiProfitPublicationEvidence{BaseID: base.ID, BaseUpdatedAt: updatedAt, PreviousID: current.ID, Version: cfg.Version + 1, IssuedAt: at.Unix(), OperatorID: operatorID, FXPolicyID: fxPolicyID, FX: fx.String(), BaseSHA256: ztapiProfitBaseSHA(*base), Buckets: buckets}
			next, err := buildZTAPIProfitSnapshot(*base, proof)
			if err != nil {
				return err
			}
			body, err := json.Marshal(proof)
			if err != nil {
				return err
			}
			next.ProfitEvidenceJSON = string(body)
			next.ProfitEvidenceMAC, err = ztapiProfitPublicationMAC(next.ProfitEvidenceJSON)
			if err != nil {
				return err
			}
			if err := tx.Create(&next).Error; err != nil {
				return err
			}
			changed := tx.Model(&ZTAPIModelConfig{}).Where("id = ? AND version = ? AND publication_snapshot_id = ?", cfg.ID, cfg.Version, current.ID).Updates(map[string]any{"version": next.ModelVersion, "publication_snapshot_id": next.ID, "updated_at": at.Unix()})
			if changed.Error != nil || changed.RowsAffected != 1 {
				return ErrZTAPIModelVersionConflict
			}
			audit := ZTAPIAuditEvent{Action: "verified_profit_publication", ModelConfigID: cfg.ID, PublicName: next.PublicName, Version: next.ModelVersion, OperatorID: operatorID, CreatedAt: at.Unix(), Payload: fmt.Sprintf(`{"previous_snapshot_id":%d,"new_snapshot_id":%d,"fx_policy_id":%d}`, current.ID, next.ID, fxPolicyID)}
			if err := tx.Create(&audit).Error; err != nil {
				return err
			}
			rows = append(rows, next)
		}
		// Verify the prospective pointer set through the same catalog and
		// referral validators before the transaction can commit.
		prospective, err := ReadZTAPIProfitCatalog(ctx, tx, at)
		if err != nil || prospective.Basis.FXPolicyID != fxPolicyID {
			return ErrZTAPIProfitPricing
		}
		input, blockers, err := ProductionZTAPIReferralReadiness(ctx, tx, at)
		verdict, gateErr := EvaluateZTAPIReferralPriceGate(input.PriceGate)
		if err != nil || len(blockers) != 0 || gateErr != nil || !verdict.Allowed {
			return ErrZTAPIProfitPricing
		}
		publications, err := loadZTAPIQuotedPublications(tx)
		if err != nil {
			return err
		}
		seen := map[int64]bool{}
		for _, pub := range publications {
			if pub.PricePolicy == types.ZTAPITokenQuotaGuardPolicyV1 && !ztapiPublicTokenQuotaGuardEligible(pub) {
				return ErrZTAPIProfitPricing
			}
			seen[pub.SnapshotID] = true
		}
		for _, row := range rows {
			if !seen[row.ID] {
				return ErrZTAPIProfitPricing
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	InvalidateZTAPIAliasCache()
	return rows, nil
}
