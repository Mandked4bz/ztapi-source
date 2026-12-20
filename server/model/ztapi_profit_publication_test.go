package model

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func TestZTAPIProfitPublicationTransaction(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "profit.sqlite")), &gorm.Config{})
	require.NoError(t, err)
	testZTAPIProfitPublicationTransaction(t, db)
}

func TestZTAPIProfitPublicationMySQL(t *testing.T) {
	dsn := os.Getenv("ZTAPI_PROFIT_MYSQL_TEST_DSN")
	if dsn == "" {
		t.Skip("isolated profit MySQL test DSN not configured")
	}
	safe, _, err := validateBalanceLedgerMySQLTestDSN(dsn, "")
	require.NoError(t, err)
	db, err := gorm.Open(mysql.Open(safe), &gorm.Config{})
	require.NoError(t, err)
	old := common.UsingMySQL
	common.UsingMySQL = true
	t.Cleanup(func() { common.UsingMySQL = old })
	testZTAPIProfitPublicationTransaction(t, db)
}

func TestZTAPIProfitPublicationCatalogFixture(t *testing.T) {
	path := os.Getenv("ZTAPI_PROFIT_CATALOG_FIXTURE")
	if path == "" {
		t.Skip("local sanitized production-shape catalogue fixture not configured")
	}
	var db *gorm.DB
	var err error
	if dsn := os.Getenv("ZTAPI_PROFIT_MYSQL_TEST_DSN"); dsn != "" {
		safe, _, err := validateBalanceLedgerMySQLTestDSN(dsn, "")
		require.NoError(t, err)
		db, err = gorm.Open(mysql.Open(safe), &gorm.Config{})
		require.NoError(t, err)
		old := common.UsingMySQL
		common.UsingMySQL = true
		t.Cleanup(func() { common.UsingMySQL = old })
	} else {
		db, err = gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "catalog.sqlite")), &gorm.Config{})
		require.NoError(t, err)
	}
	conn, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	t.Setenv("ZTAPI_PROFIT_PUBLICATION_HMAC", strings.Repeat("ab", 32))
	t.Setenv("ZTAPI_UPSTREAM_MASTER_KEY", "synthetic-production-shape-fixture-key")
	require.NoError(t, db.AutoMigrate(&ZTAPIModelConfig{}, &ZTAPIModelPriceSource{}, &ZTAPIModelPublicationSnapshot{}, &ZTAPICatalogLock{}, &ZTAPIAuditEvent{}, &ZTAPIFXPolicy{}, &Channel{}, &Ability{}, &Option{}))
	file, err := os.Open(path)
	require.NoError(t, err)
	defer file.Close()
	var fixture map[string]json.RawMessage
	require.NoError(t, json.NewDecoder(file).Decode(&fixture))
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		for _, table := range []string{"channels", "abilities", "ztapi_model_configs", "ztapi_model_publication_snapshots", "ztapi_model_price_sources", "ztapi_fx_policies", "options"} {
			var rows []map[string]any
			decoder := json.NewDecoder(strings.NewReader(string(fixture[table])))
			decoder.UseNumber()
			require.NoError(t, decoder.Decode(&rows))
			for _, row := range rows {
				if table == "channels" {
					delete(row, "key")
					delete(row, "ztapi_key_ciphertext")
					ciphertext, err := encryptZTAPIChannelKey("synthetic-catalog-only-" + string(row["id"].(json.Number)))
					require.NoError(t, err)
					row["key"], row["ztapi_key_ciphertext"], row["channel_info"] = "", ciphertext, `{"is_multi_key":false}`
				}
				for k, v := range row {
					if n, ok := v.(json.Number); ok {
						row[k] = string(n)
					}
				}
				require.NoError(t, tx.Table(table).Create(row).Error, "seed %s", table)
			}
		}
		return nil
	}))
	before, keys, err := ZTAPIReferralCatalogIdentity(t.Context(), db)
	if err != nil {
		var snaps []ZTAPIModelPublicationSnapshot
		require.NoError(t, db.Where("qianxing_cost_source_id > 0 AND id IN (SELECT publication_snapshot_id FROM ztapi_model_configs WHERE published = ?)", true).Find(&snaps).Error)
		for _, snap := range snaps {
			var cost ZTAPIModelPriceSource
			require.NoError(t, db.First(&cost, snap.QianxingCostSourceID).Error)
			expected, e := BuildZTAPIQianxingProcurementSource(snap.SourceModel, snap.ModelConfigID, cost.OperatorID, cost.QuotationEffectiveAt, cost.SourceDocumentChecksum)
			if validateZTAPIQianxingCostSource(&snap, &cost) != nil {
				if snap.SourceModel == "gpt-6.2-astra" {
					t.Logf("fixture rules=%q\nexpected rules=%q", cost.TokenPriceRulesJSON, expected.TokenPriceRulesJSON)
				}
				t.Logf("invalid fixture %s: build=%v rules=%t dims=%t policy=%s fx=%q media_empty=%t model_match=%t input=%q/%q output=%q/%q read=%q/%q write=%q/%q five=%q/%q hour=%q/%q", snap.SourceModel, e, cost.TokenPriceRulesJSON == expected.TokenPriceRulesJSON, cost.BillingDimensions == expected.BillingDimensions, cost.PricePolicy, cost.PlatformCNYPerUnit, cost.MediaPriceContractJSON == "", cost.ModelConfigID == snap.ModelConfigID && cost.SourceModel == snap.SourceModel, cost.InputPerMillion, expected.InputPerMillion, cost.OutputPerMillion, expected.OutputPerMillion, cost.CacheReadPerMillion, expected.CacheReadPerMillion, cost.CacheWritePerMillion, expected.CacheWritePerMillion, cost.CacheWrite5mPerMillion, expected.CacheWrite5mPerMillion, cost.CacheWrite1hPerMillion, expected.CacheWrite1hPerMillion)
			}
		}
	}
	require.NoError(t, err)
	var gate ZTAPIReferralPriceGateInput
	require.NoError(t, json.Unmarshal(fixture["price_gate"], &gate))
	require.Equal(t, gate.RequiredKeys, keys)
	now := time.Now().UTC()
	proof := ZTAPIReferralCostAttestation{Version: 1, CatalogSHA256: before, VerifiedAt: now.Unix(), ExpiresAt: now.Add(time.Hour).Unix(), FinanceCapability: "referral-v1", PlatformFeeKnown: true, PlatformFeeEvidence: "sanitized catalogue fixture", PriceGate: gate}
	raw, err := json.Marshal(proof)
	require.NoError(t, err)
	att := filepath.Join(t.TempDir(), "attestation.json")
	require.NoError(t, os.WriteFile(att, raw, 0600))
	t.Setenv("ZTAPI_REFERRAL_COST_ATTESTATION_FILE", att)
	var cfgs []ZTAPIModelConfig
	require.NoError(t, db.Where("published = ?", true).Find(&cfgs).Error)
	require.Len(t, cfgs, 37)
	pubs, err := loadZTAPIQuotedPublications(db)
	require.NoError(t, err)
	require.Len(t, pubs, 37)
	fx, err := CurrentZTAPIFXPolicy(db)
	require.NoError(t, err)
	var targets []ZTAPIProfitTarget
	for _, cfg := range cfgs {
		targets = append(targets, ZTAPIProfitTarget{ModelConfigID: cfg.ID, ExpectedVersion: cfg.Version, TargetProfitPct: "20"})
	}
	rows, err := ApplyZTAPIProfitPricing(t.Context(), db, 1, fx.ID, targets, now)
	require.NoError(t, err)
	require.Len(t, rows, 37)
	after, _, err := ZTAPIReferralCatalogIdentity(t.Context(), db)
	require.NoError(t, err)
	require.Equal(t, before, after)
	pubs, err = loadZTAPIQuotedPublications(db)
	require.NoError(t, err)
	require.Len(t, pubs, 37)
	public := buildZTAPIPublicCatalog(pubs)
	require.Len(t, public, 37)
	for _, pub := range public {
		t.Log(pub.ModelName, "snapshot", pub.PricingVersion, "buckets", strconv.Itoa(len(pub.PricingRules)+len(pub.TokenPriceRules)))
	}
}

