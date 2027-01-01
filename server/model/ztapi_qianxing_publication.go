package model

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/types"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const ztapiQianxingProductionOrigin = "https://fast.qianxing.pro"

func ztapiQianxingPublicName(source string) string {
	if types.IsQianxingGemini(source) || types.IsZTAPIQianxingCodexModel(source) {
		return "zt-" + source
	}
	if !types.IsZTAPIQianxingClaudeModel(source) {
		return ""
	}
	switch source {
	case "claude-fable-5-1":
		return "zt-" + source
	case "claude-opus-4-6", "claude-opus-4-7", "claude-opus-4-8",
		"claude-opus-5-5", "claude-sonnet-4-6", "claude-opus-5-6", "claude-sonnet-5-6":
		i := strings.LastIndexByte(source, '-')
		return "zt-" + source[:i] + "." + source[i+1:]
	default:
		return "zt-" + source
	}
}

func ValidateZTAPIQianxingFrozenRoute(public, source, physical, origin string, channelID int, routes []int, retailID, costID int64) bool {
	return public != "" && public == ztapiQianxingPublicName(source) && physical == source &&
		strings.TrimRight(origin, "/") == ztapiQianxingProductionOrigin &&
		channelID > 8 && (types.IsQianxingGemini(source) == (channelID == types.QianxingGeminiChannel)) && (!types.IsZTAPIQianxingClaude56(source) || channelID == 14) && slices.Equal(routes, []int{channelID}) && retailID > 0 && costID > 0 && costID != retailID
}

// Keep legacy policy checks on the immutable publication that originally
// authorized these prices, never on a caller-supplied set of replacement rates.
func ztapiQianxingRetailSnapshot(db *gorm.DB, row *ZTAPIModelPublicationSnapshot) (*ZTAPIModelPublicationSnapshot, error) {
	if row.PricePolicy == ztapiProfitSnapshotPolicy || row.ProfitEvidenceJSON != "" || row.ProfitEvidenceMAC != "" {
		base, _, err := verifiedZTAPIProfitSnapshot(db, row)
		if err != nil {
			return nil, err
		}
		return ztapiQianxingRetailSnapshot(db, base)
	}
	newRetail := types.IsZTAPIQianxingClaude56(row.SourceModel) || types.IsQianxingGemini(row.SourceModel)
	if row.QianxingCostSourceID == 0 && row.QianxingRetailSnapshotID == 0 && !newRetail {
		return row, nil
	}
	if db == nil || (!newRetail && row.QianxingRetailSnapshotID <= 0) || row.QianxingCostSourceID <= 0 ||
		row.XcloudCostSourceID != 0 || !validZTAPISnapshotPricing(row) {
		return nil, errors.New("invalid Qianxing publication binding")
	}
	var retail ZTAPIModelPublicationSnapshot
	if !newRetail {
		if err := db.First(&retail, row.QianxingRetailSnapshotID).Error; err != nil {
			return nil, err
		}
		if !sameZTAPIQianxingRetail(row, &retail) {
			return nil, errors.New("Qianxing publication differs from original frozen retail")
		}
	}
	routes := row.ChannelIDs()
	if len(routes) != 1 {
		return nil, errors.New("Qianxing publication requires a single route")
	}
	var channel Channel
	if err := db.Select("id", "type", "base_url", "ztapi_managed", "ztapi_family", "ztapi_key_ciphertext", "models", "model_mapping").
		First(&channel, routes[0]).Error; err != nil {
		return nil, err
	}
	if !channel.ZTAPIManaged || channel.ZTAPIKeyCiphertext == "" || channel.Type != constant.ChannelTypeOpenAI ||
		channel.ZTAPIFamily != ztapiLegacyFamilyForProvider(row.ProviderFamily) || channel.BaseURL == nil || !slices.Contains(strings.Split(channel.Models, ","), row.SourceModel) ||
		!ValidateZTAPIQianxingFrozenRoute(row.PublicName, row.SourceModel, ztapiQianxingPhysicalModel(channel.GetModelMapping(), row.SourceModel),
			*channel.BaseURL, channel.Id, routes, row.PriceSourceID, row.QianxingCostSourceID) {
		return nil, errors.New("Qianxing publication has an unapproved channel binding")
	}
	var cost ZTAPIModelPriceSource
	if err := db.First(&cost, row.QianxingCostSourceID).Error; err != nil {
		return nil, err
	}
	if err := validateZTAPIQianxingCostSource(row, &cost); err != nil {
		return nil, err
	}
	if newRetail {
		if types.IsQianxingGemini(row.SourceModel) {
			return row, validateGeminiBase(db, row, &cost)
		}
		if err := validateZTAPIClaude56Publication(db, row, &cost); err != nil {
			return nil, err
		}
		return row, nil
	}
	return &retail, nil
}

