package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type cliFixture struct {
	db         *gorm.DB
	oldSource  string
	newSource  string
	oldProof   string
	targetPath string
	planPath   string
	credPath   string
	baseline   map[string]int64
	geminiKey  string
	nanoKey    string
	now        time.Time
}

// buildSyntheticBaseline39 seeds an isolated SQLite DB with 39 published baseline
// models (matching verifyBaseline39 including zt-claude-sonnet-5 == 1705) WITHOUT
// creating nano_gates or nano_receipts, so we can strictly verify that preview
// and apply perform ZERO AutoMigrate/DDL and fail closed until migrate-schema runs.
func setupCLIFixture(t *testing.T) *cliFixture {
	t.Helper()
	t.Setenv("ZTAPI_UPSTREAM_MASTER_KEY", strings.Repeat("synthetic", 5))
	t.Setenv("ZTAPI_PROFIT_PUBLICATION_HMAC", strings.Repeat("4c", 32))

	tmp := t.TempDir()
	// Resolve symlinks on tmp so EvalSymlinks inside runWithOpener matches on all OSes.
	realTmp, err := filepath.EvalSymlinks(tmp)
	require.NoError(t, err)

	dbPath := filepath.Join(realTmp, "s89_cli.sqlite")
	db, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })

	// Intentionally OMIT NanoGate & NanoReceipt here to prove preview/apply do NOT run AutoMigrate!
	require.NoError(t, db.AutoMigrate(
		&model.Channel{}, &model.Ability{}, &model.ZTAPICatalogLock{}, &model.ZTAPIModelConfig{}, &model.Option{},
		&model.ZTAPIAuditEvent{}, &model.ZTAPIModelPublicationSnapshot{}, &model.ZTAPIModelPriceSource{},
		&model.ZTAPIFXPolicy{}, &model.ZTAPIHealthState{}, &model.ZTAPIHealthEvent{},
		&model.ZTAPIModelVerification{}, &model.ZTAPIRequestSettlement{}, &model.ZTAPIRequestAttempt{},
	))
	require.NoError(t, model.MigrateZTAPIXcloudSampleMargin(db))

	now := time.Now().UTC().Truncate(time.Second)
	require.NoError(t, db.Create(&model.ZTAPIFXPolicy{
		MarketCNYPerUSDT:   "7.0000000000",
		StopLossCNY:        "0.3700000000",
		PlatformCNYPerUSDT: "6.6300000000",
		UpstreamCNYPerUSD:  "6.6300000000",
		UpstreamSource:     "okx",
		UpstreamRateDate:   "2027-01-01",
		MarketSource:       "okx",
		Reason:             "s89-cli-test",
		OperatorID:         1,
		CreatedAt:          now.Unix() - 120,
	}).Error)

	origin := "https://fast.qianxing.pro"
	ch2 := model.Channel{
		Id: 2, Name: "Baseline Channel 2", Type: 1, Status: common.ChannelStatusEnabled,
		BaseURL: &origin, Key: "sk-baseline-ch2", Models: "claude-sonnet-5-hc",
		Group: "default", CreatedTime: now.Unix() - 300, ZTAPIManaged: true, ZTAPIFamily: model.ZTAPIModelFamilyClaude,
	}
	require.NoError(t, db.Create(&ch2).Error)

	oldSource := strings.Repeat("a", 40)
	newSource := strings.Repeat("b", 40)
	t.Setenv("ZTAPI_SOURCE_COMMIT", oldSource)

	prevDB := model.DB
	model.DB = db
	defer func() { model.DB = prevDB }()

	baseline := make(map[string]int64, 39)
	gateItems := []model.ZTAPIReferralPriceGateItem{
		{Key: "hosted-tools/fetch", CustomerRevenue: "0", SupplierCostUpperBound: "0", UsageUpperBound: "1", BonusRate: "0.05", GroupMultiplier: "1", CashMultiplier: "1", PlatformFee: "0", Evidence: "disabled", ModelMappingKnown: true, CostKnown: true, UsageKnown: true, PlatformFeeKnown: true},
		{Key: "hosted-tools/search", CustomerRevenue: "0", SupplierCostUpperBound: "0", UsageUpperBound: "1", BonusRate: "0.05", GroupMultiplier: "1", CashMultiplier: "1", PlatformFee: "0", Evidence: "disabled", ModelMappingKnown: true, CostKnown: true, UsageKnown: true, PlatformFeeKnown: true},
	}

	at := now.Unix() - 300
	qEntries, err := model.ZTAPIQuotationEntries()
	require.NoError(t, err)

	seededCount := 0
	for _, entry := range qEntries {
		if entry.Status != "mapped" || entry.Modality != "text" {
			continue
		}
		sourceModel := entry.SourceModel
		publicName := entry.PublicName
		forcedSnapID := int64(0)
		if publicName == "zt-claude-sonnet-5" {
			forcedSnapID = 1705
		}

		cfg := model.ZTAPIModelConfig{
			SourceModel: sourceModel, PublicName: &publicName, Family: model.ZTAPIModelFamilyClaude,
			Protocol: entry.Protocol, ProviderFamily: entry.ProviderFamily,
			CacheReadRatio: 1, CacheCreationRatio: 1, CacheCreation5mRatio: 1, CacheCreation1hRatio: 1,
			ImageRatio: 1, AudioRatio: 1, AudioCompletionRatio: 1, EnabledGroups: `["default"]`,
			Version: 1, CreatedAt: at, UpdatedAt: at,
		}
		require.NoError(t, db.Create(&cfg).Error)

		hasEnt := false
		var poolRow model.ZTAPIQuotationRow
		for _, r := range entry.QuoteRows {
			if r.Resource == "\u4f01\u4e1a\u8d44\u6e90" || r.Resource == "\u539f\u5382\u8d44\u6e90" {
				hasEnt = true
				break
			}
			if len(r.RawPriceUSDPerMillion) > 0 {
				poolRow = r
			}
		}

		var ps model.ZTAPIModelPriceSource
		var dims []struct{ name, cost string }
		if hasEnt {
			ps = model.ZTAPIModelPriceSource{
				ModelConfigID: cfg.ID, SourceModel: sourceModel, PricePolicy: "enterprise_40_margin",
				ResourceType: "enterprise", Currency: "USD", SpendTier: "default",
				InputPerMillion: "1.00", OutputPerMillion: "5.00", BillingDimensions: `["input_tokens","output_tokens"]`,
				SaleMultiplier: "1", SourceDocumentChecksum: model.ZTAPIQuotationSHA256,
				Version: 1, OperatorID: 1, QuotationEffectiveAt: at, CreatedAt: at,
			}
			dims = []struct{ name, cost string }{{"input_tokens", "0.50"}, {"output_tokens", "2.50"}}
		} else {
			disc := decimal.RequireFromString(poolRow.DiscountPercent).Div(decimal.NewFromInt(100))
			mulDisc := func(k string) string {
				return decimal.RequireFromString(poolRow.RawPriceUSDPerMillion[k]).Mul(disc).String()
			}
			ps = model.ZTAPIModelPriceSource{
				ModelConfigID: cfg.ID, SourceModel: sourceModel, PricePolicy: poolRow.PricePolicy,
				ResourceType: "pool", Currency: "USD", SpendTier: "default",
				InputPerMillion:        mulDisc("input_tokens"),
				OutputPerMillion:       mulDisc("output_tokens"),
				CacheReadPerMillion:    mulDisc("cache_read"),
				CacheWrite5mPerMillion: mulDisc("cache_write_5m"),
				CacheWrite1hPerMillion: mulDisc("cache_write_1h"),
				BillingDimensions:      `["cache_read","cache_write_1h","cache_write_5m","input_tokens","output_tokens"]`,
				SaleMultiplier:         "1", SourceDocumentChecksum: model.ZTAPIQuotationSHA256,
				Version: 1, OperatorID: 1, QuotationEffectiveAt: at, CreatedAt: at,
			}
			dims = []struct{ name, cost string }{
				{"input_tokens", "1.00"}, {"output_tokens", "5.00"},
				{"cache_read", "0.10"}, {"cache_write_5m", "1.25"}, {"cache_write_1h", "2.00"},
			}
		}
		require.NoError(t, db.Create(&ps).Error)

		preview, err := model.BuildZTAPIModelPricePreview(&ps)
		require.NoError(t, err)
		inF, _ := decimal.RequireFromString(preview.InputSaleUSDPerMillion).Float64()
		outF, _ := decimal.RequireFromString(preview.OutputSaleUSDPerMillion).Float64()

		snap := model.ZTAPIModelPublicationSnapshot{
			ModelConfigID: cfg.ID, ModelVersion: 1, SourceModel: sourceModel, PublicName: publicName,
			Protocol: cfg.Protocol, ProviderFamily: cfg.ProviderFamily, EnabledGroups: cfg.EnabledGroups,
			AllowedChannelIDs: "[2]", PriceSourceID: ps.ID, PricePolicy: ps.PricePolicy, SaleMultiplier: "1",
			InputPricePerMillion: inF, OutputPricePerMillion: outF,
			CacheReadRatio: 1, CacheCreationRatio: 1, CacheCreation5mRatio: 1, CacheCreation1hRatio: 1,
			ImageRatio: 1, AudioRatio: 1, AudioCompletionRatio: 1,
			VerificationIDs: "[]", IdentityUpdatedAt: at, CreatedAt: at,
		}
		if !hasEnt {
			snap.CacheReadRatio = 0.1
			snap.CacheCreation5mRatio = 1.25
			snap.CacheCreation1hRatio = 2.0
		}
		if forcedSnapID != 0 {
			snap.ID = forcedSnapID
		}
		require.NoError(t, db.Create(&snap).Error)
		require.NoError(t, db.Model(&cfg).Updates(map[string]any{"published": true, "publication_snapshot_id": snap.ID}).Error)
		baseline[publicName] = int64(snap.ID)
		seededCount++

		for _, dim := range dims {
			gateItems = append(gateItems, model.ZTAPIReferralPriceGateItem{
				Key: fmt.Sprintf("%s/%s/channel:2/tier:1/%s", sourceModel, cfg.Protocol, dim.name),
				CustomerRevenue: preview.SaleUSD[dim.name], SupplierCostUpperBound: dim.cost, UsageUpperBound: "1",
				BonusRate: "0.05", GroupMultiplier: "1", CashMultiplier: "1", PlatformFee: "0",
				Evidence: "baseline-test", ModelMappingKnown: true, CostKnown: true, UsageKnown: true, PlatformFeeKnown: true,
			})
		}
	}
	require.Equal(t, 39, seededCount)

	oldHash, reqKeys, err := model.ZTAPIReferralCatalogIdentity(context.Background(), db)
	require.NoError(t, err)

	oldAttest := model.ZTAPIReferralCostAttestation{
		Version:             1,
		CatalogSHA256:       oldHash,
		VerifiedAt:          now.Unix() - 120,
		ExpiresAt:           now.Unix() + 86400,
		FinanceCapability:   "referral-v1",
		PlatformFeeKnown:    true,
		PlatformFeeEvidence: "feepay_v2",
		PriceGate: model.ZTAPIReferralPriceGateInput{
			CatalogComplete: true,
			CatalogEvidence: "baseline-39-test",
			RequiredKeys:    reqKeys,
			Items:           gateItems,
		},
	}

	oldDir := filepath.Join(realTmp, "release-"+oldSource, "cost")
	newDir := filepath.Join(realTmp, "release-"+newSource, "cost")
	secDir := filepath.Join(realTmp, "secrets")
	require.NoError(t, os.MkdirAll(oldDir, 0700))
	require.NoError(t, os.MkdirAll(newDir, 0700))
	require.NoError(t, os.MkdirAll(secDir, 0700))

	oldProofPath := filepath.Join(oldDir, "attestation.json")
	require.NoError(t, writeAttestation(oldProofPath, oldAttest))

	targetPath := filepath.Join(newDir, "attestation.json")
	planPath := filepath.Join(secDir, "plan.json")
	credPath := filepath.Join(secDir, "credentials.json")

	return &cliFixture{
		db:         db,
		oldSource:  oldSource,
		newSource:  newSource,
		oldProof:   oldProofPath,
		targetPath: targetPath,
		planPath:   planPath,
		credPath:   credPath,
		baseline:   baseline,
		geminiKey:  "sk-prod-qianxing-gemini4-synthetic-key-15",
		nanoKey:    "sk-prod-qianxing-nano-synthetic-key-16",
		now:        now,
	}
}

