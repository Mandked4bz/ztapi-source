package model

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"gorm.io/gorm"
)

const qianxingWorkbenchLaunchAction = "model.qianxing_launch_20261215"

type workbenchCatalogReadKey struct{}

// Keep the directory, active pointer and accompanying release proof on the
// same DB view. Do not use this transaction for reservations or dispatch.
func WithZTAPIWorkbenchCatalogRead(ctx context.Context, read func(context.Context) error) error {
	if DB == nil {
		return ErrZTAPIModelNotPublic
	}
	if _, exists := ctx.Value(workbenchCatalogReadKey{}).(*gorm.DB); exists {
		return read(ctx)
	}
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return read(context.WithValue(ctx, workbenchCatalogReadKey{}, tx))
	}, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
}

func workbenchCatalogDB(ctx context.Context) *gorm.DB {
	if tx, ok := ctx.Value(workbenchCatalogReadKey{}).(*gorm.DB); ok {
		return tx.WithContext(ctx)
	}
	return DB.WithContext(ctx)
}

func ZTAPIWorkbenchCatalogReadDB(ctx context.Context) *gorm.DB {
	return workbenchCatalogDB(ctx)
}

func CheckZTAPIWorkbenchCatalogHealth(ctx context.Context, publicModel string) error {
	if DB == nil {
		return CheckZTAPIHealthModelAvailable(publicModel)
	}
	return NewZTAPIHealthStore(workbenchCatalogDB(ctx)).CheckAvailable(ctx, publicModel)
}

type ZTAPIWorkbenchQianxingPair struct {
	Before ZTAPIModelPublicationSnapshot
	After  ZTAPIModelPublicationSnapshot
}

// The pair is written by the audited catalog transaction, never by a task key.
// Only the exact two approved snapshots can participate, in either direction.
func LoadZTAPIWorkbenchQianxingPairs(ctx context.Context, digest string) (map[string]ZTAPIWorkbenchQianxingPair, error) {
	if DB == nil || !workbenchHashPattern.MatchString(digest) {
		return nil, ErrZTAPIModelNotPublic
	}
	pairs := make(map[string]ZTAPIWorkbenchQianxingPair)
	err := WithZTAPIWorkbenchCatalogRead(ctx, func(ctx context.Context) error {
		tx := workbenchCatalogDB(ctx)
		var events []ZTAPIAuditEvent
		if err := tx.Where("action = ?", qianxingWorkbenchLaunchAction).Limit(18).Find(&events).Error; err != nil {
			return err
		}
		if len(events) == 0 {
			return nil // expanded runtime, before Atomic Flip
		}
		if len(events) != 17 {
			return errors.New("invalid Qianxing transition size")
		}
		for _, event := range events {
			var proof struct {
				PreviousID int64  `json:"previous_snapshot_id"`
				SnapshotID int64  `json:"snapshot_id"`
				CostID     int64  `json:"cost_source_id"`
				RetailID   int64  `json:"retail_snapshot_id"`
				Digest     string `json:"credential_evidence_sha256"`
			}
			if common.DecodeJsonStrict(strings.NewReader(event.Payload), &proof) != nil || proof.Digest != digest ||
				proof.SnapshotID <= 0 || proof.PreviousID < 0 || proof.PreviousID >= proof.SnapshotID || pairs[event.PublicName].After.ID != 0 {
				return errors.New("invalid Qianxing transition proof")
			}
			p := ZTAPIWorkbenchQianxingPair{}
			if err := tx.First(&p.After, proof.SnapshotID).Error; err != nil {
				return err
			}
			a := p.After
			if a.ModelConfigID != event.ModelConfigID || a.ModelVersion != event.Version || a.PublicName != event.PublicName ||
				a.QianxingCostSourceID != proof.CostID || a.QianxingRetailSnapshotID != proof.RetailID || len(a.ChannelIDs()) != 1 {
				return errors.New("Qianxing transition snapshot mismatch")
			}
			switch {
			case a.SourceModel == "claude-haiku-5-5":
				if a.PublicName != "zt-claude-haiku-5.5" || proof.PreviousID <= 0 || a.XcloudCostSourceID <= 0 ||
					a.QianxingCostSourceID != 0 || a.ChannelIDs()[0] != 4 {
					return errors.New("invalid Haiku transition")
				}
			case types.IsZTAPIQianxingCodexModel(a.SourceModel) || types.IsZTAPIQianxingClaudeModel(a.SourceModel):
				if a.QianxingCostSourceID <= 0 || a.ChannelIDs()[0] <= 8 ||
					(proof.PreviousID == 0) != (a.PublicName == "zt-gpt-6.3-astra") ||
					(proof.PreviousID > 0 && proof.PreviousID != a.QianxingRetailSnapshotID) {
					return errors.New("invalid Qianxing route transition")
				}
			default:
				return errors.New("unexpected Qianxing transition model")
			}
			if proof.PreviousID > 0 {
				if err := tx.First(&p.Before, proof.PreviousID).Error; err != nil {
					return err
				}
				b := p.Before
				if b.ModelConfigID != a.ModelConfigID || b.PublicName != a.PublicName || b.SourceModel != a.SourceModel ||
					b.ModelVersion+1 != a.ModelVersion || b.PriceSourceID != a.PriceSourceID {
					return errors.New("invalid Qianxing transition predecessor")
				}
			}
			pairs[event.PublicName] = p
		}
		var additions []ZTAPIAuditEvent
		if err := tx.Where("action = ?", ztapiClaude56LaunchAction).Limit(3).Find(&additions).Error; err != nil {
			return err
		}
		if len(additions) != 0 && len(additions) != 2 {
			return errors.New("incomplete Claude 5.6 transition")
		}
		for _, event := range additions {
			var proof struct {
				SnapshotID int64  `json:"snapshot_id"`
				CostID     int64  `json:"cost_source_id"`
				PriceID    int64  `json:"price_source_id"`
				Digest     string `json:"evidence_sha256"`
			}
			if common.DecodeJsonStrict(strings.NewReader(event.Payload), &proof) != nil || proof.Digest != ztapiClaude56Proof || proof.SnapshotID <= 0 || pairs[event.PublicName].After.ID != 0 {
				return errors.New("invalid Claude 5.6 launch evidence")
			}
			var a ZTAPIModelPublicationSnapshot
			if err := tx.First(&a, proof.SnapshotID).Error; err != nil {
				return err
			}
			if !types.IsZTAPIQianxingClaude56(a.SourceModel) || a.PublicName != event.PublicName || a.ModelConfigID != event.ModelConfigID || a.ModelVersion != event.Version ||
				a.QianxingCostSourceID != proof.CostID || a.PriceSourceID != proof.PriceID || !slices.Equal(a.ChannelIDs(), []int{14}) {
				return errors.New("Claude 5.6 launch snapshot mismatch")
			}
			if _, err := ztapiQianxingRetailSnapshot(tx, &a); err != nil {
				return err
			}
			pairs[event.PublicName] = ZTAPIWorkbenchQianxingPair{After: a}
		}
		return nil
	})
	return pairs, err
}

