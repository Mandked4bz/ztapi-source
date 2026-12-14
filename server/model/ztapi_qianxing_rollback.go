package model

import (
	"context"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// RollbackZTAPIQianxingLaunch restores the pre-flip publication pointers. It
// retains both generations and channel credentials for existing frozen holds.
// The caller must stage the reverse referral attestation before commit.
func RollbackZTAPIQianxingLaunch(ctx context.Context, evidence string, operatorID int, expected map[string]int64, check func(*gorm.DB) error) error {
	if DB == nil || ctx == nil || !ztapiPriceSourceChecksumPattern.MatchString(evidence) || operatorID <= 0 || len(expected) != 37 || check == nil {
		return errors.New("missing Qianxing rollback authority")
	}
	err := withZTAPICatalogWrite(func(tx *gorm.DB) error {
		tx = tx.WithContext(ctx)
		var configs []ZTAPIModelConfig
		if err := tx.Where("published = ?", true).Find(&configs).Error; err != nil {
			return err
		}
		if len(configs) != len(expected) {
			return errors.New("Qianxing rollback active catalog drift")
		}
		for _, config := range configs {
			if expected[config.PublicNameValue()] != config.PublicationSnapshotID || config.PublicationSnapshotID <= 0 {
				return errors.New("Qianxing rollback snapshot drift")
			}
		}
		var events []ZTAPIAuditEvent
		if err := tx.Where("action = ?", "model.qianxing_launch_20261215").Order("id ASC").Limit(18).Find(&events).Error; err != nil {
			return err
		}
		if len(events) != 17 {
			return errors.New("Qianxing rollback transition records incomplete")
		}
		now := common.GetTimestamp()
		for _, event := range events {
			var proof struct {
				Before   int64  `json:"previous_snapshot_id"`
				After    int64  `json:"snapshot_id"`
				CostID   int64  `json:"cost_source_id"`
				RetailID int64  `json:"retail_snapshot_id"`
				Digest   string `json:"credential_evidence_sha256"`
			}
			if common.DecodeJsonStrict(strings.NewReader(event.Payload), &proof) != nil || proof.Digest != evidence ||
				proof.After <= 0 || expected[event.PublicName] != proof.After || proof.Before >= proof.After ||
				(proof.Before == 0) != (event.PublicName == "zt-gpt-6.3-astra") {
				return errors.New("Qianxing rollback audit binding invalid")
			}
			var current ZTAPIModelPublicationSnapshot
			if err := tx.First(&current, proof.After).Error; err != nil {
				return err
			}
			if current.PublicName != event.PublicName || current.ModelConfigID != event.ModelConfigID || current.ModelVersion != event.Version ||
				current.QianxingCostSourceID != proof.CostID || current.QianxingRetailSnapshotID != proof.RetailID {
				return errors.New("Qianxing rollback current identity mismatch")
			}
			version := current.ModelVersion + 1
			if proof.Before > 0 {
				var before ZTAPIModelPublicationSnapshot
				if err := tx.First(&before, proof.Before).Error; err != nil {
					return err
				}
				if before.PublicName != current.PublicName || before.SourceModel != current.SourceModel || before.ModelConfigID != current.ModelConfigID ||
					before.ModelVersion+1 != current.ModelVersion || before.PriceSourceID != current.PriceSourceID {
					return errors.New("Qianxing rollback predecessor mismatch")
				}
				version = before.ModelVersion
			}
			changed := tx.Model(&ZTAPIModelConfig{}).Where("id = ? AND version = ? AND publication_snapshot_id = ? AND published = ?",
				event.ModelConfigID, current.ModelVersion, current.ID, true).
				Updates(map[string]any{"version": version, "publication_snapshot_id": proof.Before, "published": proof.Before > 0, "updated_at": now})
			if changed.Error != nil {
				return changed.Error
			}
			if changed.RowsAffected != 1 {
				return ErrZTAPIModelVersionConflict
			}
			if err := tx.Create(&ZTAPIAuditEvent{ModelConfigID: current.ModelConfigID, PublicName: current.PublicName,
				Version: version, Action: "model.qianxing_rollback_20261215", OperatorID: operatorID, CreatedAt: now,
				Payload: event.Payload}).Error; err != nil {
				return err
			}
		}
		return check(tx)
	})
	if err == nil {
		InvalidateZTAPIAliasCache()
	}
	return err
}
