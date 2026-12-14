package model

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

func ZTAPIStabilityPrimary20261211(source string) int {
	switch source {
	case "claude-fable-5-1", "claude-haiku-5-5":
		return 4
	}
	return 0
}

func ztapiStabilityYunxinOnlyGPT20261211(source string) bool {
	switch source {
	case "gpt-6.2-astra", "gpt-6.2-sol", "gpt-6.1-terra":
		return true
	}
	return false
}

func ztapiRetiredClaudeXcloudPrimary20261211(source string) bool {
	switch source {
	case "claude-opus-4-6", "claude-opus-4-7", "claude-opus-4-8", "claude-sonnet-4-6", "claude-sonnet-5":
		return true
	}
	return false
}

func ztapiStabilityDualPair20261211(source string, routes []int) bool {
	primary := ZTAPIStabilityPrimary20261211(source)
	return primary != 0 && len(routes) == 2 && slices.Contains(routes, 2) && slices.Contains(routes, primary)
}

func ZTAPIUsesXcloudAlternateCost(source string, routes []int) bool {
	return ztapiStabilityDualPair20261211(source, routes) ||
		(source == "claude-haiku-5-5" && slices.Equal(routes, []int{4}))
}

func ValidateZTAPIYunxinBTierPublicationRoute20261211(source string, routes []int, channelID int, baseURL, physical string) error {
	if len(routes) == 1 && routes[0] == 2 && channelID == 2 {
		return ValidateZTAPIYunxinBTierRoute20261210(source, channelID, baseURL, physical)
	}
	if !ZTAPIUsesXcloudAlternateCost(source, routes) || !slices.Contains(routes, channelID) {
		return errors.New("yunxin_b_tier_publication_route_mismatch")
	}
	if channelID == 2 {
		return ValidateZTAPIYunxinBTierRoute20261210(source, channelID, baseURL, physical)
	}
	return ValidateZTAPIXcloudRoute20261128(source, channelID, baseURL, physical)
}

// Keep the customer retail source unchanged; bind and check a separate purchase quote.
func validateZTAPIStabilityAlternatePrice20261211(db *gorm.DB, snapshot *ZTAPIModelPublicationSnapshot) error {
	if snapshot.XcloudCostSourceID == 0 {
		return nil
	}
	if snapshot.PricePolicy != string(ZTAPIPricePolicyYunxinBTier20261210) ||
		!ZTAPIUsesXcloudAlternateCost(snapshot.SourceModel, snapshot.ChannelIDs()) || snapshot.XcloudCostSourceID == snapshot.PriceSourceID {
		return errors.New("unexpected Xcloud alternate purchase quote")
	}
	var price ZTAPIModelPriceSource
	if err := db.First(&price, snapshot.XcloudCostSourceID).Error; err != nil {
		return err
	}
	return ValidateZTAPIStabilityAlternatePrice20261211(snapshot.ModelConfigID, snapshot.SourceModel, snapshot.TokenPriceRulesJSON, &price)
}

func ztapiStabilityRetailSourceQuery20261211(tx *gorm.DB, config *ZTAPIModelConfig) *gorm.DB {
	query := tx.Where("model_config_id = ? AND price_policy <> ?", config.ID, types.ZTAPIQianxingCostPolicy20261215)
	if ZTAPIStabilityPrimary20261211(config.SourceModel) == 4 {
		// An unpublished model no longer points at its previous snapshot. Keep
		// historical cost-only bindings out of automatic retail selection too.
		alternateIDs := tx.Model(&ZTAPIModelPublicationSnapshot{}).Select("xcloud_cost_source_id").
			Where("model_config_id = ? AND source_model = ? AND public_name = ? AND price_policy = ? AND xcloud_cost_source_id > 0",
				config.ID, config.SourceModel, config.PublicNameValue(), ZTAPIPricePolicyYunxinBTier20261210)
		query = query.Where("id NOT IN (?)", alternateIDs)
	}
	return query.Order("version DESC, id DESC")
}

