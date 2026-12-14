package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// The optional local fixture contains production catalog metadata only. No
// production credential or customer table is imported into the test database.
func TestZTAPIQianxingLaunchSharedCatalog(t *testing.T) {
	path := os.Getenv("ZTAPI_QIANXING_CATALOG_FIXTURE")
	if path == "" {
		t.Skip("set ZTAPI_QIANXING_CATALOG_FIXTURE to the local sanitized catalog export")
	}
	t.Setenv("ZTAPI_UPSTREAM_MASTER_KEY", "synthetic-cross-workspace-catalog-key")
	t.Setenv("ZTAPI_SOURCE_COMMIT", strings.Repeat("a", 40))
	file, err := os.Open(path)
	require.NoError(t, err)
	defer file.Close()
	raw := make(map[string][]map[string]any)
	dec := json.NewDecoder(file)
	dec.UseNumber()
	require.NoError(t, dec.Decode(&raw))
	previous := DB
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "catalog.sqlite")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	DB = db
	conn, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { DB = previous; _ = conn.Close() })
	require.NoError(t, db.AutoMigrate(&Channel{}, &Ability{}, &ZTAPICatalogLock{}, &ZTAPIModelConfig{}, &Option{},
		&ZTAPIAuditEvent{}, &ZTAPIModelPublicationSnapshot{}, &ZTAPIModelPriceSource{}))
	for _, name := range []string{"channels", "abilities", "ztapi_model_configs", "ztapi_model_publication_snapshots", "ztapi_model_price_sources", "options"} {
		for _, row := range raw[name] {
			for k, v := range row {
				if num, ok := v.(json.Number); ok {
					row[k] = num.String()
				}
			}
			if name == "channels" {
				// Omit production credential material even if a fixture mistakenly contains it.
				delete(row, "ztapi_key_ciphertext")
				row["key"] = fmt.Sprintf("synthetic-m2-channel-%v", row["id"])
			}
			require.NoError(t, db.Table(name).Create(&row).Error, "seed %s", name)
		}
	}
	expected := map[string]int64{}
	var previousRows []ZTAPIModelPublicationSnapshot
	require.NoError(t, db.Find(&previousRows).Error)
	for _, row := range previousRows {
		expected[row.PublicName] = row.ID
	}
	require.EqualValues(t, 1705, expected["zt-claude-sonnet-5"])
	active, err := loadZTAPIQuotedPublications(db)
	require.NoError(t, err)
	actuallyQuoted := map[string]bool{}
	for _, publication := range active {
		actuallyQuoted[publication.PublicName] = true
	}
	for _, row := range previousRows {
		if !actuallyQuoted[row.PublicName] {
			var src ZTAPIModelPriceSource
			require.NoError(t, db.First(&src, row.PriceSourceID).Error)
			_, sourceErr := BuildZTAPIModelPricePreview(&src)
			t.Logf("baseline missing %s: %v; input=%s; output=%s", row.PublicName, sourceErr, src.InputPerMillion, src.OutputPerMillion)
		}
	}
	require.Equal(t, 36, len(active))
	ctx := context.Background()
	now := time.Now().UTC()
	beforeHash, keys, err := ZTAPIReferralCatalogIdentity(ctx, db)
	require.NoError(t, err)
	oldGate := ZTAPIReferralPriceGateInput{CatalogComplete: true, CatalogEvidence: "synthetic baseline attestation", RequiredKeys: keys}
	for _, key := range keys {
		oldGate.Items = append(oldGate.Items, ZTAPIReferralPriceGateItem{Key: key, CustomerRevenue: "1", SupplierCostUpperBound: "0.1",
			UsageUpperBound: "1", BonusRate: "0.05", GroupMultiplier: "1", CashMultiplier: "1", PlatformFee: "0", Evidence: "synthetic baseline",
			ModelMappingKnown: true, CostKnown: true, UsageKnown: true, PlatformFeeKnown: true})
	}
	old := ZTAPIReferralCostAttestation{Version: 1, CatalogSHA256: beforeHash, FinanceCapability: "referral-v1",
		VerifiedAt: now.Unix(), ExpiresAt: now.Add(time.Hour).Unix(), PlatformFeeKnown: true, PlatformFeeEvidence: "fixture", PriceGate: oldGate}
	attestationPath := filepath.Join(t.TempDir(), "attestation.json")
	t.Setenv("ZTAPI_REFERRAL_COST_ATTESTATION_FILE", attestationPath)
	oldFinance, oldWorker := ZTAPIReferralFinanceCapabilityCheck, ZTAPIReferralWorkerCapabilityCheck
	ZTAPIReferralFinanceCapabilityCheck = func(context.Context) bool { return true }
	ZTAPIReferralWorkerCapabilityCheck = func(time.Time) bool { return true }
	t.Cleanup(func() {
		ZTAPIReferralFinanceCapabilityCheck, ZTAPIReferralWorkerCapabilityCheck = oldFinance, oldWorker
	})
	writeProof := func(proof ZTAPIReferralCostAttestation) {
		t.Helper()
		b, err := json.Marshal(proof)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(attestationPath, b, 0o600))
	}
	verifyProof := func(tx *gorm.DB, at time.Time) {
		t.Helper()
		input, blockers, err := ProductionZTAPIReferralReadiness(ctx, tx, at)
		require.NoError(t, err)
		require.Empty(t, blockers)
		require.True(t, input.FinanceReady && input.WorkerReady)
		verdict, err := EvaluateZTAPIReferralPriceGate(input.PriceGate)
		require.NoError(t, err)
		require.True(t, verdict.Allowed)
	}
	writeProof(old)
	verifyProof(db, now)
	if export := os.Getenv("ZTAPI_QIANXING_CATALOG_BEFORE_OUTPUT"); export != "" {
		require.NoError(t, db.Exec("VACUUM INTO ?", export).Error)
	}
	in := ZTAPIQianxingLaunchInput{OperatorID: 1, EvidenceSHA256: strings.Repeat("a", 64), ApprovedAt: now.Unix(),
		CodexCredential: "synthetic-m2-channel-9", ClaudeCredential: "synthetic-m2-channel-10", ExpectedIDs: expected}
	var transition, final ZTAPIReferralCostAttestation
	check := func(tx *gorm.DB, result ZTAPIQianxingLaunchResult) error {
		require.Len(t, result.SnapshotIDs, 37)
		require.EqualValues(t, 1705, result.SnapshotIDs["zt-claude-sonnet-5"])
		transition, final, err = BuildZTAPIQianxingReferralTransition(ctx, tx, old, beforeHash, keys, now)
		if err != nil {
			return err
		}
		require.Equal(t, beforeHash, transition.CatalogSHA256)
		require.Equal(t, final.CatalogSHA256, transition.TransitionCatalogSHA256)
		require.Equal(t, final.PriceGate, *transition.TransitionPriceGate)
		require.Empty(t, final.TransitionCatalogSHA256)
		writeProof(transition)
		verifyProof(tx, now)
		return nil
	}
	_, err = ApplyZTAPIQianxingLaunch(ctx, in, true, check)
	require.NoError(t, err)
	hashAfterPreview, _, err := ZTAPIReferralCatalogIdentity(ctx, db)
	require.NoError(t, err)
	require.Equal(t, beforeHash, hashAfterPreview)
	verifyProof(db, now)
	result, err := ApplyZTAPIQianxingLaunch(ctx, in, false, check)
	require.NoError(t, err)
	after, _, err := ZTAPIReferralCatalogIdentity(ctx, db)
	require.NoError(t, err)
	require.Equal(t, final.CatalogSHA256, after)
	writeProof(final)
	verifyProof(db, now)
	for _, row := range previousRows {
		var unchanged ZTAPIModelPublicationSnapshot
		require.NoError(t, db.First(&unchanged, row.ID).Error)
		require.Equal(t, row, unchanged)
	}
	var stored []struct {
		Key                string `gorm:"column:key"`
		ZTAPIKeyCiphertext string `gorm:"column:ztapi_key_ciphertext"`
	}
	require.NoError(t, db.Table("channels").Where("id IN ?", []int{result.CodexChannelID, result.ClaudeChannelID}).Find(&stored).Error)
	require.Len(t, stored, 2)
	for _, channel := range stored {
		require.Empty(t, channel.Key)
		require.NotEmpty(t, channel.ZTAPIKeyCiphertext)
	}
	if export := os.Getenv("ZTAPI_QIANXING_CATALOG_TEST_OUTPUT"); export != "" {
		require.NoError(t, db.Exec("VACUUM INTO ?", export).Error)
	}
	refuse := errors.New("fixture rollback gate not ready")
	require.ErrorIs(t, RollbackZTAPIQianxingLaunch(ctx, in.EvidenceSHA256, 1, result.SnapshotIDs, func(*gorm.DB) error { return refuse }), refuse)
	unchangedHash, _, err := ZTAPIReferralCatalogIdentity(ctx, db)
	require.NoError(t, err)
	require.Equal(t, after, unchangedHash)
	rollbackFinal := old
	require.NoError(t, RollbackZTAPIQianxingLaunch(ctx, in.EvidenceSHA256, 1, result.SnapshotIDs, func(tx *gorm.DB) error {
		hash, required, err := ZTAPIReferralCatalogIdentity(ctx, tx)
		require.NoError(t, err)
		require.NotEqual(t, after, hash)
		require.Equal(t, keys, required)
		rollbackFinal.CatalogSHA256 = hash
		reverse := final
		reverse.TransitionCatalogSHA256, reverse.TransitionPriceGate = hash, &old.PriceGate
		reverse.TransitionExpiresAt = now.Add(30 * time.Minute).Unix()
		writeProof(reverse)
		verifyProof(tx, now)
		return nil
	}))
	verifyProof(db, now)
	writeProof(rollbackFinal)
	verifyProof(db, now)
	if export := os.Getenv("ZTAPI_QIANXING_CATALOG_ROLLBACK_OUTPUT"); export != "" {
		require.NoError(t, db.Exec("VACUUM INTO ?", export).Error)
	}
}