func sameZTAPIQianxingRetail(current, retail *ZTAPIModelPublicationSnapshot) bool {
	if retail.ID <= 0 || current.ID == retail.ID || retail.QianxingCostSourceID != 0 || retail.QianxingRetailSnapshotID != 0 ||
		current.PublicName != ztapiQianxingPublicName(current.SourceModel) {
		return false
	}
	proposed := *current
	if proposed.SourceModel == "gpt-6.3-astra" {
		if retail.SourceModel != "gpt-6.2-astra" || retail.PublicName != "zt-gpt-6.2-astra" || proposed.ModelConfigID == retail.ModelConfigID {
			return false
		}
		proposed.SourceModel, proposed.PublicName, proposed.ModelConfigID = retail.SourceModel, retail.PublicName, retail.ModelConfigID
	} else if proposed.ModelVersion <= retail.ModelVersion {
		return false
	}
	proposed.ID, proposed.ModelVersion = retail.ID, retail.ModelVersion
	proposed.CreatedAt, proposed.IdentityUpdatedAt = retail.CreatedAt, retail.IdentityUpdatedAt
	proposed.AllowedChannelIDs, proposed.XcloudCostSourceID = retail.AllowedChannelIDs, retail.XcloudCostSourceID
	proposed.QianxingCostSourceID, proposed.QianxingRetailSnapshotID = 0, 0
	return proposed == *retail
}

func ztapiQianxingPhysicalModel(raw, source string) string {
	if raw == "" {
		return source
	}
	var mapping map[string]string
	if json.Unmarshal([]byte(raw), &mapping) != nil {
		return ""
	}
	if mapped := mapping[source]; mapped != "" {
		return mapped
	}
	return source
}

func validateZTAPIQianxingCostSource(row *ZTAPIModelPublicationSnapshot, cost *ZTAPIModelPriceSource) error {
	invalid := errors.New("invalid frozen Qianxing procurement quote")
	fx, err := decimal.NewFromString(cost.PlatformCNYPerUnit)
	if err != nil || !fx.Equal(decimal.RequireFromString("6.63")) || cost.ModelConfigID != row.ModelConfigID ||
		cost.SourceModel != row.SourceModel || cost.PricePolicy != types.ZTAPIQianxingCostPolicy20261215 ||
		cost.OperatorID <= 0 || cost.QuotationEffectiveAt <= 0 || cost.Currency != "CNY" || cost.MediaPriceContractJSON != "" ||
		!ztapiPriceSourceChecksumPattern.MatchString(cost.SourceDocumentChecksum) {
		return invalid
	}
	expected, err := BuildZTAPIQianxingProcurementSource(row.SourceModel, row.ModelConfigID, cost.OperatorID,
		cost.QuotationEffectiveAt, cost.SourceDocumentChecksum)
	if err != nil || !ztapiQianxingQuoteMatches(*cost, expected) ||
		(expected.SpendTier == types.QianxingGeminiGroup && (row.ProviderFamily != ZTAPIProviderGoogle || row.Protocol != ZTAPIProtocolOpenAICompatible)) ||
		(expected.SpendTier == "codex" && row.ProviderFamily != ZTAPIProviderOpenAI) ||
		(expected.SpendTier == "claude-max" && row.ProviderFamily != ZTAPIProviderAnthropic) {
		return invalid
	}
	return nil
}