func (f *cliFixture) writeJSON0600(t *testing.T, path string, v any) {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, raw, 0600))
}

func (f *cliFixture) execCLI(action string, expectedModels int) (map[string]any, error) {
	out, err := runWithOpener(
		context.Background(),
		action,
		f.planPath,
		f.credPath,
		f.oldProof,
		f.targetPath,
		expectedModels,
		func() (*gorm.DB, func(), error) { return f.db, nil, nil },
		func(time.Time) bool { return true },
		func(context.Context) bool { return true },
	)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	return m, nil
}

func TestS89LaunchCLIGatesPreviewProfitAndAuditedRollback(t *testing.T) {
	f := setupCLIFixture(t)

	// 1. Stage 3 seed MUST succeed WITHOUT gemini_credential_sha256 / nano_credential_sha256
	// (no fake digests or premature credential creation required!).
	seedPlan := s89Plan{
		OldSource:  f.oldSource,
		Source:     f.newSource,
		Evidence:   s89LockedEvidenceSHA256,
		Operator:   1,
		ApprovedAt: f.now.Unix() - 10,
		Baseline:   f.baseline,
	}
	f.writeJSON0600(t, f.planPath, seedPlan)

	// Malformed optional digest must still be rejected even during seed.
	badPlan := seedPlan
	badPlan.GeminiSHA = "not-a-sha256"
	f.writeJSON0600(t, f.planPath, badPlan)
	_, err := f.execCLI("seed", 39)
	require.ErrorContains(t, err, "plan credential digest gate")

	// Valid seed without credentials succeeds and seals 39-model target attestation.json.
	f.writeJSON0600(t, f.planPath, seedPlan)
	seedOut, err := f.execCLI("seed", 39)
	require.NoError(t, err)
	require.Equal(t, "seed", seedOut["action"])
	seedSealBytes, err := os.ReadFile(f.targetPath)
	require.NoError(t, err)

	// Verify 39-model state passes verify -expected-models=39.
	ver39, err := f.execCLI("verify", 39)
	require.NoError(t, err)
	require.EqualValues(t, 39, ver39["models"])

	// 2. preview without credential digests in plan MUST fail closed before touching DB.
	_, err = f.execCLI("preview", 45)
	require.ErrorContains(t, err, "preview/apply require distinct gemini_credential_sha256 and nano_credential_sha256")

	// Populate real distinct credential digests & credentials.json for Stage 4.
	fullPlan := seedPlan
	fullPlan.GeminiSHA = common.HashZTAPIKey(f.geminiKey)
	fullPlan.NanoSHA = common.HashZTAPIKey(f.nanoKey)
	f.writeJSON0600(t, f.planPath, fullPlan)
	f.writeJSON0600(t, f.credPath, s89Credentials{Gemini: f.geminiKey, Nano: f.nanoKey})

	// 3. Item ① Proof: preview BEFORE migrate-schema MUST fail closed with ErrZTAPIS89SchemaNotReady
	// and MUST NOT execute AutoMigrate or create nano_gates / nano_receipts!
	require.False(t, f.db.Migrator().HasTable(&model.NanoGate{}))
	require.False(t, f.db.Migrator().HasTable(&model.NanoReceipt{}))
	_, err = f.execCLI("preview", 45)
	require.ErrorIs(t, err, model.ErrZTAPIS89SchemaNotReady)
	require.False(t, f.db.Migrator().HasTable(&model.NanoGate{}), "preview must never create nano_gates")
	require.False(t, f.db.Migrator().HasTable(&model.NanoReceipt{}), "preview must never create nano_receipts")

	// Run standalone auditable DDL stage: -action=migrate-schema (works even with seedPlan without credentials!).
	f.writeJSON0600(t, f.planPath, seedPlan)
	migOut, err := f.execCLI("migrate-schema", 39)
	require.NoError(t, err)
	require.Equal(t, true, migOut["schema_verified"])
	require.True(t, f.db.Migrator().HasTable(&model.NanoGate{}))
	require.True(t, f.db.Migrator().HasTable(&model.NanoReceipt{}))

	f.writeJSON0600(t, f.planPath, fullPlan)

	// 4. Item ② Proof: preview MUST run full 45-model all-bucket ReadZTAPIProfitCatalog + NanoGate check before rollback!
	// Drill 4A (failure drill inside verifyProfitCatalog during preview): install a temporary trigger that pauses
	// zt-nano-banana-3 on insert so BuildZTAPIS89ReferralTransition & requireReady succeed, and ONLY verifyProfitCatalog(45)
	// catches the failure before rolling back!
	require.NoError(t, f.db.Exec(`CREATE TRIGGER s89_test_pause_gate AFTER INSERT ON nano_gates BEGIN UPDATE nano_gates SET paused = 1 WHERE public = 'zt-nano-banana-3'; END;`).Error)
	_, err = f.execCLI("preview", 45)
	require.ErrorContains(t, err, "nano gate closed for active model zt-nano-banana-3")

	// Drill 5 (apply failure drill): with the same post-transition failure active, apply stages transition seal on disk,
	// hits verifyProfitCatalog(45) failure, rolls back DB to 39 models, AND restores targetPath to clean 39-model seal!
	_, err = f.execCLI("apply", 45)
	require.ErrorContains(t, err, "nano gate closed for active model zt-nano-banana-3")
	require.NoError(t, f.db.Exec(`DROP TRIGGER s89_test_pause_gate;`).Error)
	restoredAfterFailedApply, err := os.ReadFile(f.targetPath)
	require.NoError(t, err)
	var checkRestored model.ZTAPIReferralCostAttestation
	require.NoError(t, json.Unmarshal(restoredAfterFailedApply, &checkRestored))
	require.Empty(t, checkRestored.TransitionCatalogSHA256, "failed apply must restore clean 39-model seal without dangling transition")

	// Drill 4B (MeetsFloor < 5% rejection drill in preview): set a baseline bucket to razor-thin revenue ("0.52" vs cost "0.50" -> fails < 5% floor)
	var thinAttest model.ZTAPIReferralCostAttestation
	require.NoError(t, json.Unmarshal(seedSealBytes, &thinAttest))
	origSale := thinAttest.PriceGate.Items[2].CustomerRevenue
	thinAttest.PriceGate.Items[2].CustomerRevenue = "0.52"
	require.NoError(t, writeAttestation(f.targetPath, thinAttest))
	badFX := model.ZTAPIFXPolicy{
		MarketCNYPerUSDT: "8.4800000000", StopLossCNY: "0.3700000000",
		PlatformCNYPerUSDT: "6.6300000000", UpstreamCNYPerUSD: "8.4800000000",
		UpstreamSource: "okx", UpstreamRateDate: "2027-01-01", MarketSource: "okx",
		Reason: "s89-thin-fx-drill", OperatorID: 1, CreatedAt: f.now.Unix() + 10,
	}
	require.NoError(t, f.db.Create(&badFX).Error)
	_, err = f.execCLI("preview", 45)
	require.Error(t, err, "preview must reject when any bucket fails 5% net margin floor")
	require.NoError(t, f.db.Delete(&badFX).Error)
	thinAttest.PriceGate.Items[2].CustomerRevenue = origSale
	require.NoError(t, writeAttestation(f.targetPath, thinAttest))
	seedSealBytes, err = os.ReadFile(f.targetPath)
	require.NoError(t, err)

	// Drill 4C (positive preview): preview passes 45-model all-bucket profit check AND leaves ZERO persistent DB or file mutations!
	prevOut, err := f.execCLI("preview", 45)
	require.NoError(t, err)
	require.Equal(t, "preview", prevOut["action"])
	profitMap, ok := prevOut["profit"].(map[string]any)
	require.True(t, ok)
	require.EqualValues(t, 45, profitMap["models"])
	require.EqualValues(t, 37*2+2*5+3*4+3*1, profitMap["buckets"])
	require.Equal(t, true, profitMap["all_meet_floor"])

	// Verify ZERO persistent side effects after preview!
	var pubCount, ch1516Count, gateCount int64
	require.NoError(t, f.db.Model(&model.ZTAPIModelConfig{}).Where("published = ?", true).Count(&pubCount).Error)
	require.EqualValues(t, 39, pubCount)
	require.NoError(t, f.db.Model(&model.Channel{}).Where("id IN ?", []int{15, 16}).Count(&ch1516Count).Error)
	require.Zero(t, ch1516Count)
	require.NoError(t, f.db.Model(&model.NanoGate{}).Count(&gateCount).Error)
	require.Zero(t, gateCount)
	afterPreviewSealBytes, err := os.ReadFile(f.targetPath)
	require.NoError(t, err)
	require.Equal(t, string(seedSealBytes), string(afterPreviewSealBytes), "preview must never modify attestation.json on disk")

	// 6. Formal apply (39 -> 45) + verify (45 models)!
	appOut, err := f.execCLI("apply", 45)
	require.NoError(t, err)
	require.Equal(t, "apply", appOut["action"])

	ver45, err := f.execCLI("verify", 45)
	require.NoError(t, err)
	require.EqualValues(t, 45, ver45["models"])
	require.Equal(t, true, ver45["all_meet_floor"])
	for _, alias := range []string{"zt-nano-banana-pro", "zt-nano-banana-2", "zt-nano-banana-3"} {
		require.True(t, model.NanoAvailable(f.db, alias), alias)
	}

	// 7. Item ③ Proof: Audited rollback drills (in-flight protection, receipt preservation, NanoGate.Paused=true, 39-model seal)!
	// Drill 7A: Active in-flight reserved settlement MUST block rollback-preview & rollback!
	inFlight := model.ZTAPIRequestSettlement{
		OperationID: "op-inflight-1", RequestID: "req-inflight-1", UserID: 101, TokenID: 1,
		PublicModel: "zt-gemini-4-hydrogen", PriceSnapshotJSON: "{}", Status: model.ZTAPISettlementReserved,
		ReservedQuota: 1000, InitialReservedQuota: 1000, UsageJSON: "{}", ChargeDimensionsJSON: "{}", MissingDimensionsJSON: "[]",
		CreatedAt: f.now, UpdatedAt: f.now,
	}
	require.NoError(t, f.db.Create(&inFlight).Error)
	_, err = f.execCLI("rollback", 39)
	require.ErrorIs(t, err, model.ErrZTAPIS89RollbackInFlight)

	// Transition in-flight settlement to pending (e.g. awaiting T-01G statement reconciliation),
	// and insert an active nano_receipts 'writing' row -> MUST also block rollback!
	require.NoError(t, f.db.Model(&inFlight).Update("status", model.ZTAPISettlementPending).Error)
	nanoRcpt := model.NanoReceipt{
		SettlementID: 9001, Digest: strings.Repeat("e", 64), Public: "zt-nano-banana-3",
		State: "writing", SupplierQuota: 100000, CreatedAt: f.now,
	}
	require.NoError(t, f.db.Create(&nanoRcpt).Error)
	_, err = f.execCLI("rollback-preview", 39)
	require.ErrorIs(t, err, model.ErrZTAPIS89RollbackInFlight)

	// Transition nano_receipts to NanoUnknown (awaiting reconcileNanoLosses late bill) ->
	// rollback MUST now succeed AND preserve both the pending settlement and nano_receipts row untouched!
	require.NoError(t, f.db.Model(&model.NanoReceipt{}).Where("settlement_id = ?", 9001).Update("state", model.NanoUnknown).Error)

	seal45Bytes, err := os.ReadFile(f.targetPath)
	require.NoError(t, err)

	// Drill 7B: rollback-preview runs 39-model profit & readiness verification with ZERO persistent DB or file change!
	rbPrev, err := f.execCLI("rollback-preview", 39)
	require.NoError(t, err)
	require.Equal(t, "rollback-preview", rbPrev["action"])
	afterRbPrevSeal, err := os.ReadFile(f.targetPath)
	require.NoError(t, err)
	require.Equal(t, string(seal45Bytes), string(afterRbPrevSeal))
	require.True(t, model.NanoAvailable(f.db, "zt-nano-banana-pro"), "rollback-preview must roll back gate pause")

	// Drill 7C: Formal audited rollback (45 -> 39) + verify -expected-models=39!
	rbOut, err := f.execCLI("rollback", 39)
	require.NoError(t, err)
	require.Equal(t, "rollback", rbOut["action"])

	verAfterRb, err := f.execCLI("verify", 39)
	require.NoError(t, err)
	require.EqualValues(t, 39, verAfterRb["models"])
	require.Equal(t, true, verAfterRb["all_meet_floor"])

	// Verify NanoGate.Paused == true for all 3 Nano models!
	for _, alias := range []string{"zt-nano-banana-pro", "zt-nano-banana-2", "zt-nano-banana-3"} {
		var g model.NanoGate
		require.NoError(t, f.db.Where("public = ?", alias).Take(&g).Error)
		require.True(t, g.Paused, "NanoGate.Paused must be true after rollback: %s", alias)
		require.False(t, model.NanoAvailable(f.db, alias))
	}

	// Verify pending settlement, nano_receipts, snapshots, and encrypted channels #15/#16 are 100% preserved!
	var preservedSettle model.ZTAPIRequestSettlement
	require.NoError(t, f.db.First(&preservedSettle, inFlight.ID).Error)
	require.Equal(t, model.ZTAPISettlementPending, preservedSettle.Status)

	var preservedNano model.NanoReceipt
	require.NoError(t, f.db.Where("settlement_id = ?", 9001).Take(&preservedNano).Error)
	require.Equal(t, model.NanoUnknown, preservedNano.State)

	var keptChannels int64
	require.NoError(t, f.db.Model(&model.Channel{}).
		Where("id IN ? AND ztapi_managed = ? AND ztapi_key_ciphertext <> ''", []int{15, 16}, true).
		Count(&keptChannels).Error)
	require.EqualValues(t, 2, keptChannels)
}

