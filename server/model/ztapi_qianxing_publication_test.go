package model

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/require"
)

func TestZTAPIQianxingPublicationRetainsFrozenYunxinRetail(t *testing.T) {
	db, snapshots, _ := setupZTAPIStabilityCleanup20261211(t)
	original := snapshots["gpt-6.2-astra"]
	origin := ztapiQianxingProductionOrigin
	channel := Channel{Id: 101, Name: "Qianxing test fixture", Key: "synthetic-test",
		Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Group: "default",
		BaseURL: &origin, ZTAPIManaged: true, ZTAPIFamily: ZTAPIProviderOpenAI, Models: "gpt-6.2-astra,gpt-6.3-astra"}
	require.NoError(t, db.Create(&channel).Error)
	require.Empty(t, channel.Key)
	require.NotEmpty(t, channel.ZTAPIKeyCiphertext)
	require.NoError(t, channel.AddAbilities(db))

	var current ZTAPIModelConfig
	require.NoError(t, db.First(&current, original.ModelConfigID).Error)
	for _, differentModel := range []bool{false, true} {
		config := current
		if differentModel {
			alias := "zt-gpt-6.3-astra"
			config.ID, config.SourceModel, config.PublicName, config.Version = 0, "gpt-6.3-astra", &alias, 1
			config.Published, config.PublicationSnapshotID = false, 0
			require.NoError(t, db.Create(&config).Error)
		} else {
			config.Version++
		}
		cost, err := BuildZTAPIQianxingProcurementSource(config.SourceModel, config.ID, 1, 1797280000, strings.Repeat("a", 64))
		require.NoError(t, err)
		wrongRate := cost
		wrongRate.InputPerMillion = "999"
		require.Error(t, validateZTAPIQianxingCostSource(&ZTAPIModelPublicationSnapshot{
			ModelConfigID: config.ID, SourceModel: config.SourceModel, ProviderFamily: config.ProviderFamily,
		}, &wrongRate))
		require.NoError(t, db.Create(&cost).Error)
		target := original
		target.ID, target.ModelConfigID, target.ModelVersion = 0, config.ID, config.Version
		target.SourceModel, target.PublicName = config.SourceModel, config.PublicNameValue()
		target.QianxingRetailSnapshotID, target.QianxingCostSourceID = original.ID, cost.ID
		target.AllowedChannelIDs = "[101]"
		for name, change := range map[string]func(*ZTAPIModelPublicationSnapshot){
			"price":     func(s *ZTAPIModelPublicationSnapshot) { s.InputPricePerMillion++ },
			"tier":      func(s *ZTAPIModelPublicationSnapshot) { s.TokenPriceRulesJSON = "[]" },
			"channel":   func(s *ZTAPIModelPublicationSnapshot) { s.AllowedChannelIDs = "[2,101]" },
			"otherFX":   func(s *ZTAPIModelPublicationSnapshot) { s.QianxingCostSourceID = s.PriceSourceID },
			"unbound":   func(s *ZTAPIModelPublicationSnapshot) { s.QianxingRetailSnapshotID = 0 },
			"wrongName": func(s *ZTAPIModelPublicationSnapshot) { s.PublicName = "zt-gpt-6.2-sol" },
		} {
			bad := target
			change(&bad)
			require.Error(t, db.Create(&bad).Error, name)
		}
		require.NoError(t, db.Create(&target).Error)
		require.NoError(t, db.Model(&config).Updates(map[string]any{
			"version": config.Version, "published": true, "publication_snapshot_id": target.ID,
		}).Error)
	}
	active, err := loadZTAPIActivePublications(db)
	require.NoError(t, err)
	require.Len(t, active, len(snapshots)+1)
	quoted, err := loadZTAPIQuotedPublications(db)
	require.NoError(t, err)
	var quotedAstra []string
	for _, p := range quoted {
		if strings.HasSuffix(p.SourceModel, "-astra") {
			quotedAstra = append(quotedAstra, p.PublicName)
		}
	}
	require.ElementsMatch(t, []string{"zt-gpt-6.2-astra", "zt-gpt-6.3-astra"}, quotedAstra)
	for _, p := range active {
		if p.SourceModel == "gpt-6.2-astra" || p.SourceModel == "gpt-6.3-astra" {
			require.Equal(t, original.PriceSourceID, p.PriceSourceID)
			require.Equal(t, original.TokenPriceRulesJSON, p.TokenPriceRulesJSON)
			require.Equal(t, []int{101}, p.AllowedChannelIDs)
			require.Positive(t, p.QianxingCostSourceID)
		}
	}
	var unchanged ZTAPIModelPublicationSnapshot
	require.NoError(t, db.First(&unchanged, original.ID).Error)
	require.Equal(t, original, unchanged)
}
