package model

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/types"
	"gorm.io/gorm"
)

type ZTAPIQianxingLaunchInput struct {
	OperatorID       int
	EvidenceSHA256   string
	ApprovedAt       int64
	CodexCredential  string
	ClaudeCredential string
	ExpectedIDs      map[string]int64
}

type ZTAPIQianxingLaunchResult struct {
	CodexChannelID  int              `json:"codex_channel_id"`
	ClaudeChannelID int              `json:"claude_channel_id"`
	SnapshotIDs     map[string]int64 `json:"snapshot_ids"`
}

var errZTAPIQianxingPreviewRollback = errors.New("Qianxing launch preview rolled back")

// ApplyZTAPIQianxingLaunch stages every publication in one transaction. The
// caller must check and stage the corresponding referral gate before commit.
func ApplyZTAPIQianxingLaunch(ctx context.Context, input ZTAPIQianxingLaunchInput, preview bool, check func(*gorm.DB, ZTAPIQianxingLaunchResult) error) (*ZTAPIQianxingLaunchResult, error) {
	if DB == nil || ctx == nil || input.OperatorID <= 0 || input.ApprovedAt <= 0 ||
		len(input.ExpectedIDs) != 36 || input.ExpectedIDs["zt-claude-sonnet-5"] <= 0 ||
		input.CodexCredential == "" || input.ClaudeCredential == "" ||
		subtle.ConstantTimeCompare([]byte(input.CodexCredential), []byte(input.ClaudeCredential)) == 1 ||
		!ztapiPriceSourceChecksumPattern.MatchString(input.EvidenceSHA256) || check == nil {
		return nil, errors.New("Qianxing launch is missing its evidence, credentials, or commit gate")
	}
	result := ZTAPIQianxingLaunchResult{SnapshotIDs: make(map[string]int64, 37)}
	err := withZTAPICatalogWrite(func(tx *gorm.DB) error {
		tx = tx.WithContext(ctx)
		if err := applyZTAPIQianxingLaunchTx(tx, input, &result); err != nil {
			return err
		}
		if err := check(tx, result); err != nil {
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
	return &result, nil
}

func applyZTAPIQianxingLaunchTx(tx *gorm.DB, in ZTAPIQianxingLaunchInput, result *ZTAPIQianxingLaunchResult) error {
	var configs []ZTAPIModelConfig
	if err := tx.Where("published = ?", true).Order("id").Find(&configs).Error; err != nil {
		return err
	}
	if len(configs) != 36 {
		return errors.New("Qianxing launch requires the exact 36-model baseline")
	}
	baseline := make(map[string]ZTAPIModelPublicationSnapshot, len(configs))
	var codex, claude []string
	var codexGroups, claudeGroups []string
	for _, c := range configs {
		s := ZTAPIModelPublicationSnapshot{}
		if err := tx.First(&s, c.PublicationSnapshotID).Error; err != nil {
			return err
		}
		if c.ID != s.ModelConfigID || c.Version != s.ModelVersion || c.SourceModel != s.SourceModel ||
			c.PublicNameValue() != s.PublicName || s.ID <= 0 || in.ExpectedIDs[s.PublicName] != s.ID ||
			s.QianxingCostSourceID != 0 || s.QianxingRetailSnapshotID != 0 || !validZTAPISnapshotPricing(&s) {
			return fmt.Errorf("Qianxing publication baseline drift: %s", c.PublicNameValue())
		}
		baseline[s.SourceModel] = s
		if types.IsZTAPIQianxingCodexModel(s.SourceModel) {
			codex, codexGroups = append(codex, s.SourceModel), append(codexGroups, s.Groups()...)
		} else if types.IsZTAPIQianxingClaudeModel(s.SourceModel) {
			claude, claudeGroups = append(claude, s.SourceModel), append(claudeGroups, s.Groups()...)
		}
	}
	if len(codex) != 7 || len(claude) != 8 || baseline["gpt-6.2-astra"].ID <= 0 ||
		!slices.Equal(baselineRoutes(baseline, "claude-sonnet-5"), []int{2}) {
		return errors.New("Qianxing approved model partition does not match baseline")
	}
	codex = append(codex, "gpt-6.3-astra")
	var duplicate int64
	if err := tx.Model(&Channel{}).Where("name IN ?", []string{"Qianxing Codex", "Qianxing Claude Max"}).Count(&duplicate).Error; err != nil {
		return err
	}
	if duplicate != 0 {
		return errors.New("Qianxing launch target channels already exist")
	}
	now := common.GetTimestamp()
	var err error
	result.CodexChannelID, err = createZTAPIQianxingChannel(tx, "Qianxing Codex", ZTAPIModelFamilyOpenAI, in.CodexCredential, codex, codexGroups, now)
	if err != nil {
		return err
	}
	result.ClaudeChannelID, err = createZTAPIQianxingChannel(tx, "Qianxing Claude Max", ZTAPIModelFamilyClaude, in.ClaudeCredential, claude, claudeGroups, now)
	if err != nil {
		return err
	}
	clone := ZTAPIModelConfig{}
	for _, c := range configs {
		s := baseline[c.SourceModel]
		next := s
		switch {
		case types.IsZTAPIQianxingCodexModel(c.SourceModel):
			if c.SourceModel == "gpt-6.2-astra" {
				clone = c
			}
			if err := bindZTAPIQianxingPublication(tx, in, &next, result.CodexChannelID); err != nil {
				return err
			}
		case types.IsZTAPIQianxingClaudeModel(c.SourceModel):
			if err := bindZTAPIQianxingPublication(tx, in, &next, result.ClaudeChannelID); err != nil {
				return err
			}
		case c.SourceModel == "claude-haiku-5-5":
			if !slices.Equal(s.ChannelIDs(), []int{2, 4}) || s.XcloudCostSourceID <= 0 {
				return errors.New("Haiku original Xcloud alternate is missing")
			}
			next.AllowedChannelIDs = "[4]"
		default:
			result.SnapshotIDs[s.PublicName] = s.ID
			continue
		}
		if err := publishZTAPIQianxingSnapshot(tx, in, c, &next, s.ID, now); err != nil {
			return err
		}
		result.SnapshotIDs[s.PublicName] = next.ID
	}
	retail := baseline["gpt-6.2-astra"]
	alias := "zt-gpt-6.3-astra"
	clone.ID, clone.Version, clone.SourceModel, clone.PublicName = 0, 1, "gpt-6.3-astra", &alias
	clone.Published, clone.PublicationSnapshotID, clone.CreatedAt, clone.UpdatedAt = false, 0, now, now
	if err := validateZTAPIPublicNameClaimTx(tx, 0, clone.SourceModel, alias); err != nil {
		return err
	}
	if err := tx.Create(&clone).Error; err != nil {
		return errors.New("create new Astra config: existing or invalid identity")
	}
	next := retail
	next.ModelConfigID, next.SourceModel, next.PublicName, next.IdentityUpdatedAt = clone.ID, clone.SourceModel, alias, now
	if err := bindZTAPIQianxingPublication(tx, in, &next, result.CodexChannelID); err != nil {
		return err
	}
	if err := publishZTAPIQianxingSnapshot(tx, in, clone, &next, 0, now); err != nil {
		return err
	}
	result.SnapshotIDs[alias] = next.ID
	return verifyZTAPIQianxingCatalog(tx, in, *result)
}

func baselineRoutes(rows map[string]ZTAPIModelPublicationSnapshot, model string) []int {
	row := rows[model]
	return row.ChannelIDs()
}

func createZTAPIQianxingChannel(tx *gorm.DB, name, family, credential string, models, groups []string, now int64) (int, error) {
	sort.Strings(models)
	origin := ztapiQianxingProductionOrigin
	channel := Channel{Name: name, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled,
		BaseURL: &origin, Key: credential, Models: strings.Join(models, ","),
		Group: strings.Join(normalizeZTAPIGroups(groups), ","), CreatedTime: now,
		ZTAPIManaged: true, ZTAPIFamily: family}
	if err := tx.Create(&channel).Error; err != nil {
		return 0, errors.New("create managed Qianxing channel failed")
	}
	if channel.Id <= 8 || channel.Key != "" || channel.ZTAPIKeyCiphertext == "" {
		return 0, errors.New("Qianxing channel key encryption invariant failed")
	}
	return channel.Id, channel.AddAbilities(tx)
}

func bindZTAPIQianxingPublication(tx *gorm.DB, in ZTAPIQianxingLaunchInput, row *ZTAPIModelPublicationSnapshot, channelID int) error {
	source, err := BuildZTAPIQianxingProcurementSource(row.SourceModel, row.ModelConfigID, in.OperatorID, in.ApprovedAt, in.EvidenceSHA256)
	if err != nil {
		return err
	}
	if err := tx.Create(&source).Error; err != nil {
		return err
	}
	row.QianxingRetailSnapshotID, row.QianxingCostSourceID = row.ID, source.ID
	row.XcloudCostSourceID = 0
	row.AllowedChannelIDs = fmt.Sprintf("[%d]", channelID)
	return nil
}

func publishZTAPIQianxingSnapshot(tx *gorm.DB, in ZTAPIQianxingLaunchInput, c ZTAPIModelConfig, s *ZTAPIModelPublicationSnapshot, before int64, at int64) error {
	s.ID, s.ModelVersion, s.CreatedAt = 0, c.Version+1, at
	if err := tx.Create(s).Error; err != nil {
		return fmt.Errorf("freeze %s: %w", c.PublicNameValue(), err)
	}
	changed := tx.Model(&ZTAPIModelConfig{}).Where("id = ? AND version = ? AND publication_snapshot_id = ?", c.ID, c.Version, before).
		Updates(map[string]any{"version": s.ModelVersion, "published": true, "publication_snapshot_id": s.ID, "updated_at": at})
	if changed.Error != nil {
		return changed.Error
	}
	if changed.RowsAffected != 1 {
		return ErrZTAPIModelVersionConflict
	}
	return tx.Create(&ZTAPIAuditEvent{ModelConfigID: c.ID, PublicName: s.PublicName, Version: s.ModelVersion,
		Action: "model.qianxing_launch_20261215", OperatorID: in.OperatorID, CreatedAt: at,
		Payload: common.MapToJsonStr(map[string]any{"previous_snapshot_id": before, "snapshot_id": s.ID, "cost_source_id": s.QianxingCostSourceID,
			"retail_snapshot_id": s.QianxingRetailSnapshotID, "credential_evidence_sha256": in.EvidenceSHA256})}).Error
}

func verifyZTAPIQianxingCatalog(tx *gorm.DB, in ZTAPIQianxingLaunchInput, result ZTAPIQianxingLaunchResult) error {
	active, err := loadZTAPIQuotedPublications(tx)
	if err != nil {
		return err
	}
	if len(active) != 37 {
		return fmt.Errorf("requested 37 quoted publications, got %d", len(active))
	}
	counts := map[int]int{}
	for _, p := range active {
		if result.SnapshotIDs[p.PublicName] != p.SnapshotID || len(p.AllowedChannelIDs) != 1 {
			return fmt.Errorf("unexpected publication or non-singleton route: %s", p.PublicName)
		}
		channel := p.AllowedChannelIDs[0]
		switch {
		case types.IsZTAPIQianxingCodexModel(p.SourceModel):
			if channel != result.CodexChannelID || p.QianxingCostSourceID <= 0 {
				return errors.New("invalid Qianxing Codex publication")
			}
		case types.IsZTAPIQianxingClaudeModel(p.SourceModel):
			if channel != result.ClaudeChannelID || p.QianxingCostSourceID <= 0 {
				return errors.New("invalid Qianxing Claude publication")
			}
		case p.SourceModel == "claude-haiku-5-5":
			if channel != 4 || p.XcloudCostSourceID <= 0 {
				return errors.New("invalid Haiku Xcloud-only publication")
			}
		default:
			if (channel != 2 && channel != 4 && channel != 8) || in.ExpectedIDs[p.PublicName] != p.SnapshotID {
				return fmt.Errorf("untargeted publication changed: %s", p.PublicName)
			}
		}
		counts[channel]++
	}
	if len(counts) != 5 || counts[2] != 17 || counts[4] != 3 || counts[8] != 1 ||
		counts[result.CodexChannelID] != 8 || counts[result.ClaudeChannelID] != 8 {
		return errors.New("final supplier partition differs from approved plan")
	}
	return nil
}