func TestS89LaunchCLIBinarySubprocessGates(t *testing.T) {
	binName := "ztapi-s89-launch-testbin"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(t.TempDir(), binName)
	goBin := filepath.Join(runtime.GOROOT(), "bin", "go")
	if runtime.GOOS == "windows" {
		goBin += ".exe"
	}
	buildCmd := exec.Command(goBin, "build", "-o", binPath, ".")
	buildOut, err := buildCmd.CombinedOutput()
	require.NoErrorf(t, err, "build CLI binary failed: %s", string(buildOut))

	// 1. Unknown action must fail closed with exit code 1.
	out, err := exec.Command(binPath, "-action=drop-all").CombinedOutput()
	require.Error(t, err)
	require.Contains(t, string(out), "invalid action")

	// 2. Relative or unreadable/bad-perm plan file must fail plan gate before DB connect.
	out, err = exec.Command(binPath, "-action=seed", "-plan=relative.json").CombinedOutput()
	require.Error(t, err)
	require.Contains(t, string(out), "plan gate")

	roPlan := filepath.Join(t.TempDir(), "ro-plan.json")
	require.NoError(t, os.WriteFile(roPlan, []byte(`{}`), 0400))
	_ = os.Chmod(roPlan, 0400)
	t.Cleanup(func() { _ = os.Chmod(roPlan, 0600) })
	out, err = exec.Command(binPath, "-action=seed", "-plan="+roPlan).CombinedOutput()
	require.Error(t, err)
	require.Contains(t, string(out), "plan gate")
}