// Resolve the owned frozen route, but only while the catalog still points at
// this exact audited pair. An unrelated republish or unpublish is not a rollback.
func (p ZTAPIWorkbenchQianxingPair) AllowsFrozen(ctx context.Context, snapshotID int64) bool {
	if snapshotID <= 0 {
		return false
	}
	var cfg ZTAPIModelConfig
	db := workbenchCatalogDB(ctx)
	if err := db.Select("id", "version", "published", "publication_snapshot_id").First(&cfg, p.After.ModelConfigID).Error; err != nil {
		return false
	}
	if cfg.Published {
		active, activeRoot, err := p.FrozenSnapshotAt(ctx, cfg.PublicationSnapshotID)
		if err != nil || active.ModelVersion != cfg.Version {
			return false
		}
		frozen, rootID, err := p.FrozenSnapshotAt(ctx, snapshotID)
		if err != nil {
			return false
		}
		if snapshotID == p.Before.ID || snapshotID == p.After.ID {
			return true
		}
		// A signed price-only successor is usable for an owned in-flight
		// hold only on its audited route lineage and at or before the active
		// version; unrelated channel republication is not accepted.
		return rootID == activeRoot && frozen.ModelVersion <= cfg.Version && frozen.ID <= active.ID
	}
	if snapshotID != p.After.ID || p.Before.ID != 0 || p.After.PublicName != "zt-gpt-6.3-astra" || cfg.PublicationSnapshotID != 0 || cfg.Version != p.After.ModelVersion+1 {
		return false
	}
	var audit int64
	return db.Model(&ZTAPIAuditEvent{}).Where("model_config_id = ? AND version = ? AND action = ?", cfg.ID, cfg.Version,
		"model.qianxing_rollback_20261215").Count(&audit).Error == nil && audit == 1
}

func (p ZTAPIWorkbenchQianxingPair) FrozenSnapshotAt(ctx context.Context, id int64) (ZTAPIModelPublicationSnapshot, int64, error) {
	if row, err := p.FrozenSnapshot(id); err == nil {
		return row, row.ID, nil
	}
	var row ZTAPIModelPublicationSnapshot
	db := workbenchCatalogDB(ctx)
	if id <= 0 || db.First(&row, id).Error != nil {
		return row, 0, ErrZTAPIModelNotPublic
	}
	base, err := VerifiedZTAPIProfitBase(db, &row)
	if err != nil || base.ID == row.ID || (base.ID != p.Before.ID && base.ID != p.After.ID) {
		return row, 0, ErrZTAPIModelNotPublic
	}
	return row, base.ID, nil
}

func ZTAPIWorkbenchFrozenDirectChannel(ctx context.Context, row ZTAPIModelPublicationSnapshot, group string, channelID int) (*Channel, error) {
	if DB == nil || row.ID <= 0 || group == "" || group == "auto" || !slices.Contains(row.ChannelIDs(), channelID) || !ztapiGroupAllowed(row.Groups(), group) {
		return nil, ErrZTAPIModelNotPublic
	}
	db := workbenchCatalogDB(ctx)
	var ability Ability
	if err := db.Where(commonGroupCol+" = ? AND model = ? AND channel_id = ? AND enabled = ?", group, row.SourceModel, channelID, true).Take(&ability).Error; err != nil {
		return nil, err
	}
	if ability.Group != group || ability.Model != row.SourceModel {
		return nil, ErrZTAPIModelGroupForbidden
	}
	var channel Channel
	if err := db.Where("id = ? AND status = ?", channelID, common.ChannelStatusEnabled).Take(&channel).Error; err != nil {
		return nil, err
	}
	return &channel, nil
}

func (p ZTAPIWorkbenchQianxingPair) FrozenSnapshot(id int64) (ZTAPIModelPublicationSnapshot, error) {
	if id > 0 && id == p.Before.ID {
		return p.Before, nil
	}
	if id > 0 && id == p.After.ID {
		return p.After, nil
	}
	return ZTAPIModelPublicationSnapshot{}, fmt.Errorf("workbench hold is outside the approved snapshot pair")
}
