package model

import (
	"context"
	"errors"
	"reflect"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"gorm.io/gorm"
)

type ZTAPIRC70CatalogResult struct {
	KimiSnapshotID     int64 `json:"kimi_snapshot_id"`
	KimiPriceSourceID  int64 `json:"kimi_price_source_id"`
	SunburstSnapshotID int64 `json:"sunburst_snapshot_id"`
}

// Both runtime families must support the historical and narrowed contracts
// before this transaction runs. No channel, ability or past snapshot is edited.
func ApplyZTAPIRC70Catalog(ctx context.Context, operator int, preview bool, checkBaseline, stageCost func(*gorm.DB) error) (ZTAPIRC70CatalogResult, error) {
	var result ZTAPIRC70CatalogResult
	if DB == nil || ctx == nil || operator <= 0 || checkBaseline == nil || stageCost == nil {
		return result, errors.New("rc70_missing_transaction_authority")
	}
	rollback := errors.New("rc70_preview_rollback")
	err := withZTAPICatalogWrite(func(tx *gorm.DB) error {
		tx = tx.WithContext(ctx)
		before, err := loadZTAPIActivePublications(tx)
		if err != nil || len(before) != 37 {
			return errors.New("rc70_requires_37_active_models")
		}
		if err := checkBaseline(tx); err != nil {
			return err
		}
		now := common.GetTimestamp()
		if err := rc70AppendKimi(tx, operator, now, &result); err != nil {
			return err
		}
		if err := rc70AppendSunburst(tx, operator, now, &result); err != nil {
			return err
		}
		after, err := loadZTAPIActivePublications(tx)
		if err != nil || len(after) != len(before) {
			return errors.New("rc70_prospective_catalog_invalid")
		}
		quoted, err := loadZTAPIQuotedPublications(tx)
		if err != nil || len(quoted) != 37 {
			return errors.New("rc70_prospective_quoted_catalog_invalid")
		}
		byID := make(map[int]ZTAPIRuntimePublication, len(before))
		for _, row := range before {
			byID[row.ModelConfigID] = row
		}
		for _, row := range after {
			old, ok := byID[row.ModelConfigID]
			if !ok || old.PublicName != row.PublicName || old.SourceModel != row.SourceModel || !reflect.DeepEqual(old.AllowedChannelIDs, row.AllowedChannelIDs) {
				return errors.New("rc70_unapproved_route_change")
			}
			if row.ModelConfigID != 32 && row.ModelConfigID != 120 && !reflect.DeepEqual(old, row) {
				return errors.New("rc70_unapproved_publication_change")
			}
		}
		if err := stageCost(tx); err != nil {
			return err
		}
		if preview {
			return rollback
		}
		return nil
	})
	if preview && errors.Is(err, rollback) {
		return result, nil
	}
	if err == nil {
		invalidateZTAPICatalogCaches()
	}
	return result, err
}

