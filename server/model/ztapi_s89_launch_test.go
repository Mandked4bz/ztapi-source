package model

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestZTAPIS89UnifiedLaunchAndReferralCatalogGate(t *testing.T) {
	t.Setenv("ZTAPI_UPSTREAM_MASTER_KEY", strings.Repeat("synthetic", 5))
	t.Setenv("ZTAPI_PROFIT_PUBLICATION_HMAC", strings.Repeat("4c", 32))
	t.Setenv("ZTAPI_SOURCE_COMMIT", strings.Repeat("b", 40))

	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "s89_launch.sqlite")), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	prevDB := DB
	prevW, prevF := ZTAPIReferralWorkerCapabilityCheck, ZTAPIReferralFinanceCapabilityCheck
	DB = db
	ZTAPIReferralWorkerCapabilityCheck = func(time.Time) bool { return true }
	ZTAPIReferralFinanceCapabilityCheck = func(context.Context) bool { return true }
	t.Cleanup(func() {
		DB = prevDB
		ZTAPIReferralWorkerCapabilityCheck, ZTAPIReferralFinanceCapabilityCheck = prevW, prevF
		_ = sqlDB.Close()
	})

	require.NoError(t, db.AutoMigrate(
		&Channel{}, &Ability{}, &ZTAPICatalogLock{}, &ZTAPIModelConfig{}, &Option{},
		&ZTAPIAuditEvent{}, &ZTAPIModelPublicationSnapshot{}, &ZTAPIModelPriceSource{},
		&ZTAPIFXPolicy{}, &ZTAPIHealthState{}, &ZTAPIHealthEvent{}, &NanoGate{}, &NanoReceipt{},
		&ZTAPIModelVerification{},
	))
	require.NoError(t, MigrateZTAPIXcloudSampleMargin(db))

	now := time.Now().UTC().Truncate(time.Second)
	require.NoError(t, db.Create(&ZTAPIFXPolicy{
		MarketCNYPerUSDT:   "7.0000000000",
		StopLossCNY:        "0.3700000000",
		PlatformCNYPerUSDT: "6.6300000000",
		UpstreamCNYPerUSD:  "6.6300000000",
		UpstreamSource:     "okx",
		UpstreamRateDate:   "2027-01-01",
		MarketSource:       "okx",
		Reason:             "s89-test",
		OperatorID:         1,
		CreatedAt:          now.Unix(),
	}).Error)

	// Verify VerifiedS89Nano1KSpecs builds all 7 verified 1K ratios (gen+edit) with exact dimensions & quotas!
	for _, tc := range []struct {
		src       string
		wantUSD   string
		wantQuota int64
		want916   string
	}{
		{"nano-banana-pro", "0.08", 40000, "768x1376"},
		{"nano-banana-2", "0.06", 30000, "768x1376"},
		{"nano-banana-3", "0.05", 25000, "756x1344"},
	} {
		specs, ok := VerifiedS89Nano1KSpecs(tc.src)
		require.True(t, ok, tc.src)
		require.Len(t, specs, 7)
		for _, s := range specs {
			require.Equal(t, "1K", s.Resolution)
			require.Equal(t, tc.wantUSD, s.SaleUSD)
			require.Equal(t, tc.wantQuota, s.SaleQuota)
			require.EqualValues(t, 100000, s.SupplierQuota)
			require.True(t, s.AllowGeneration && s.AllowEdit)
			if s.AspectRatio == "9:16" {
				require.Equal(t, tc.want916, s.Size)
			}
		}
	}

	// Publish the 6 S-89 models directly into a synthetic test catalog and verify:
	// 1) ZTAPIReferralCatalogIdentity succeeds on both Gemini-4 profit snapshots and Nano-v2 multi-ratio snapshots;
	// 2) VerifiedZTAPIProfitBase succeeds on NanoPolicy snapshots (used by health worker);
	// 3) ProductionZTAPIReferralReadiness + EvaluateZTAPIReferralPriceGate + ReadZTAPIProfitCatalog pass 100%;
	// 4) ListZTAPIPublicCatalog exposes all 6 models with exact official benchmarks (including Nano 3 $0.0336 vs 0.05 U).
	origin := ztapiQianxingProductionOrigin
	ch15 := Channel{
		Id: 15, Name: "Qianxing Gemini 4", Type: 1, Status: common.ChannelStatusEnabled,
		BaseURL: &origin, Key: "sk-synthetic-gemini-15", Models: "gemini-4-hydrogen,gemini-4-neon,gemini-helium",
		Group: "default", CreatedTime: now.Unix(), ZTAPIManaged: true, ZTAPIFamily: ZTAPIModelFamilyGemini,
	}
	require.NoError(t, db.Create(&ch15).Error)
	require.NoError(t, ch15.AddAbilities(db))

	ch16 := Channel{
		Id: 16, Name: "Qianxing Nano Image", Type: 1, Status: common.ChannelStatusEnabled,
		BaseURL: &origin, Key: "sk-synthetic-nano-16", Models: "nano-banana-2,nano-banana-3,nano-banana-pro",
		Group: "default", CreatedTime: now.Unix(), ZTAPIManaged: true, ZTAPIFamily: ZTAPIModelFamilyGemini,
	}
	require.NoError(t, db.Create(&ch16).Error)
	require.NoError(t, ch16.AddAbilities(db))

	// Seed a dummy initial model so we can also test BuildZTAPIS89ReferralTransition delta (+15 keys).
	baseAttest := ZTAPIReferralCostAttestation{
		Version:             1,
		VerifiedAt:          now.Unix() - 60,
		ExpiresAt:           now.Unix() + 86400,
		FinanceCapability:   "referral-v1",
		PlatformFeeKnown:    true,
		PlatformFeeEvidence: "feepay_v2",
		PriceGate: ZTAPIReferralPriceGateInput{
			CatalogComplete: true,
			CatalogEvidence: "s89-verified-test-catalog",
			RequiredKeys:    []string{"hosted-tools/fetch", "hosted-tools/search"},
			Items: []ZTAPIReferralPriceGateItem{
				{Key: "hosted-tools/fetch", CustomerRevenue: "0", SupplierCostUpperBound: "0", UsageUpperBound: "1", BonusRate: "0.05", GroupMultiplier: "1", CashMultiplier: "1", PlatformFee: "0", Evidence: "disabled", ModelMappingKnown: true, CostKnown: true, UsageKnown: true, PlatformFeeKnown: true},
				{Key: "hosted-tools/search", CustomerRevenue: "0", SupplierCostUpperBound: "0", UsageUpperBound: "1", BonusRate: "0.05", GroupMultiplier: "1", CashMultiplier: "1", PlatformFee: "0", Evidence: "disabled", ModelMappingKnown: true, CostKnown: true, UsageKnown: true, PlatformFeeKnown: true},
			},
		},
	}

	// Publish 3 Gemini 4 + 3 Nano 7-ratio 1K models using the exact production logic!
	at := now.Unix()
	for _, source := range s89GeminiLaunchSources {
		alias := "zt-" + source
		cfg := ZTAPIModelConfig{
			SourceModel: source, PublicName: &alias, Family: ZTAPIModelFamilyGemini,
			Protocol: ZTAPIProtocolOpenAICompatible, ProviderFamily: ZTAPIProviderGoogle,
			CacheReadRatio: 0.05, CacheCreationRatio: 1.25, CacheCreation5mRatio: 1.25, CacheCreation1hRatio: 1.25,
			ImageRatio: 1, AudioRatio: 1, AudioCompletionRatio: 1, EnabledGroups: `["default"]`, Version: 1, CreatedAt: at, UpdatedAt: at,
		}
		require.NoError(t, db.Create(&cfg).Error)
		cost, e := BuildZTAPIQianxingProcurementSource(source, cfg.ID, 1, at, geminiReceiptDigest)
		require.NoError(t, e)
		retail := geminiRetail(cost)
		retail.CreatedAt, cost.CreatedAt = at, at
		require.NoError(t, db.Create(&retail).Error)
		require.NoError(t, db.Create(&cost).Error)
		preview, e := BuildZTAPIModelPricePreview(&retail)
		require.NoError(t, e)
		inP, _ := decimal.RequireFromString(preview.InputSaleUSDPerMillion).Float64()
		outP, _ := decimal.RequireFromString(preview.OutputSaleUSDPerMillion).Float64()
		base := ZTAPIModelPublicationSnapshot{
			ModelConfigID: cfg.ID, ModelVersion: 1, SourceModel: source, PublicName: alias,
			Protocol: cfg.Protocol, ProviderFamily: cfg.ProviderFamily, EnabledGroups: cfg.EnabledGroups,
			AllowedChannelIDs: "[15]", PriceSourceID: retail.ID, QianxingCostSourceID: cost.ID,
			PricePolicy: geminiCandidatePolicy, SaleMultiplier: "1", TokenPriceRulesJSON: retail.TokenPriceRulesJSON,
			InputPricePerMillion: inP, OutputPricePerMillion: outP, CacheReadRatio: 0.05, CacheCreationRatio: 1.25,
			CacheCreation5mRatio: 1.25, CacheCreation1hRatio: 1.25, ImageRatio: 1, AudioRatio: 1, AudioCompletionRatio: 1,
			VerificationIDs: "[]", IdentityUpdatedAt: at, CreatedAt: at,
		}
		require.NoError(t, db.Create(&base).Error)
		require.NoError(t, db.First(&base, base.ID).Error)
		proof := ztapiProfitPublicationEvidence{BaseID: base.ID, BaseUpdatedAt: at, PreviousID: base.ID, Version: 2, IssuedAt: at, OperatorID: 1, FXPolicyID: 1, FX: "7", BaseSHA256: ztapiProfitBaseSHA(base)}
		for _, dim := range preview.BillingDimensions {
			cU := decimal.RequireFromString(ztapiPriceSourceValues(&cost)[dim]).DivRound(decimal.RequireFromString("6.63"), 16)
			sU := decimal.RequireFromString(preview.SaleUSD[dim])
			pct, pass := ZTAPIProfitPercent(cU, sU, decimal.NewFromInt(7))
			require.True(t, pass)
			proof.Buckets = append(proof.Buckets, ZTAPIProfitBucket{Key: source + "/" + cfg.Protocol + "/channel:15/tier:1/" + dim, CostU: cU.String(), SaleU: sU.String(), ProfitPct: pct.String(), MeetsFloor: pass})
		}
		next, e := buildZTAPIProfitSnapshot(base, proof)
		require.NoError(t, e)
		rawP, _ := json.Marshal(proof)
		next.ProfitEvidenceJSON = string(rawP)
		next.ProfitEvidenceMAC, e = ztapiProfitPublicationMAC(next.ProfitEvidenceJSON)
		require.NoError(t, e)
		require.NoError(t, db.Create(&next).Error)
		require.NoError(t, db.Model(&cfg).Updates(map[string]any{"published": true, "version": 2, "publication_snapshot_id": next.ID}).Error)
		require.NoError(t, db.Create(&ZTAPIHealthState{ModelID: cfg.ID, Generation: 1, Open: false, UpdatedAt: at}).Error)

		items, e := ztapiQianxingReferralItems(base, cost)
		require.NoError(t, e)
		require.Len(t, items, 4)
		baseAttest.PriceGate.Items = append(baseAttest.PriceGate.Items, items...)
	}

	for _, source := range s89NanoLaunchSources {
		alias := "zt-" + source
		specs, ok := VerifiedS89Nano1KSpecs(source)
		require.True(t, ok)
		cfg := ZTAPIModelConfig{
			SourceModel: source, PublicName: &alias, Family: ZTAPIModelFamilyGemini,
			Protocol: ZTAPIProtocolOpenAICompatible, ProviderFamily: ZTAPIProviderGoogle,
			EnabledGroups: `["default"]`, Version: 1, CreatedAt: at, UpdatedAt: at,
		}
		require.NoError(t, db.Create(&cfg).Error)
		ps := ZTAPIModelPriceSource{
			ModelConfigID: cfg.ID, SourceModel: source, PricePolicy: NanoPolicy, ResourceType: "pool",
			Currency: "CNY", SpendTier: "nano-banana-pro", ImageUnitCost: "0.2", BillingDimensions: `["image_count"]`,
			PlatformCNYPerUnit: "6.63", CNYPerUSD: "6.63", SaleMultiplier: "1", SourceDocumentChecksum: nanoProof,
			Version: 1, OperatorID: 1, QuotationEffectiveAt: at, CreatedAt: at,
		}
		require.NoError(t, db.Create(&ps).Error)
		snap := ZTAPIModelPublicationSnapshot{
			ModelConfigID: cfg.ID, ModelVersion: 1, SourceModel: source, PublicName: alias,
			Protocol: cfg.Protocol, ProviderFamily: cfg.ProviderFamily, EnabledGroups: cfg.EnabledGroups,
			AllowedChannelIDs: "[16]", PriceSourceID: ps.ID, PricePolicy: NanoPolicy, SaleMultiplier: "1",
			VerificationIDs: "[]", IdentityUpdatedAt: at, CreatedAt: at,
		}
		evStr, evOK := nanoEvidenceForSpecs(&snap, specs)
		require.True(t, evOK)
		snap.ProfitEvidenceJSON = evStr
		snap.ProfitEvidenceMAC, err = ztapiProfitPublicationMAC(evStr)
		require.NoError(t, err)
		require.NoError(t, db.Create(&snap).Error)
		require.NoError(t, db.Create(&NanoGate{Public: alias, Paused: false}).Error)
		require.NoError(t, db.Model(&cfg).Updates(map[string]any{"published": true, "publication_snapshot_id": snap.ID}).Error)
		require.NoError(t, db.Create(&ZTAPIHealthState{ModelID: cfg.ID, Generation: 1, Open: false, UpdatedAt: at}).Error)

		// Health worker path check: VerifiedZTAPIProfitBase MUST succeed on NanoPolicy!
		verifiedBase, verr := VerifiedZTAPIProfitBase(db, &snap)
		require.NoError(t, verr)
		require.Equal(t, snap.ID, verifiedBase.ID)

		nanoItem, ierr := ztapiS89NanoReferralItem(snap)
		require.NoError(t, ierr)
		baseAttest.PriceGate.Items = append(baseAttest.PriceGate.Items, nanoItem)
	}

	ctx := context.Background()
	catHash, reqKeys, err := ZTAPIReferralCatalogIdentity(ctx, db)
	require.NoError(t, err)
	require.Len(t, reqKeys, 2+12+3)
	baseAttest.CatalogSHA256 = catHash
	baseAttest.PriceGate.RequiredKeys = reqKeys

	attestFile := filepath.Join(t.TempDir(), "attestation.json")
	rawAttest, err := json.Marshal(baseAttest)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(attestFile, rawAttest, 0600))
	t.Setenv("ZTAPI_REFERRAL_COST_ATTESTATION_FILE", attestFile)

	readiness, blockers, err := ProductionZTAPIReferralReadiness(ctx, db, now)
	require.NoError(t, err)
	require.Empty(t, blockers)
	require.True(t, readiness.FinanceReady && readiness.WorkerReady)

	profitCat, err := ReadZTAPIProfitCatalog(ctx, db, now)
	require.NoError(t, err)
	require.Len(t, profitCat.Buckets, 6)
	for src, bkts := range profitCat.Buckets {
		for _, b := range bkts {
			require.True(t, b.MeetsFloor, fmt.Sprintf("%s %s failed floor: pct=%s", src, b.Key, b.ProfitPct))
		}
	}

	InvalidateZTAPIAliasCache()
	pubCat, err := ListZTAPIPublicCatalog()
	require.NoError(t, err)
	require.Len(t, pubCat, 6)
	byName := map[string]ZTAPIPublicCatalogItem{}
	for _, item := range pubCat {
		byName[item.ModelName] = item
	}
	// Verify all 3 Nano models expose 7 render_options (1K), SupportsEdits=true, and exact official output USD benchmarks!
	for _, tc := range []struct {
		name, sale, off string
	}{
		{"zt-nano-banana-pro", "0.08", "0.134"},
		{"zt-nano-banana-2", "0.06", "0.067"},
		{"zt-nano-banana-3", "0.05", "0.0336"},
	} {
		it, ok := byName[tc.name]
		require.True(t, ok, tc.name)
		require.NotNil(t, it.ImageCapabilities)
		require.True(t, it.ImageCapabilities.SupportsEdits)
		require.Len(t, it.ImageCapabilities.RenderOptions, 7)
		require.Empty(t, it.ImageCapabilities.AllowedRequests, "symmetric 7/7 gen+edit needs no asymmetric restriction list")
		require.Len(t, it.PricingRules, 1)
		require.Equal(t, tc.sale, it.PricingRules[0].SaleUSD["image"])
		require.Equal(t, tc.off, it.PricingRules[0].OfficialUSD["image"])
		require.NotNil(t, it.OfficialReference)
	}
}