func testZTAPIProfitPublicationTransaction(t *testing.T, db *gorm.DB) {
	t.Helper()
	conn, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	// This test exclusively uses synthetic credentials and a test database.
	t.Setenv("ZTAPI_PROFIT_PUBLICATION_HMAC", strings.Repeat("ab", 32))
	t.Setenv("ZTAPI_UPSTREAM_MASTER_KEY", "synthetic-profit-publication-test-only")
	require.NoError(t, db.AutoMigrate(&ZTAPIModelConfig{}, &ZTAPIModelPriceSource{}, &ZTAPIModelPublicationSnapshot{}, &ZTAPICatalogLock{}, &ZTAPIAuditEvent{}, &ZTAPIFXPolicy{}, &Channel{}, &Option{}))
	now := time.Now().UTC()
	seedZTAPIFXPolicyForTest(t, db, "6.706")
	origin := "https://ai.yunxinapi.com/hub"
	channel := Channel{Id: 2, Type: 1, Name: "fixture", Key: "synthetic-key", Status: common.ChannelStatusEnabled, BaseURL: &origin, Group: "default", Models: "gpt-6.2-astra,gpt-6.2-sol"}
	require.NoError(t, db.Create(&channel).Error)
	var targets []ZTAPIProfitTarget
	var originals []ZTAPIModelPublicationSnapshot
	for _, name := range []string{"gpt-6.2-astra", "gpt-6.2-sol"} {
		spec := ztapiYunxinBTierSpecs20261210[name]
		cfg := ZTAPIModelConfig{ID: spec.expectedConfigID, SourceModel: name, PublicName: &spec.publicName, Family: spec.family, Protocol: ZTAPIProtocolOpenAICompatible, ProviderFamily: spec.providerFamily, EnabledGroups: `["default"]`, Version: 1}
		source, err := BuildZTAPIYunxinBTierPriceSource20261210(name, cfg.ID, 1)
		require.NoError(t, err)
		preview, err := BuildZTAPIModelPricePreview(&source)
		require.NoError(t, err)
		require.NoError(t, applyZTAPICommercialPreview(&cfg, preview))
		_, err = applyZTAPIDefaultPricingRatios(&cfg)
		require.NoError(t, err)
		require.NoError(t, db.Create(&cfg).Error)
		source.Version = 1
		require.NoError(t, db.Create(&source).Error)
		snapshot, err := createZTAPIModelPublicationSnapshotTx(db, &cfg, 1, ztapiPublicationEvidence{PriceSourceID: source.ID, AllowedChannelIDs: []int{2}})
		require.NoError(t, err)
		require.NoError(t, db.Model(&cfg).Updates(map[string]any{"published": true, "publication_snapshot_id": snapshot.ID}).Error)
		require.NoError(t, db.First(snapshot, snapshot.ID).Error)
		originals = append(originals, *snapshot)
		targets = append(targets, ZTAPIProfitTarget{ModelConfigID: cfg.ID, ExpectedVersion: 1, TargetProfitPct: "20"})
	}
	before, keys, err := ZTAPIReferralCatalogIdentity(t.Context(), db)
	require.NoError(t, err)
	gate := ZTAPIReferralPriceGateInput{CatalogComplete: true, CatalogEvidence: "synthetic test envelope", RequiredKeys: keys}
	for _, key := range keys {
		gate.Items = append(gate.Items, ZTAPIReferralPriceGateItem{Key: key, CustomerRevenue: "10", SupplierCostUpperBound: "1", UsageUpperBound: "1", BonusRate: "0.05", GroupMultiplier: "1", CashMultiplier: "1", PlatformFee: "0", Evidence: "test only", ModelMappingKnown: true, CostKnown: true, UsageKnown: true, PlatformFeeKnown: true})
	}
	proof := ZTAPIReferralCostAttestation{Version: 1, CatalogSHA256: before, VerifiedAt: now.Unix(), ExpiresAt: now.Add(time.Hour).Unix(), FinanceCapability: "referral-v1", PlatformFeeKnown: true, PlatformFeeEvidence: "test only", PriceGate: gate}
	raw, err := json.Marshal(proof)
	require.NoError(t, err)
	file := filepath.Join(t.TempDir(), "attestation.json")
	require.NoError(t, os.WriteFile(file, raw, 0600))
	t.Setenv("ZTAPI_REFERRAL_COST_ATTESTATION_FILE", file)
	fx, err := CurrentZTAPIFXPolicy(db)
	require.NoError(t, err)
	badTargets := append([]ZTAPIProfitTarget(nil), targets...)
	badTargets[1].TargetProfitPct = "4.99"
	_, err = ApplyZTAPIProfitPricing(t.Context(), db, 1, fx.ID, badTargets, now)
	require.Error(t, err)
	var count int64
	require.NoError(t, db.Model(&ZTAPIModelPublicationSnapshot{}).Count(&count).Error)
	require.EqualValues(t, 2, count, "a rejected bucket must roll back the entire batch")
	rows, err := ApplyZTAPIProfitPricing(t.Context(), db, 1, fx.ID, targets, now)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	after, _, err := ZTAPIReferralCatalogIdentity(t.Context(), db)
	require.NoError(t, err)
	require.Equal(t, before, after, "reviewed route and source identity must remain pinned")
	for _, original := range originals {
		var row ZTAPIModelPublicationSnapshot
		require.NoError(t, db.First(&row, original.ID).Error)
		require.Equal(t, original, row)
	}
	publications, err := loadZTAPIQuotedPublications(db)
	require.NoError(t, err)
	require.Len(t, publications, 2)
	for _, pub := range publications {
		require.NotEmpty(t, pub.TokenPriceRulesJSON)
		require.EqualValues(t, 2, pub.Version)
	}
	_, err = ApplyZTAPIProfitPricing(t.Context(), db, 1, fx.ID, targets, now)
	require.ErrorIs(t, err, ErrZTAPIModelVersionConflict)
	// A changed field cannot be slipped through the old Qianxing/retail checks.
	bad := rows[0]
	bad.TokenPriceRulesJSON = `[]`
	_, _, err = verifiedZTAPIProfitSnapshot(db, &bad)
	require.Error(t, err)
	bad = rows[0]
	bad.AllowedChannelIDs = `[13]`
	_, _, err = verifiedZTAPIProfitSnapshot(db, &bad)
	require.Error(t, err)
}