func rc70AppendKimi(tx *gorm.DB, operator int, now int64, result *ZTAPIRC70CatalogResult) error {
	var config ZTAPIModelConfig
	var old ZTAPIModelPublicationSnapshot
	var source, latest ZTAPIModelPriceSource
	if err := tx.First(&config, 32).Error; err != nil {
		return err
	}
	if err := tx.First(&old, 1673).Error; err != nil {
		return err
	}
	if err := tx.First(&source, 1928).Error; err != nil {
		return err
	}
	if err := tx.Where("model_config_id = ?", 32).Order("version DESC, id DESC").First(&latest).Error; err != nil {
		return err
	}
	if !config.Published || config.Version != 13 || config.PublicationSnapshotID != old.ID || old.ModelVersion != config.Version ||
		config.SourceModel != "kimi-k3" || config.PublicNameValue() != "zt-kimi-k3" || old.PriceSourceID != source.ID || source.Version != 5 || latest.ID != source.ID ||
		!reflect.DeepEqual(old.ChannelIDs(), []int{2}) || ztapiValidateYunxinBTierSnapshot20261210(&source, &old) != nil {
		return errors.New("rc70_kimi_baseline_changed")
	}
	ch, physical, err := ztapiResolveChannel2PhysicalTx(tx, config.SourceModel)
	if err != nil {
		return err
	}
	if err := ValidateZTAPIYunxinBTierRoute20261210(config.SourceModel, ch.Id, ch.GetBaseURL(), physical); err != nil {
		return err
	}
	newSource, err := BuildZTAPIYunxinKimiK3CacheSource20261219(operator)
	if err != nil {
		return err
	}
	newSource.CreatedAt = now
	oldQuote, err := BuildZTAPIModelPricePreview(&source)
	if err != nil {
		return err
	}
	newQuote, err := BuildZTAPIModelPricePreview(&newSource)
	if err != nil {
		return err
	}
	for _, dim := range oldQuote.BillingDimensions {
		if oldQuote.SaleUSD[dim] != newQuote.SaleUSD[dim] || oldQuote.CostUSD[dim] != newQuote.CostUSD[dim] {
			return errors.New("rc70_existing_kimi_price_changed")
		}
	}
	if err := tx.Create(&newSource).Error; err != nil {
		return err
	}
	nextConfig := config
	if err := applyZTAPICommercialPreview(&nextConfig, newQuote); err != nil {
		return err
	}
	next := old
	next.ID, next.ModelVersion, next.CreatedAt = 0, config.Version+1, now
	next.PriceSourceID, next.TokenPriceRulesJSON = newSource.ID, newSource.TokenPriceRulesJSON
	next.CacheCreationRatio, next.CacheCreation5mRatio, next.CacheCreation1hRatio = nextConfig.CacheCreationRatio, nextConfig.CacheCreation5mRatio, nextConfig.CacheCreation1hRatio
	if err := ztapiValidateYunxinBTierSnapshot20261210(&newSource, &next); err != nil {
		return err
	}
	if err := tx.Create(&next).Error; err != nil {
		return err
	}
	if err := rc70PublishSnapshot(tx, config, old, next, operator, now, "model.rc70_kimi_cache_20261219", map[string]any{
		"cache_creation_ratio": next.CacheCreationRatio, "cache_creation_5m_ratio": next.CacheCreation5mRatio, "cache_creation_1h_ratio": next.CacheCreation1hRatio,
	}); err != nil {
		return err
	}
	result.KimiSnapshotID, result.KimiPriceSourceID = next.ID, newSource.ID
	return nil
}

func rc70AppendSunburst(tx *gorm.DB, operator int, now int64, result *ZTAPIRC70CatalogResult) error {
	if err := checkZTAPIYunxinImageFullTierChannel20261211(tx); err != nil {
		return err
	}
	const source = "gpt-image-2.5-sunburst"
	_, original, err := types.BuildZTAPIYunxinImageMultiRefProtocol20261211(source)
	if err != nil {
		return err
	}
	config, old, err := loadZTAPIYunxinImageUpgradeBaseline20261211(tx, source, original, "rc70_sunburst_baseline_changed")
	if err != nil {
		return err
	}
	if config.ID != 120 || config.Version != 4 || old.ID != 1726 || old.PriceSourceID != 1951 {
		return errors.New("rc70_sunburst_baseline_changed")
	}
	_, narrowed, err := types.BuildZTAPISunburstLandscapeProtocol20261219()
	if err != nil {
		return err
	}
	next := old
	next.ID, next.ModelVersion, next.CreatedAt, next.ImageProtocolContractJSON = 0, config.Version+1, now, narrowed
	if err := tx.Create(&next).Error; err != nil {
		return err
	}
	if err := rc70PublishSnapshot(tx, config, old, next, operator, now, "model.rc70_sunburst_landscape_20261219", map[string]any{}); err != nil {
		return err
	}
	result.SunburstSnapshotID = next.ID
	return nil
}

func rc70PublishSnapshot(tx *gorm.DB, config ZTAPIModelConfig, old, next ZTAPIModelPublicationSnapshot, operator int, now int64, action string, values map[string]any) error {
	values["publication_snapshot_id"], values["version"] = next.ID, next.ModelVersion
	res := tx.Model(&ZTAPIModelConfig{}).Where("id = ? AND version = ? AND publication_snapshot_id = ? AND published = ?", config.ID, config.Version, old.ID, true).UpdateColumns(values)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return ErrZTAPIModelVersionConflict
	}
	return tx.Create(&ZTAPIAuditEvent{Action: action, ModelConfigID: config.ID, PublicName: old.PublicName, Version: next.ModelVersion, OperatorID: operator, CreatedAt: now,
		Payload: common.MapToJsonStr(map[string]any{"authority": "S-70.4 owner-approved 2026-12-19", "old_snapshot_id": old.ID, "new_snapshot_id": next.ID, "price_source_id": next.PriceSourceID, "paid_calls": 0})}).Error
}