func TestApplyAndRollbackZTAPIS89LaunchDirectModelAPI(t *testing.T) {
	t.Setenv("ZTAPI_UPSTREAM_MASTER_KEY", strings.Repeat("synthetic", 5))
	t.Setenv("ZTAPI_PROFIT_PUBLICATION_HMAC", strings.Repeat("4c", 32))
	t.Setenv("ZTAPI_SOURCE_COMMIT", strings.Repeat("d", 40))

	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "s89_direct_api.sqlite")), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	prevDB := DB
	prevW, prevF := ZTAPIReferralWorkerCapabilityCheck, ZTAPIReferralFinanceCapabilityCheck
	DB = db
	ZTAPIReferralWorkerCapabilityCheck = func(time.Time) bool { return true }
	ZTAPIReferralFinanceCapabilityCheck = func(context.Context) bool { return true }
	t.Cleanup(func() {
		DB = prevDB
		ZTAPIReferralWorkerCapabilityCheck, ZTAPIReferralFinanceCapabilityCheck = prevW, prevF
		_ = sqlDB.Close()
	})

	require.NoError(t, db.AutoMigrate(
		&Channel{}, &Ability{}, &ZTAPICatalogLock{}, &ZTAPIModelConfig{}, &Option{},
		&ZTAPIAuditEvent{}, &ZTAPIModelPublicationSnapshot{}, &ZTAPIModelPriceSource{},
		&ZTAPIFXPolicy{}, &ZTAPIHealthState{}, &ZTAPIHealthEvent{}, &ZTAPIModelVerification{},
		&ZTAPIRequestSettlement{},
	))
	now := time.Now().UTC().Truncate(time.Second)
	require.NoError(t, db.Create(&ZTAPIFXPolicy{
		MarketCNYPerUSDT: "7.0000000000", StopLossCNY: "0.3700000000",
		PlatformCNYPerUSDT: "6.6300000000", UpstreamCNYPerUSD: "6.6300000000",
		UpstreamSource: "okx", UpstreamRateDate: "2027-01-01", MarketSource: "okx",
		Reason: "s89-direct", OperatorID: 1, CreatedAt: now.Unix(),
	}).Error)

	origin := ztapiQianxingProductionOrigin
	require.NoError(t, db.Create(&Channel{Id: 2, Name: "Base2", Type: 1, Status: 1, BaseURL: &origin, Key: "sk-base", Models: "m", Group: "default", ZTAPIManaged: true}).Error)

	expected := make(map[string]int64, 39)
	gateItems := []ZTAPIReferralPriceGateItem{
		{Key: "hosted-tools/fetch", CustomerRevenue: "0", SupplierCostUpperBound: "0", UsageUpperBound: "1", BonusRate: "0.05", GroupMultiplier: "1", CashMultiplier: "1", PlatformFee: "0", Evidence: "disabled", ModelMappingKnown: true, CostKnown: true, UsageKnown: true, PlatformFeeKnown: true},
		{Key: "hosted-tools/search", CustomerRevenue: "0", SupplierCostUpperBound: "0", UsageUpperBound: "1", BonusRate: "0.05", GroupMultiplier: "1", CashMultiplier: "1", PlatformFee: "0", Evidence: "disabled", ModelMappingKnown: true, CostKnown: true, UsageKnown: true, PlatformFeeKnown: true},
	}
	at := now.Unix() - 60
	qEntries, err := ZTAPIQuotationEntries()
	require.NoError(t, err)
	for _, entry := range qEntries {
		if entry.Status != "mapped" || entry.Modality != "text" {
			continue
		}
		src, pub := entry.SourceModel, entry.PublicName
		cfg := ZTAPIModelConfig{SourceModel: src, PublicName: &pub, Family: ZTAPIModelFamilyClaude, Protocol: entry.Protocol, ProviderFamily: entry.ProviderFamily, EnabledGroups: `["default"]`, Version: 1, CreatedAt: at, UpdatedAt: at}
		require.NoError(t, db.Create(&cfg).Error)

		hasEnt := false
		var poolRow ZTAPIQuotationRow
		for _, r := range entry.QuoteRows {
			if r.Resource == "\u4f01\u4e1a\u8d44\u6e90" || r.Resource == "\u539f\u5382\u8d44\u6e90" {
				hasEnt = true
				break
			}
			if len(r.RawPriceUSDPerMillion) > 0 {
				poolRow = r
			}
		}
		var ps ZTAPIModelPriceSource
		var dims []struct{ name, cost string }
		if hasEnt {
			ps = ZTAPIModelPriceSource{ModelConfigID: cfg.ID, SourceModel: src, PricePolicy: "enterprise_40_margin", ResourceType: "enterprise", Currency: "USD", SpendTier: "default", InputPerMillion: "1.00", OutputPerMillion: "5.00", BillingDimensions: `["input_tokens","output_tokens"]`, SaleMultiplier: "1", SourceDocumentChecksum: ZTAPIQuotationSHA256, Version: 1, OperatorID: 1, QuotationEffectiveAt: at, CreatedAt: at}
			dims = []struct{ name, cost string }{{"input_tokens", "0.50"}, {"output_tokens", "2.50"}}
		} else {
			disc := decimal.RequireFromString(poolRow.DiscountPercent).Div(decimal.NewFromInt(100))
			mulDisc := func(k string) string { return decimal.RequireFromString(poolRow.RawPriceUSDPerMillion[k]).Mul(disc).String() }
			ps = ZTAPIModelPriceSource{
				ModelConfigID: cfg.ID, SourceModel: src, PricePolicy: poolRow.PricePolicy, ResourceType: "pool", Currency: "USD", SpendTier: "default",
				InputPerMillion: mulDisc("input_tokens"), OutputPerMillion: mulDisc("output_tokens"),
				CacheReadPerMillion: mulDisc("cache_read"), CacheWrite5mPerMillion: mulDisc("cache_write_5m"), CacheWrite1hPerMillion: mulDisc("cache_write_1h"),
				BillingDimensions: `["cache_read","cache_write_1h","cache_write_5m","input_tokens","output_tokens"]`, SaleMultiplier: "1", SourceDocumentChecksum: ZTAPIQuotationSHA256, Version: 1, OperatorID: 1, QuotationEffectiveAt: at, CreatedAt: at,
			}
			dims = []struct{ name, cost string }{{"input_tokens", "1.00"}, {"output_tokens", "5.00"}, {"cache_read", "0.10"}, {"cache_write_5m", "1.25"}, {"cache_write_1h", "2.00"}}
		}
		require.NoError(t, db.Create(&ps).Error)
		pv, err := BuildZTAPIModelPricePreview(&ps)
		require.NoError(t, err)
		inF, _ := decimal.RequireFromString(pv.InputSaleUSDPerMillion).Float64()
		outF, _ := decimal.RequireFromString(pv.OutputSaleUSDPerMillion).Float64()
		snap := ZTAPIModelPublicationSnapshot{ModelConfigID: cfg.ID, ModelVersion: 1, SourceModel: src, PublicName: pub, Protocol: cfg.Protocol, ProviderFamily: cfg.ProviderFamily, EnabledGroups: cfg.EnabledGroups, AllowedChannelIDs: "[2]", PriceSourceID: ps.ID, PricePolicy: ps.PricePolicy, SaleMultiplier: "1", InputPricePerMillion: inF, OutputPricePerMillion: outF, CacheReadRatio: 1, CacheCreationRatio: 1, CacheCreation5mRatio: 1, CacheCreation1hRatio: 1, ImageRatio: 1, AudioRatio: 1, AudioCompletionRatio: 1, VerificationIDs: "[]", IdentityUpdatedAt: at, CreatedAt: at}
		if !hasEnt {
			snap.CacheReadRatio, snap.CacheCreation5mRatio, snap.CacheCreation1hRatio = 0.1, 1.25, 2.0
		}
		if pub == "zt-claude-sonnet-5" {
			snap.ID = 1705
		}
		require.NoError(t, db.Create(&snap).Error)
		require.NoError(t, db.Model(&cfg).Updates(map[string]any{"published": true, "publication_snapshot_id": snap.ID}).Error)
		expected[pub] = int64(snap.ID)
		for _, dim := range dims {
			gateItems = append(gateItems,
				ZTAPIReferralPriceGateItem{Key: src + "/" + cfg.Protocol + "/channel:2/tier:1/" + dim.name, CustomerRevenue: pv.SaleUSD[dim.name], SupplierCostUpperBound: dim.cost, UsageUpperBound: "1", BonusRate: "0.05", GroupMultiplier: "1", CashMultiplier: "1", PlatformFee: "0", Evidence: "base", ModelMappingKnown: true, CostKnown: true, UsageKnown: true, PlatformFeeKnown: true},
			)
		}
	}
	require.Len(t, expected, 39)

	ctx := context.Background()
	preHash, preKeys, err := ZTAPIReferralCatalogIdentity(ctx, db)
	require.NoError(t, err)
	base39 := ZTAPIReferralCostAttestation{
		Version: 1, CatalogSHA256: preHash, VerifiedAt: now.Unix() - 30, ExpiresAt: now.Unix() + 86400,
		FinanceCapability: "referral-v1", PlatformFeeKnown: true, PlatformFeeEvidence: "feepay_v2",
		PriceGate: ZTAPIReferralPriceGateInput{CatalogComplete: true, CatalogEvidence: "s89-direct-39", RequiredKeys: preKeys, Items: gateItems},
	}
	attestPath := filepath.Join(t.TempDir(), "attestation.json")
	writeProof := func(p ZTAPIReferralCostAttestation) {
		raw, merr := json.Marshal(p)
		require.NoError(t, merr)
		require.NoError(t, os.WriteFile(attestPath, raw, 0600))
	}
	writeProof(base39)
	t.Setenv("ZTAPI_REFERRAL_COST_ATTESTATION_FILE", attestPath)

	// Must fail closed before MigrateZTAPIS89NanoSchema runs!
	_, err = ApplyZTAPIS89Launch(ctx, ZTAPIS89LaunchInput{
		ExpectedIDs: expected, GeminiCredential: "sk-g", NanoCredential: "sk-n",
		EvidenceSHA256: strings.Repeat("a", 64), OperatorID: 1, ApprovedAt: now.Unix(),
	}, true, func(*gorm.DB, ZTAPIS89LaunchResult) error { return nil })
	require.ErrorIs(t, err, ErrZTAPIS89SchemaNotReady)

	created, err := MigrateZTAPIS89NanoSchema(ctx, db)
	require.NoError(t, err)
	require.True(t, created["nano_gates"] && created["nano_receipts"])

	// Preview runs full 45-model profit check inside tx and leaves 0 rows committed.
	_, err = ApplyZTAPIS89Launch(ctx, ZTAPIS89LaunchInput{
		ExpectedIDs: expected, GeminiCredential: "sk-g", NanoCredential: "sk-n",
		EvidenceSHA256: strings.Repeat("a", 64), OperatorID: 1, ApprovedAt: now.Unix(),
	}, true, func(tx *gorm.DB, res ZTAPIS89LaunchResult) error {
		require.Len(t, res.SnapshotIDs, 45)
		_, target45, terr := BuildZTAPIS89ReferralTransition(ctx, tx, base39, preHash, preKeys, now)
		require.NoError(t, terr)
		writeProof(target45)
		defer writeProof(base39)
		cat, cerr := ReadZTAPIProfitCatalog(ctx, tx, now)
		require.NoError(t, cerr)
		require.Len(t, cat.Buckets, 45)
		return nil
	})
	require.NoError(t, err)

	// Apply commits 45 models; RollbackZTAPIS89Launch restores 39 models & pauses NanoGate.Paused = true.
	var committed45 ZTAPIReferralCostAttestation
	_, err = ApplyZTAPIS89Launch(ctx, ZTAPIS89LaunchInput{
		ExpectedIDs: expected, GeminiCredential: "sk-g", NanoCredential: "sk-n",
		EvidenceSHA256: strings.Repeat("a", 64), OperatorID: 1, ApprovedAt: now.Unix(),
	}, false, func(tx *gorm.DB, _ ZTAPIS89LaunchResult) error {
		tr, fin, terr := BuildZTAPIS89ReferralTransition(ctx, tx, base39, preHash, preKeys, now)
		require.NoError(t, terr)
		committed45 = fin
		writeProof(tr)
		return nil
	})
	require.NoError(t, err)
	writeProof(committed45)

	hash45, keys45, err := ZTAPIReferralCatalogIdentity(ctx, db)
	require.NoError(t, err)

	rbRes, err := RollbackZTAPIS89Launch(ctx, ZTAPIS89RollbackInput{
		ExpectedIDs: expected, EvidenceSHA256: strings.Repeat("a", 64), OperatorID: 1, RollbackedAt: now.Unix() + 5,
	}, false, func(tx *gorm.DB, r ZTAPIS89RollbackResult) error {
		require.Len(t, r.PausedNanoGates, 3)
		require.Len(t, r.UnpublishedModels, 6)
		tr, fin39, rerr := BuildZTAPIS89ReferralRollbackTransition(ctx, tx, committed45, hash45, keys45, base39, now)
		require.NoError(t, rerr)
		writeProof(tr)
		cat, cerr := ReadZTAPIProfitCatalog(ctx, tx, now)
		require.NoError(t, cerr)
		require.Len(t, cat.Buckets, 39)
		writeProof(fin39)
		return nil
	})
	require.NoError(t, err)
	require.Len(t, rbRes.BaselineSnapshotIDs, 39)
}
