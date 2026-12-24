package model

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type ZTAPIClaude56LaunchInput struct {
	ExpectedIDs      map[string]int64
	CredentialSHA256 string
	OperatorID       int
	ApprovedAt       int64
}

func ApplyZTAPIClaude56Launch(ctx context.Context, in ZTAPIClaude56LaunchInput, preview bool, check func(*gorm.DB, map[string]int64) error) (map[string]int64, error) {
	if DB == nil || ctx == nil || check == nil || len(in.ExpectedIDs) != 37 || in.OperatorID <= 0 || in.ApprovedAt <= 0 || !ztapiPriceSourceChecksumPattern.MatchString(in.CredentialSHA256) {
		return nil, errors.New("invalid Claude 5.6 release plan")
	}
	ids := make(map[string]int64, 39)
	err := withZTAPICatalogWrite(func(tx *gorm.DB) error {
		tx = tx.WithContext(ctx)
		if err := applyZTAPIClaude56LaunchTx(tx, in, ids); err != nil {
			return err
		}
		if err := check(tx, ids); err != nil {
			return err
		}
		if preview {
			return errZTAPIQianxingPreviewRollback
		}
		return nil
	})
	if err != nil && !(preview && errors.Is(err, errZTAPIQianxingPreviewRollback)) {
		return nil, err
	}
	return ids, nil
}

func applyZTAPIClaude56LaunchTx(tx *gorm.DB, in ZTAPIClaude56LaunchInput, ids map[string]int64) error {
	active, err := loadZTAPIQuotedPublications(tx)
	if err != nil {
		return err
	}
	if len(active) != 37 {
		return errors.New("expected 37 quoted publications")
	}
	for _, p := range active {
		if p.SnapshotID <= 0 || p.SnapshotID != in.ExpectedIDs[p.PublicName] {
			return errors.New("baseline publication changed")
		}
		ids[p.PublicName] = p.SnapshotID
	}
	var ch Channel
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&ch, 14).Error; err != nil {
		return err
	}
	if !ch.ZTAPIManaged || ch.ZTAPIKeyCiphertext == "" || ch.ZTAPIFamily != ZTAPIModelFamilyClaude || ch.Status != common.ChannelStatusEnabled ||
		ch.GetBaseURL() != ztapiQianxingProductionOrigin || ch.Group != "default" || ch.Name != "Qianxing Claude Max" || common.HashZTAPIKey(ch.Key) != in.CredentialSHA256 {
		return errors.New("unapproved channel 14")
	}
	names := []string{"claude-opus-5-6", "claude-sonnet-5-6"}
	for _, name := range names {
		if slices.Contains(strings.Split(ch.Models, ","), name) {
			return errors.New("model already present")
		}
	}
	result := tx.Model(&Channel{}).Where("id=? AND models=?", 14, ch.Models).UpdateColumn("models", ch.Models+","+strings.Join(names, ","))
	if result.Error != nil || result.RowsAffected != 1 {
		return errors.New("channel allowlist changed")
	}
	for _, name := range names {
		alias := types.ZTAPIQianxingPublicName(name)
		if err := validateZTAPIPublicNameClaimTx(tx, 0, name, alias); err != nil {
			return err
		}
		if err := tx.Create(&Ability{Group: "default", Model: name, ChannelId: 14, Enabled: true, Priority: ch.Priority, Weight: uint(ch.GetWeight()), Tag: ch.Tag}).Error; err != nil {
			return err
		}
		at := in.ApprovedAt
		cfg := ZTAPIModelConfig{SourceModel: name, PublicName: &alias, Family: ZTAPIModelFamilyClaude, Protocol: ZTAPIProtocolOpenAICompatible, ProviderFamily: ZTAPIProviderAnthropic,
			CacheReadRatio: .05, CacheCreationRatio: 1.25, CacheCreation5mRatio: 1.25, CacheCreation1hRatio: 2, ImageRatio: 1, AudioRatio: 1, AudioCompletionRatio: 1, EnabledGroups: `["default"]`, Version: 1, CreatedAt: at, UpdatedAt: at}
		base := ztapiQianxingBaseQuote(name)[0]
		if base.input == "4" {
			cfg.InputCostPerMillion, cfg.OutputCostPerMillion, cfg.InputPricePerMillion, cfg.OutputPricePerMillion = 5.6, 28, 3.12, 15.6
		} else {
			cfg.InputCostPerMillion, cfg.OutputCostPerMillion, cfg.InputPricePerMillion, cfg.OutputPricePerMillion = 2.8, 14, 1.56, 7.8
		}
		if err := tx.Create(&cfg).Error; err != nil {
			return err
		}
		retail, err := ztapiClaude56Retail(name, cfg.ID, in.OperatorID, at)
		if err != nil {
			return err
		}
		cost, err := BuildZTAPIQianxingProcurementSource(name, cfg.ID, in.OperatorID, at, ztapiClaude56Proof)
		if err != nil {
			return err
		}
		retail.CreatedAt, cost.CreatedAt = at, at
		if err := tx.Create(&retail).Error; err != nil {
			return err
		}
		if err := tx.Create(&cost).Error; err != nil {
			return err
		}
		snap := ZTAPIModelPublicationSnapshot{ModelConfigID: cfg.ID, ModelVersion: 2, SourceModel: name, PublicName: alias, Protocol: cfg.Protocol, ProviderFamily: cfg.ProviderFamily,
			EnabledGroups: cfg.EnabledGroups, AllowedChannelIDs: "[14]", PriceSourceID: retail.ID, QianxingCostSourceID: cost.ID, PricePolicy: retail.PricePolicy, SaleMultiplier: "1",
			TokenPriceRulesJSON: retail.TokenPriceRulesJSON, InputPricePerMillion: cfg.InputPricePerMillion, OutputPricePerMillion: cfg.OutputPricePerMillion,
			CacheReadRatio: .05, CacheCreationRatio: 1.25, CacheCreation5mRatio: 1.25, CacheCreation1hRatio: 2, ImageRatio: 1, AudioRatio: 1, AudioCompletionRatio: 1, VerificationIDs: "[]", IdentityUpdatedAt: at, CreatedAt: at}
		if err := tx.Create(&snap).Error; err != nil {
			return fmt.Errorf("freeze %s: %w", alias, err)
		}
		changed := tx.Model(&ZTAPIModelConfig{}).Where("id=? AND version=1 AND published=? AND publication_snapshot_id=0", cfg.ID, false).Updates(map[string]any{"published": true, "version": 2, "publication_snapshot_id": snap.ID})
		if changed.Error != nil || changed.RowsAffected != 1 {
			return ErrZTAPIModelVersionConflict
		}
		if err := tx.Create(&ZTAPIAuditEvent{ModelConfigID: cfg.ID, PublicName: alias, Version: 2, Action: ztapiClaude56LaunchAction, OperatorID: in.OperatorID, CreatedAt: at,
			Payload: common.MapToJsonStr(map[string]any{"snapshot_id": snap.ID, "cost_source_id": cost.ID, "price_source_id": retail.ID, "evidence_sha256": ztapiClaude56Proof})}).Error; err != nil {
			return err
		}
		ids[alias] = snap.ID
	}
	active, err = loadZTAPIQuotedPublications(tx)
	if err != nil {
		return err
	}
	if len(active) != 39 || len(ids) != 39 {
		return fmt.Errorf("expected 39 quoted publications, got %d", len(active))
	}
	for _, p := range active {
		if ids[p.PublicName] != p.SnapshotID {
			return errors.New("publication drift")
		}
	}
	return nil
}
