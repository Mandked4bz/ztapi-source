package controller

import (
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type ztapiAdminModelListItem struct {
	ztapiModelProjection
	AllowedChannelIDs []int `json:"allowed_channel_ids"`
	*ztapiAdminFrozenPricingField
}

type ztapiAdminFrozenPricingField struct {
	FrozenPricing  *ztapiAdminFrozenPricing  `json:"frozen_pricing"`
	ProfitBuckets  []model.ZTAPIProfitBucket `json:"profit_buckets,omitempty"`
	Health24h      *float64                  `json:"profit_health_24h,omitempty"`
	Consumption24h *string                   `json:"profit_consumption_24h_u,omitempty"`
}

type ztapiProfitUsage struct {
	PublicModel string
	Charged     int64
}

type ztapiProfitHealth struct {
	PublicModel string
	Total       int64
	Success     int64
}

func adminProfitMetrics(db *gorm.DB, names []string, now int64) (map[string]string, map[string]float64) {
	usage, health := map[string]string{}, map[string]float64{}
	if len(names) == 0 {
		return usage, health
	}
	var observed []ztapiProfitUsage
	// RefundedQuota includes the unused reservation, not only a post-settlement refund.
	if db.Model(&model.ZTAPIRequestSettlement{}).Select("public_model, SUM(charged_quota) AS charged").Where("public_model IN ? AND status = ? AND created_at >= ? AND created_at < ?", names, model.ZTAPISettlementSettled, time.Unix(now-86400, 0).UTC(), time.Unix(now, 0).UTC()).Group("public_model").Scan(&observed).Error == nil {
		if common.QuotaPerUnit > 0 {
			for _, name := range names {
				usage[name] = "0"
			}
			for _, r := range observed {
				if r.Charged >= 0 {
					usage[r.PublicModel] = decimal.NewFromInt(r.Charged).DivRound(decimal.NewFromFloat(common.QuotaPerUnit), 6).String()
				}
			}
		}
	}
	var samples []ztapiProfitHealth
	if db.Model(&model.ZTAPIHealthEvent{}).Select("public_model, COUNT(*) AS total, SUM(CASE WHEN result = 'success' THEN 1 ELSE 0 END) AS success").Where("public_model IN ? AND source = ? AND result IN ? AND completed_at >= ? AND completed_at < ?", names, "real", []string{"success", "failure"}, now-86400, now).Group("public_model").Scan(&samples).Error == nil {
		for _, r := range samples {
			if r.Total > 0 {
				health[r.PublicModel] = float64(r.Success) / float64(r.Total)
			}
		}
	}
	return usage, health
}

type ztapiAdminFrozenPricing struct {
	Basis  string                       `json:"basis"`
	Input  *ztapiAdminTokenPriceCompare `json:"input"`
	Output *ztapiAdminTokenPriceCompare `json:"output"`
}

type ztapiAdminTokenPriceCompare struct {
	CostU                 string `json:"cost_u_per_million"`
	SaleU                 string `json:"sale_u_per_million"`
	GrossAfterBonusU      string `json:"gross_after_5pct_credit_bonus_u_per_million"`
	GrossAfterReferralPct string `json:"gross_after_5pct_referral_pct"`
}

func canReadAdminProcurement(c *gin.Context) bool {
	return common.HasAdminPermission(c.GetInt("role"), common.PermissionFinanceRead)
}

func loadAdminFrozenSources(db *gorm.DB, ids []int64) map[int64]model.ZTAPIModelPriceSource {
	result := make(map[int64]model.ZTAPIModelPriceSource)
	var sources []model.ZTAPIModelPriceSource
	if len(ids) == 0 || db.Where("id IN ?", ids).Find(&sources).Error != nil {
		return result
	}
	for _, source := range sources {
		result[source.ID] = source
	}
	return result
}

func adminFrozenBasePricing(source model.ZTAPIModelPriceSource, modelID int, sourceModel, rules string, inputSale, outputSale float64) *ztapiAdminFrozenPricing {
	// Do not flatten tiered, media, or conditional prices to a single rate.
	noRules := func(value string) bool {
		value = strings.TrimSpace(value)
		return value == "" || value == "[]"
	}
	if source.ID <= 0 || source.ModelConfigID != modelID || source.SourceModel != sourceModel ||
		!noRules(rules) || !noRules(source.TokenPriceRulesJSON) || source.MediaPriceContractJSON != "" {
		return nil
	}
	modality := model.ZTAPIModelModality(sourceModel)
	if modality != model.ZTAPIModalityText && modality != model.ZTAPIModalityEmbedding {
		return nil
	}
	preview, err := model.BuildZTAPIModelPricePreview(&source)
	if err != nil {
		return nil
	}
	compare := func(dimension string, saleRate float64) *ztapiAdminTokenPriceCompare {
		cost, costErr := decimal.NewFromString(preview.CostUSD[dimension])
		previewSale, saleErr := decimal.NewFromString(preview.SaleUSD[dimension])
		if costErr != nil || saleErr != nil || !finitePositive(saleRate) {
			return nil
		}
		sale := decimal.NewFromFloat(saleRate)
		if !sale.Round(8).Equal(previewSale.Round(8)) {
			return nil
		}
		// A 5% credit bonus grants 1.05 credits per paid unit; it is not a fee.
		net := sale.DivRound(decimal.New(105, -2), 10)
		referralMargin := sale.Mul(decimal.New(95, -2)).Sub(cost).Mul(decimal.NewFromInt(100)).DivRound(sale, 6)
		return &ztapiAdminTokenPriceCompare{
			CostU: cost.String(), SaleU: sale.String(), GrossAfterBonusU: net.Sub(cost).StringFixed(10),
			GrossAfterReferralPct: referralMargin.StringFixed(6),
		}
	}
	pricing := &ztapiAdminFrozenPricing{
		Basis: "frozen_quote_not_actual", Input: compare(model.ZTAPIBillingDimensionInputTokens, inputSale),
		Output: compare(model.ZTAPIBillingDimensionOutputTokens, outputSale),
	}
	if pricing.Input == nil && pricing.Output == nil {
		return nil
	}
	return pricing
}

func adminModelSnapshots(db *gorm.DB, configs []model.ZTAPIModelConfig) map[int64]model.ZTAPIModelPublicationSnapshot {
	ids := make([]int64, 0, len(configs))
	for _, config := range configs {
		if config.Published && config.PublicationSnapshotID > 0 {
			ids = append(ids, config.PublicationSnapshotID)
		}
	}
	result := make(map[int64]model.ZTAPIModelPublicationSnapshot)
	var snapshots []model.ZTAPIModelPublicationSnapshot
	if len(ids) == 0 || db.Where("id IN ?", ids).Find(&snapshots).Error != nil {
		return result
	}
	for _, snapshot := range snapshots {
		result[snapshot.ID] = snapshot
	}
	return result
}

func adminSnapshotMatches(config model.ZTAPIModelConfig, snapshot model.ZTAPIModelPublicationSnapshot) bool {
	return config.Published && snapshot.ID > 0 && config.PublicationSnapshotID == snapshot.ID &&
		snapshot.ModelConfigID == config.ID && snapshot.ModelVersion == config.Version && snapshot.SourceModel == config.SourceModel &&
		snapshot.PublicName == config.PublicNameValue() && snapshot.Protocol == config.Protocol && snapshot.ProviderFamily == config.ProviderFamily
}

type ztapiAdminChannelListItem struct {
	*model.Channel
	ztapiAdminChannelMetrics
}

type ztapiAdminChannelMetrics struct {
	ActiveOnlineModelCount *int                   `json:"active_online_model_count"`
	SuccessSampleCount24h  *int64                 `json:"success_sample_count_24h"`
	SuccessRate24h         *float64               `json:"success_rate_24h"`
	CurrentCost            *ztapiAdminChannelCost `json:"current_cost,omitempty"`
}

type ztapiAdminChannelCost struct {
	// A linked request debit is not a verified channel unit price.
	VerifiedUnitCostU   *string                            `json:"verified_unit_cost_u"`
	EstimatedBasePrices map[string]ztapiAdminFrozenPricing `json:"estimated_base_prices"`
}

func adminChannelList(c *gin.Context, channels []*model.Channel, now int64) []ztapiAdminChannelListItem {
	items := make([]ztapiAdminChannelListItem, 0, len(channels))
	if len(channels) == 0 {
		return items
	}
	ids := make([]int, 0, len(channels))
	for _, channel := range channels {
		ids = append(ids, channel.Id)
	}
	var observed []struct {
		ChannelID int
		Result    string
		Count     int64
	}
	healthOK := model.DB.WithContext(c.Request.Context()).Model(&model.ZTAPIHealthEvent{}).
		Select("channel_id, result, COUNT(*) AS count").
		Where("channel_id IN ? AND source = ? AND result IN ? AND completed_at >= ? AND completed_at < ?",
			ids, "real", []string{"success", "failure"}, now-adminLogDefaultRangeSeconds, now).
		Group("channel_id, result").Scan(&observed).Error == nil
	type outcomes struct{ total, success int64 }
	stats := make(map[int]outcomes, len(ids))
	for _, row := range observed {
		s := stats[row.ChannelID]
		s.total += row.Count
		if row.Result == "success" {
			s.success += row.Count
		}
		stats[row.ChannelID] = s
	}

	// Active means currently published and enabled for at least one approved
	// group on this channel. It is not an independent live channel probe.
	db := model.DB.WithContext(c.Request.Context())
	var abilities []model.Ability
	pubs, pubErr := model.ListZTAPIActiveRuntimePublications()
	catalogOK := pubErr == nil && db.Select("channel_id", "model", "group").Where("channel_id IN ? AND enabled = ?", ids, true).Find(&abilities).Error == nil
	bySource := make(map[string]model.ZTAPIRuntimePublication, len(pubs))
	for _, pub := range pubs {
		bySource[pub.SourceModel] = pub
	}
	active := make(map[int]map[string]model.ZTAPIRuntimePublication, len(ids))
	for _, ability := range abilities {
		pub, ok := bySource[ability.Model]
		if !ok || !slices.Contains(pub.AllowedChannelIDs, ability.ChannelId) || !slices.Contains(pub.Groups, ability.Group) {
			continue
		}
		if active[ability.ChannelId] == nil {
			active[ability.ChannelId] = make(map[string]model.ZTAPIRuntimePublication)
		}
		active[ability.ChannelId][pub.PublicName] = pub
	}
	readCost := canReadAdminProcurement(c)
	var sources map[int64]model.ZTAPIModelPriceSource
	if readCost && catalogOK {
		var sourceIDs []int64
		for _, channel := range channels {
			if channel.Status != common.ChannelStatusEnabled {
				continue
			}
			for _, pub := range active[channel.Id] {
				if len(pub.AllowedChannelIDs) == 1 && pub.PriceSourceID > 0 {
					sourceIDs = append(sourceIDs, pub.PriceSourceID)
				}
			}
		}
		sources = loadAdminFrozenSources(db, sourceIDs)
	}
	for _, channel := range channels {
		item := ztapiAdminChannelListItem{Channel: channel}
		if healthOK {
			s := stats[channel.Id]
			item.SuccessSampleCount24h = &s.total
			if s.total != 0 {
				rate := float64(s.success) / float64(s.total)
				item.SuccessRate24h = &rate
			}
		}
		if catalogOK {
			count := 0
			if channel.Status == common.ChannelStatusEnabled {
				count = len(active[channel.Id])
			}
			item.ActiveOnlineModelCount = &count
		}
		if readCost {
			item.CurrentCost = &ztapiAdminChannelCost{}
			if catalogOK && channel.Status == common.ChannelStatusEnabled {
				for name, pub := range active[channel.Id] {
					if pricing := adminFrozenBasePricing(sources[pub.PriceSourceID], pub.ModelConfigID, pub.SourceModel,
						pub.TokenPriceRulesJSON, pub.InputPricePerMillion, pub.OutputPricePerMillion); len(pub.AllowedChannelIDs) == 1 && pricing != nil {
						if item.CurrentCost.EstimatedBasePrices == nil {
							item.CurrentCost.EstimatedBasePrices = make(map[string]ztapiAdminFrozenPricing)
						}
						item.CurrentCost.EstimatedBasePrices[name] = *pricing
					}
				}
			}
		}
		items = append(items, item)
	}
	return items
}