func ValidateZTAPIStabilityAlternatePrice20261211(config int, source, retail string, price *ZTAPIModelPriceSource) error {
	group, known := ZTAPIXcloudChannelGroup20261128(ZTAPIStabilityPrimary20261211(source))
	if !known || price == nil || price.ModelConfigID != config || price.SourceModel != source || price.SpendTier != group ||
		price.PricePolicy != string(ZTAPIPricePolicyXcloud20261128) || ValidateZTAPIModelPriceSource(price) != nil {
		return errors.New("Xcloud alternate price source does not bind the exact supplier group")
	}
	var rules []ztapiABFrozenSaleRule
	if common.RejectDuplicateJsonObjectMembers(strings.NewReader(retail)) != nil || common.UnmarshalJsonStr(retail, &rules) != nil || len(rules) == 0 {
		return errors.New("retail price tiers unavailable")
	}
	_, dimensions, cashCosts, err := ztapiXcloudSourceQuotes20261128(source, group)
	if err != nil {
		return err
	}
	if !slices.Equal(dimensions, []string{"cache_read", "cache_write_1h", "cache_write_5m", "input_tokens", "output_tokens"}) {
		return errors.New("Xcloud alternate quote must contain all five Claude billing dimensions")
	}
	for _, rule := range rules {
		for _, dim := range dimensions {
			cost := cashCosts[dim]
			floor, floorErr := ZTAPIXcloudRetailFloor20261128(cost)
			value, parseErr := decimal.NewFromString(rule.Sale[dim])
			if floorErr != nil || parseErr != nil || value.LessThan(floor) {
				return fmt.Errorf("existing retail does not cover Xcloud billing dimension %s", dim)
			}
		}
	}
	return nil
}

// Vision is a catalog declaration for these exact published identities, not a
// claim that their individual supplier routes have been live-tested.
var ztapiVisionPublicAliases20261211 = map[string]string{
	"claude-opus-5-5":         "zt-claude-opus-5.5",
	"claude-opus-5":           "zt-claude-opus-5",
	"claude-opus-4-8":         "zt-claude-opus-4.8",
	"claude-opus-4-7":         "zt-claude-opus-4.7",
	"claude-opus-4-6":         "zt-claude-opus-4.6",
	"claude-sonnet-5-5":       "zt-claude-sonnet-5.5",
	"claude-sonnet-5":         "zt-claude-sonnet-5",
	"claude-sonnet-4-6":       "zt-claude-sonnet-4.6",
	"claude-haiku-5-5":        "zt-claude-haiku-5.5",
	"claude-fable-5":          "zt-claude-fable-5",
	"claude-fable-5-1":        "zt-claude-fable-5-1",
	"claude-fable-5-2":        "zt-claude-fable-5-2",
	"gpt-6.2-astra":           "zt-gpt-6.2-astra",
	"gpt-6.2-sol":             "zt-gpt-6.2-sol",
	"gpt-6.1-terra":           "zt-gpt-6.1-terra",
	"gpt-6.1-sol":             "zt-gpt-6.1-sol",
	"gpt-6-astra":             "zt-gpt-6-astra",
	"gpt-6-sol":               "zt-gpt-6-sol",
	"gpt-6-luna":              "zt-gpt-6-luna",
	"gpt-5.6-terra":           "zt-gpt-5.6-terra",
	"gpt-5.6-sol":             "zt-gpt-5.6-sol",
	"gpt-5.6-luna":            "zt-gpt-5.6-luna",
	"kimi-k3.1-pro":           "zt-kimi-k3.1-pro",
	"kimi-k3.1-pro-highspeed": "zt-kimi-k3.1-pro-highspeed",
	"kimi-k3":                 "zt-kimi-k3",
	"glm-5.3":                 "zt-glm-5.3",
	"glm-5.3-flash":           "zt-glm-5.3-flash",
}

func (p ZTAPIRuntimePublication) supportsVision20261211() bool {
	alias, declared := ztapiVisionPublicAliases20261211[p.SourceModel]
	return declared && p.Modality == ZTAPIModalityText && alias == p.PublicName
}

func (p ZTAPIRuntimePublication) VisionInlineInputChannelIDs() []int {
	if !p.supportsVision20261211() {
		return nil
	}
	return slices.Clone(p.AllowedChannelIDs)
}
