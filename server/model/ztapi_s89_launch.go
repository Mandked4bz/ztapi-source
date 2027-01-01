package model

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/types"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const (
	ZTAPIS89LaunchAction   = "model.s89_gemini4_and_nano_launch_20270101"
	ZTAPIS89RollbackAction = "model.s89_gemini4_and_nano_rollback_20270101"
)

var (
	ErrZTAPIS89SchemaNotReady   = errors.New("S-89 nano_gates/nano_receipts schema not ready; run migrate-schema first")
	ErrZTAPIS89RollbackInFlight = errors.New("S-89 rollback blocked by in-flight requests or active nano receipt writes")

	s89GeminiLaunchSources = []string{"gemini-4-hydrogen", "gemini-helium", "gemini-4-neon"}
	s89NanoLaunchSources   = []string{"nano-banana-pro", "nano-banana-2", "nano-banana-3"}
)

func s89AllPublicAliases() []string {
	out := make([]string, 0, len(s89GeminiLaunchSources)+len(s89NanoLaunchSources))
	for _, s := range s89GeminiLaunchSources {
		out = append(out, "zt-"+s)
	}
	for _, s := range s89NanoLaunchSources {
		out = append(out, "zt-"+s)
	}
	return out
}

func s89NanoPublicAliases() []string {
	out := make([]string, 0, len(s89NanoLaunchSources))
	for _, s := range s89NanoLaunchSources {
		out = append(out, "zt-"+s)
	}
	return out
}

// VerifyZTAPIS89NanoSchemaReadOnly performs strictly read-only schema checks for
// NanoGate (nano_gates.paused) and NanoReceipt (nano_receipts) without running any DDL.
func VerifyZTAPIS89NanoSchemaReadOnly(ctx context.Context, db *gorm.DB) error {
	if db == nil || ctx == nil {
		return ErrZTAPIS89SchemaNotReady
	}
	db = db.WithContext(ctx)
	m := db.Migrator()
	if !m.HasTable(&NanoGate{}) || !m.HasTable(&NanoReceipt{}) {
		return ErrZTAPIS89SchemaNotReady
	}
	for _, col := range []string{"Public", "Paused", "Samples"} {
		if !m.HasColumn(&NanoGate{}, col) {
			return fmt.Errorf("%w: missing nano_gates column %s", ErrZTAPIS89SchemaNotReady, col)
		}
	}
	for _, col := range []string{"SettlementID", "Digest", "Public", "State", "SupplierQuota", "BillID", "CreatedAt", "BilledAt"} {
		if !m.HasColumn(&NanoReceipt{}, col) {
			return fmt.Errorf("%w: missing nano_receipts column %s", ErrZTAPIS89SchemaNotReady, col)
		}
	}
	for _, idxField := range []string{"Digest", "BillID", "State", "CreatedAt"} {
		if !m.HasIndex(&NanoReceipt{}, idxField) {
			return fmt.Errorf("%w: missing nano_receipts index on %s", ErrZTAPIS89SchemaNotReady, idxField)
		}
	}
	if db.Dialector != nil && db.Dialector.Name() == "mysql" {
		var precisionCols int64
		if err := db.Raw("SELECT COUNT(*) FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='nano_receipts' AND column_name IN ('created_at','billed_at') AND data_type='datetime' AND datetime_precision=3").Scan(&precisionCols).Error; err != nil || precisionCols != 2 {
			return fmt.Errorf("%w: nano_receipts datetime(3) precision check failed", ErrZTAPIS89SchemaNotReady)
		}
		var pkCols int64
		if err := db.Raw("SELECT COUNT(*) FROM information_schema.key_column_usage WHERE table_schema=DATABASE() AND table_name='nano_gates' AND constraint_name='PRIMARY' AND column_name='public'").Scan(&pkCols).Error; err != nil || pkCols != 1 {
			return fmt.Errorf("%w: nano_gates primary key check failed", ErrZTAPIS89SchemaNotReady)
		}
		if m.HasTable(&ZTAPIRequestAttempt{}) {
			var attemptIdx int64
			if err := db.Raw("SELECT COUNT(*) FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name='ztapi_request_attempts' AND column_name='upstream_request_id' AND seq_in_index=1").Scan(&attemptIdx).Error; err != nil || attemptIdx == 0 {
				return fmt.Errorf("%w: ztapi_request_attempts upstream_request_id index missing", ErrZTAPIS89SchemaNotReady)
			}
		}
	}
	return nil
}

// MigrateZTAPIS89NanoSchema is the standalone auditable DDL stage. It creates
// only nano_gates and nano_receipts if absent (never altering existing tables)
// and verifies the resulting schema read-only.
func MigrateZTAPIS89NanoSchema(ctx context.Context, db *gorm.DB) (map[string]bool, error) {
	if db == nil || ctx == nil {
		return nil, ErrZTAPIS89SchemaNotReady
	}
	db = db.WithContext(ctx)
	m := db.Migrator()
	created := map[string]bool{"nano_gates": false, "nano_receipts": false}
	if !m.HasTable(&NanoGate{}) {
		if err := m.CreateTable(&NanoGate{}); err != nil {
			return created, fmt.Errorf("create nano_gates: %w", err)
		}
		created["nano_gates"] = true
	}
	if !m.HasTable(&NanoReceipt{}) {
		if err := m.CreateTable(&NanoReceipt{}); err != nil {
			return created, fmt.Errorf("create nano_receipts: %w", err)
		}
		created["nano_receipts"] = true
	}
	if err := VerifyZTAPIS89NanoSchemaReadOnly(ctx, db); err != nil {
		return created, err
	}
	return created, nil
}

type ZTAPIS89LaunchInput struct {
	ExpectedIDs      map[string]int64
	GeminiCredential string
	NanoCredential   string
	EvidenceSHA256   string
	OperatorID       int
	ApprovedAt       int64
}

type ZTAPIS89LaunchResult struct {
	GeminiChannelID int              `json:"gemini_channel_id"`
	NanoChannelID   int              `json:"nano_channel_id"`
	SnapshotIDs     map[string]int64 `json:"snapshot_ids"`
}

func ApplyZTAPIS89Launch(ctx context.Context, in ZTAPIS89LaunchInput, preview bool, check func(*gorm.DB, ZTAPIS89LaunchResult) error) (*ZTAPIS89LaunchResult, error) {
	if DB == nil || ctx == nil || check == nil || len(in.ExpectedIDs) != 39 || in.OperatorID <= 0 || in.ApprovedAt <= 0 ||
		in.GeminiCredential == "" || in.NanoCredential == "" ||
		subtle.ConstantTimeCompare([]byte(in.GeminiCredential), []byte(in.NanoCredential)) == 1 ||
		!ztapiPriceSourceChecksumPattern.MatchString(in.EvidenceSHA256) {
		return nil, errors.New("invalid S-89 unified release plan")
	}
	if _, err := ztapiProfitPublicationMAC(""); err != nil {
		return nil, err
	}
	if err := VerifyZTAPIS89NanoSchemaReadOnly(ctx, DB); err != nil {
		return nil, err
	}
	res := ZTAPIS89LaunchResult{
		GeminiChannelID: types.QianxingGeminiChannel,
		NanoChannelID:   NanoChannel,
		SnapshotIDs:     make(map[string]int64, 45),
	}
	err := withZTAPICatalogWrite(func(tx *gorm.DB) error {
		tx = tx.WithContext(ctx)
		if err := applyZTAPIS89LaunchTx(tx, in, &res); err != nil {
			return err
		}
		if err := check(tx, res); err != nil {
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
	if !preview {
		InvalidateZTAPIAliasCache()
	}
	return &res, nil
}

func applyZTAPIS89LaunchTx(tx *gorm.DB, in ZTAPIS89LaunchInput, res *ZTAPIS89LaunchResult) error {
	active, err := loadZTAPIQuotedPublications(tx)
	if err != nil {
		return err
	}
	if len(active) != 39 {
		return fmt.Errorf("expected exact 39 baseline publications, got %d", len(active))
	}
	for _, p := range active {
		if p.SnapshotID <= 0 || p.SnapshotID != in.ExpectedIDs[p.PublicName] {
			return fmt.Errorf("baseline publication drift on %s", p.PublicName)
		}
		res.SnapshotIDs[p.PublicName] = p.SnapshotID
	}

	var existingChCount int64
	if err := tx.Model(&Channel{}).
		Where("id IN ? OR name IN ?", []int{types.QianxingGeminiChannel, NanoChannel}, []string{"Qianxing Gemini 4", "Qianxing Nano Image"}).
		Count(&existingChCount).Error; err != nil {
		return err
	}
	if existingChCount != 0 {
		return errors.New("target channels 15/16 or names already exist")
	}

	fxPolicyID := int64(1)
	if fxRow, fxErr := CurrentZTAPIFXPolicy(tx); fxErr == nil && fxRow != nil && fxRow.ID > 0 {
		fxPolicyID = fxRow.ID
	}

	at := in.ApprovedAt
	origin := ztapiQianxingProductionOrigin

	// 1. Create encrypted managed Channel #15 (Qianxing Gemini 4, group gemini-4（更稳定点） 0.80x)
	geminiModelsSorted := append([]string(nil), s89GeminiLaunchSources...)
	sort.Strings(geminiModelsSorted)
	ch15 := Channel{
		Id:           types.QianxingGeminiChannel,
		Name:         "Qianxing Gemini 4",
		Type:         constant.ChannelTypeOpenAI,
		Status:       common.ChannelStatusEnabled,
		BaseURL:      &origin,
		Key:          in.GeminiCredential,
		Models:       strings.Join(geminiModelsSorted, ","),
		Group:        "default",
		CreatedTime:  at,
		ZTAPIManaged: true,
		ZTAPIFamily:  ZTAPIModelFamilyGemini,
	}
	if err := tx.Create(&ch15).Error; err != nil {
		return fmt.Errorf("create channel 15: %w", err)
	}
	if ch15.Id != types.QianxingGeminiChannel || ch15.Key != "" || ch15.ZTAPIKeyCiphertext == "" {
		return errors.New("channel 15 encryption or ID invariant failed")
	}
	if err := ch15.AddAbilities(tx); err != nil {
		return err
	}

	// 2. Create encrypted managed Channel #16 (Qianxing Nano Image, group nano-banana-pro 20x, excluding 2.1)
	nanoModelsSorted := append([]string(nil), s89NanoLaunchSources...)
	sort.Strings(nanoModelsSorted)
	ch16 := Channel{
		Id:           NanoChannel,
		Name:         "Qianxing Nano Image",
		Type:         constant.ChannelTypeOpenAI,
		Status:       common.ChannelStatusEnabled,
		BaseURL:      &origin,
		Key:          in.NanoCredential,
		Models:       strings.Join(nanoModelsSorted, ","),
		Group:        "default",
		CreatedTime:  at,
		ZTAPIManaged: true,
		ZTAPIFamily:  ZTAPIModelFamilyGemini,
	}
	if err := tx.Create(&ch16).Error; err != nil {
		return fmt.Errorf("create channel 16: %w", err)
	}
	if ch16.Id != NanoChannel || ch16.Key != "" || ch16.ZTAPIKeyCiphertext == "" {
		return errors.New("channel 16 encryption or ID invariant failed")
	}
	if err := ch16.AddAbilities(tx); err != nil {
		return err
	}

	// 3. Publish the 3 Gemini 4 models (zt-gemini-4-hydrogen, zt-gemini-helium, zt-gemini-4-neon)
	for _, source := range s89GeminiLaunchSources {
		alias := "zt-" + source
		if err := validateZTAPIPublicNameClaimTx(tx, 0, source, alias); err != nil {
			return err
		}
		cfg := ZTAPIModelConfig{
			SourceModel:          source,
			PublicName:           &alias,
			Family:               ZTAPIModelFamilyGemini,
			Protocol:             ZTAPIProtocolOpenAICompatible,
			ProviderFamily:       ZTAPIProviderGoogle,
			CacheReadRatio:       0.05,
			CacheCreationRatio:   1.25,
			CacheCreation5mRatio: 1.25,
			CacheCreation1hRatio: 1.25,
			ImageRatio:           1,
			AudioRatio:           1,
			AudioCompletionRatio: 1,
			EnabledGroups:        `["default"]`,
			Version:              1,
			CreatedAt:            at,
			UpdatedAt:            at,
		}
		if err := tx.Create(&cfg).Error; err != nil {
			return err
		}
		cost, err := BuildZTAPIQianxingProcurementSource(source, cfg.ID, in.OperatorID, at, geminiReceiptDigest)
		if err != nil {
			return err
		}
		retail := geminiRetail(cost)
		retail.CreatedAt, cost.CreatedAt = at, at
		if err := tx.Create(&retail).Error; err != nil {
			return err
		}
		if err := tx.Create(&cost).Error; err != nil {
			return err
		}
		preview, err := BuildZTAPIModelPricePreview(&retail)
		if err != nil {
			return err
		}
		inPrice, _ := decimal.RequireFromString(preview.InputSaleUSDPerMillion).Float64()
		outPrice, _ := decimal.RequireFromString(preview.OutputSaleUSDPerMillion).Float64()
		base := ZTAPIModelPublicationSnapshot{
			ModelConfigID:        cfg.ID,
			ModelVersion:         1,
			SourceModel:          source,
			PublicName:           alias,
			Protocol:             cfg.Protocol,
			ProviderFamily:       cfg.ProviderFamily,
			EnabledGroups:        cfg.EnabledGroups,
			AllowedChannelIDs:    "[15]",
			PriceSourceID:        retail.ID,
			QianxingCostSourceID: cost.ID,
			PricePolicy:          geminiCandidatePolicy,
			SaleMultiplier:       "1",
			TokenPriceRulesJSON:  retail.TokenPriceRulesJSON,
			InputPricePerMillion: inPrice,
			OutputPricePerMillion: outPrice,
			CacheReadRatio:       0.05,
			CacheCreationRatio:   1.25,
			CacheCreation5mRatio: 1.25,
			CacheCreation1hRatio: 1.25,
			ImageRatio:           1,
			AudioRatio:           1,
			AudioCompletionRatio: 1,
			VerificationIDs:      "[]",
			IdentityUpdatedAt:    at,
			CreatedAt:            at,
		}
		if err := tx.Create(&base).Error; err != nil {
			return err
		}
		if err := tx.First(&base, base.ID).Error; err != nil {
			return err
		}
		proof := ztapiProfitPublicationEvidence{
			BaseID:        base.ID,
			BaseUpdatedAt: at,
			PreviousID:    base.ID,
			Version:       2,
			IssuedAt:      at,
			OperatorID:    in.OperatorID,
			FXPolicyID:    fxPolicyID,
			FX:            "7",
			BaseSHA256:    ztapiProfitBaseSHA(base),
		}
		for _, dim := range preview.BillingDimensions {
			cU := decimal.RequireFromString(ztapiPriceSourceValues(&cost)[dim]).DivRound(decimal.RequireFromString("6.63"), 16)
			sU := decimal.RequireFromString(preview.SaleUSD[dim])
			pct, pass := ZTAPIProfitPercent(cU, sU, decimal.NewFromInt(7))
			if !pass {
				return ErrZTAPIProfitPricing
			}
			proof.Buckets = append(proof.Buckets, ZTAPIProfitBucket{
				Key:        source + "/" + cfg.Protocol + "/channel:15/tier:1/" + dim,
				CostU:      cU.String(),
				SaleU:      sU.String(),
				ProfitPct:  pct.String(),
				MeetsFloor: pass,
			})
		}
		next, err := buildZTAPIProfitSnapshot(base, proof)
		if err != nil {
			return err
		}
		rawProof, err := json.Marshal(proof)
		if err != nil {
			return err
		}
		next.ProfitEvidenceJSON = string(rawProof)
		next.ProfitEvidenceMAC, err = ztapiProfitPublicationMAC(next.ProfitEvidenceJSON)
		if err != nil {
			return err
		}
		if err := tx.Create(&next).Error; err != nil {
			return err
		}
		if err := tx.First(&next, next.ID).Error; err != nil {
			return err
		}
		if !signedGeminiTariff(base, &next) {
			return ErrZTAPIProfitPricing
		}
		changed := tx.Model(&ZTAPIModelConfig{}).
			Where("id = ? AND version = 1 AND published = ? AND publication_snapshot_id = 0", cfg.ID, false).
			Updates(map[string]any{"published": true, "version": 2, "publication_snapshot_id": next.ID, "updated_at": at})
		if changed.Error != nil || changed.RowsAffected != 1 {
			return ErrZTAPIModelVersionConflict
		}
		if tx.Migrator().HasTable(&ZTAPIHealthState{}) {
			if err := tx.Create(&ZTAPIHealthState{ModelID: cfg.ID, Generation: 1, Open: false, UpdatedAt: at}).Error; err != nil {
				return err
			}
		}
		if err := tx.Create(&ZTAPIAuditEvent{
			ModelConfigID: cfg.ID,
			PublicName:    alias,
			Version:       2,
			Action:        ZTAPIS89LaunchAction,
			OperatorID:    in.OperatorID,
			CreatedAt:     at,
			Payload: common.MapToJsonStr(map[string]any{
				"snapshot_id":     next.ID,
				"base_id":         base.ID,
				"cost_source_id":  cost.ID,
				"price_source_id": retail.ID,
				"channel_id":      types.QianxingGeminiChannel,
				"evidence_sha256": in.EvidenceSHA256,
			}),
		}).Error; err != nil {
			return err
		}
		res.SnapshotIDs[alias] = next.ID
	}

	// 4. Publish the 3 Nano models (7 verified 1K ratios x generations+edits = 14 verified ops each)
	for _, source := range s89NanoLaunchSources {
		alias := "zt-" + source
		if err := validateZTAPIPublicNameClaimTx(tx, 0, source, alias); err != nil {
			return err
		}
		specs, specsOK := VerifiedS89Nano1KSpecs(source)
		if !specsOK || len(specs) != 7 {
			return ErrZTAPIProfitPricing
		}
		cfg := ZTAPIModelConfig{
			SourceModel:    source,
			PublicName:     &alias,
			Family:         ZTAPIModelFamilyGemini,
			Protocol:       ZTAPIProtocolOpenAICompatible,
			ProviderFamily: ZTAPIProviderGoogle,
			EnabledGroups:  `["default"]`,
			Version:        1,
			CreatedAt:      at,
			UpdatedAt:      at,
		}
		if err := tx.Create(&cfg).Error; err != nil {
			return err
		}
		priceSrc := ZTAPIModelPriceSource{
			ModelConfigID:          cfg.ID,
			SourceModel:            source,
			PricePolicy:            NanoPolicy,
			ResourceType:           "pool",
			Currency:               "CNY",
			SpendTier:              "nano-banana-pro",
			ImageUnitCost:          "0.2",
			BillingDimensions:      `["image_count"]`,
			PlatformCNYPerUnit:     "6.63",
			CNYPerUSD:              "6.63",
			SaleMultiplier:         "1",
			SourceDocumentChecksum: nanoProof,
			Version:                1,
			OperatorID:             in.OperatorID,
			QuotationEffectiveAt:   at,
			CreatedAt:              at,
		}
		if err := tx.Create(&priceSrc).Error; err != nil {
			return err
		}
		snap := ZTAPIModelPublicationSnapshot{
			ModelConfigID:     cfg.ID,
			ModelVersion:      1,
			SourceModel:       source,
			PublicName:        alias,
			Protocol:          cfg.Protocol,
			ProviderFamily:    cfg.ProviderFamily,
			EnabledGroups:     cfg.EnabledGroups,
			AllowedChannelIDs: "[16]",
			PriceSourceID:     priceSrc.ID,
			PricePolicy:       NanoPolicy,
			SaleMultiplier:    "1",
			VerificationIDs:   "[]",
			IdentityUpdatedAt: at,
			CreatedAt:         at,
		}
		evidenceStr, evOK := nanoEvidenceForSpecs(&snap, specs)
		if !evOK {
			return ErrZTAPIProfitPricing
		}
		snap.ProfitEvidenceJSON = evidenceStr
		mac, err := ztapiProfitPublicationMAC(snap.ProfitEvidenceJSON)
		if err != nil {
			return err
		}
		snap.ProfitEvidenceMAC = mac
		if err := tx.Create(&snap).Error; err != nil {
			return err
		}
		if err := tx.Create(&NanoGate{Public: alias, Paused: false, Samples: ""}).Error; err != nil {
			return err
		}
		changed := tx.Model(&ZTAPIModelConfig{}).
			Where("id = ? AND version = 1 AND published = ? AND publication_snapshot_id = 0", cfg.ID, false).
			Updates(map[string]any{"published": true, "publication_snapshot_id": snap.ID, "updated_at": at})
		if changed.Error != nil || changed.RowsAffected != 1 {
			return ErrZTAPIModelVersionConflict
		}
		if tx.Migrator().HasTable(&ZTAPIHealthState{}) {
			if err := tx.Create(&ZTAPIHealthState{ModelID: cfg.ID, Generation: 1, Open: false, UpdatedAt: at}).Error; err != nil {
				return err
			}
		}
		if err := tx.Create(&ZTAPIAuditEvent{
			ModelConfigID: cfg.ID,
			PublicName:    alias,
			Version:       1,
			Action:        ZTAPIS89LaunchAction,
			OperatorID:    in.OperatorID,
			CreatedAt:     at,
			Payload: common.MapToJsonStr(map[string]any{
				"snapshot_id":     snap.ID,
				"price_source_id": priceSrc.ID,
				"channel_id":      NanoChannel,
				"sale_usd":        specs[0].SaleUSD,
				"sale_quota":      specs[0].SaleQuota,
				"ratios":          VerifiedS89Nano1KRatios,
				"resolution":      "1K",
				"evidence_sha256": in.EvidenceSHA256,
			}),
		}).Error; err != nil {
			return err
		}
		res.SnapshotIDs[alias] = snap.ID
	}

	afterPubs, err := loadZTAPIQuotedPublications(tx)
	if err != nil {
		return err
	}
	if len(afterPubs) != 45 || len(res.SnapshotIDs) != 45 {
		return fmt.Errorf("expected 45 quoted publications after S-89 launch, got %d", len(afterPubs))
	}
	for _, p := range afterPubs {
		if res.SnapshotIDs[p.PublicName] != p.SnapshotID {
			return fmt.Errorf("post-launch snapshot drift on %s", p.PublicName)
		}
	}
	return nil
}

func ztapiS89NanoReferralItem(snap ZTAPIModelPublicationSnapshot) (ZTAPIReferralPriceGateItem, error) {
	specs, _, ok := parseNanoEvidenceSpecs(&snap)
	if !ok || len(specs) == 0 {
		return ZTAPIReferralPriceGateItem{}, ErrZTAPIProfitPricing
	}
	minSale := decimal.RequireFromString(specs[0].SaleUSD)
	maxSuppQuota := specs[0].SupplierQuota
	for _, s := range specs[1:] {
		d := decimal.RequireFromString(s.SaleUSD)
		if d.LessThan(minSale) {
			minSale = d
		}
		if s.SupplierQuota > maxSuppQuota {
			maxSuppQuota = s.SupplierQuota
		}
	}
	costU := decimal.NewFromInt(maxSuppQuota * 100).DivRound(decimal.NewFromInt(500000*663), 16).RoundCeil(10)
	return ZTAPIReferralPriceGateItem{
		Key:                    fmt.Sprintf("%s/%s/channel:%d/tier:1/image_count", snap.SourceModel, snap.Protocol, NanoChannel),
		CustomerRevenue:        minSale.String(),
		SupplierCostUpperBound: costU.String(),
		UsageUpperBound:        "1",
		BonusRate:              "0.05",
		GroupMultiplier:        "1",
		CashMultiplier:         "1",
		PlatformFee:            "0",
		Evidence:               fmt.Sprintf("Qianxing S-89 42/42 live verified per-image proof SHA-256 %s; snapshot %d", nanoProof, snap.ID),
		ModelMappingKnown:      true,
		CostKnown:              true,
		UsageKnown:             true,
		PlatformFeeKnown:       true,
	}, nil
}

func BuildZTAPIS89ReferralTransition(ctx context.Context, tx *gorm.DB, old ZTAPIReferralCostAttestation, preHash string, preKeys []string, now time.Time) (transition, final ZTAPIReferralCostAttestation, err error) {
	if old.Version != 1 || old.CatalogSHA256 != preHash || !slices.Equal(old.PriceGate.RequiredKeys, preKeys) ||
		old.VerifiedAt <= 0 || old.VerifiedAt > now.Unix() || old.ExpiresAt <= now.Unix() || old.TransitionCatalogSHA256 != "" ||
		!old.PlatformFeeKnown || old.FinanceCapability != "referral-v1" {
		return transition, final, errors.New("S-89 transition requires an exact and current 39-model baseline attestation")
	}
	hash, keys, err := ZTAPIReferralCatalogIdentity(ctx, tx)
	if err != nil {
		return transition, final, err
	}
	if len(keys) != len(preKeys)+15 || hash == preHash {
		return transition, final, fmt.Errorf("unexpected S-89 target key delta: got %d want %d", len(keys), len(preKeys)+15)
	}
	items := make(map[string]ZTAPIReferralPriceGateItem, len(keys))
	for _, it := range old.PriceGate.Items {
		items[it.Key] = it
	}

	// Add 3 Gemini 4 models x 4 buckets = 12 items
	for _, source := range s89GeminiLaunchSources {
		var cfg ZTAPIModelConfig
		if err = tx.Where("source_model = ? AND published = ?", source, true).Take(&cfg).Error; err != nil {
			return transition, final, err
		}
		var activeSnap ZTAPIModelPublicationSnapshot
		if err = tx.First(&activeSnap, cfg.PublicationSnapshotID).Error; err != nil {
			return transition, final, err
		}
		baseSnap, _, err := verifiedZTAPIProfitSnapshot(tx, &activeSnap)
		if err != nil {
			return transition, final, err
		}
		var costSource ZTAPIModelPriceSource
		if err = tx.First(&costSource, baseSnap.QianxingCostSourceID).Error; err != nil {
			return transition, final, err
		}
		fresh, err := ztapiQianxingReferralItems(*baseSnap, costSource)
		if err != nil {
			return transition, final, err
		}
		for _, it := range fresh {
			items[it.Key] = it
		}
	}

	// Add 3 Nano models x 1 image_count bucket = 3 items
	for _, source := range s89NanoLaunchSources {
		var cfg ZTAPIModelConfig
		if err = tx.Where("source_model = ? AND published = ?", source, true).Take(&cfg).Error; err != nil {
			return transition, final, err
		}
		var snap ZTAPIModelPublicationSnapshot
		if err = tx.First(&snap, cfg.PublicationSnapshotID).Error; err != nil {
			return transition, final, err
		}
		nanoItem, err := ztapiS89NanoReferralItem(snap)
		if err != nil {
			return transition, final, err
		}
		items[nanoItem.Key] = nanoItem
	}

	gate := old.PriceGate
	gate.RequiredKeys = keys
	gate.Items = make([]ZTAPIReferralPriceGateItem, 0, len(keys))
	for _, k := range keys {
		it, ok := items[k]
		if !ok {
			return transition, final, fmt.Errorf("missing validated supplier cost for %s", k)
		}
		gate.Items = append(gate.Items, it)
	}
	evalTarget := gate
	if err := attachZTAPIProfitGate(ctx, tx, &evalTarget); err != nil {
		return transition, final, err
	}
	if verdict, err := EvaluateZTAPIReferralPriceGate(evalTarget); err != nil || !verdict.Allowed {
		return transition, final, fmt.Errorf("S-89 target attestation fails referral margin: %v", verdict.BlockedReasons)
	}
	transition = old
	transition.TransitionCatalogSHA256 = hash
	transition.TransitionPriceGate = &gate
	transition.TransitionExpiresAt = min(old.ExpiresAt, now.Add(30*time.Minute).Unix())
	final = old
	final.CatalogSHA256 = hash
	final.PriceGate = gate
	return transition, final, nil
}

type ZTAPIS89RollbackInput struct {
	ExpectedIDs    map[string]int64
	EvidenceSHA256 string
	OperatorID     int
	RollbackedAt   int64
}

type ZTAPIS89RollbackResult struct {
	UnpublishedModels           []string         `json:"unpublished_models"`
	PausedNanoGates             []string         `json:"paused_nano_gates"`
	PreservedPendingSettlements int64            `json:"preserved_pending_settlements"`
	PreservedNanoReceipts       int64            `json:"preserved_nano_receipts"`
	BaselineSnapshotIDs         map[string]int64 `json:"baseline_snapshot_ids"`
}

// RollbackZTAPIS89Launch atomically pauses the 3 NanoGate rows (Paused = true)
// and unpublishes the 6 S-89 ZTAPIModelConfig rows back to the exact 39-model
// baseline without manual SQL, refusing if any in-flight reserved settlements
// or active nano_receipts writes exist, and preserving all historical/pending
// settlements, nano_receipts, snapshots, price sources, and managed channels.
func RollbackZTAPIS89Launch(ctx context.Context, in ZTAPIS89RollbackInput, preview bool, check func(*gorm.DB, ZTAPIS89RollbackResult) error) (*ZTAPIS89RollbackResult, error) {
	if DB == nil || ctx == nil || check == nil || len(in.ExpectedIDs) != 39 || in.OperatorID <= 0 || in.RollbackedAt <= 0 ||
		!ztapiPriceSourceChecksumPattern.MatchString(in.EvidenceSHA256) {
		return nil, errors.New("invalid S-89 rollback plan")
	}
	if _, err := ztapiProfitPublicationMAC(""); err != nil {
		return nil, err
	}
	if err := VerifyZTAPIS89NanoSchemaReadOnly(ctx, DB); err != nil {
		return nil, err
	}
	res := ZTAPIS89RollbackResult{
		BaselineSnapshotIDs: make(map[string]int64, 39),
	}
	err := withZTAPICatalogWrite(func(tx *gorm.DB) error {
		tx = tx.WithContext(ctx)
		if err := rollbackZTAPIS89LaunchTx(tx, in, &res); err != nil {
			return err
		}
		if err := check(tx, res); err != nil {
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
	if !preview {
		InvalidateZTAPIAliasCache()
	}
	return &res, nil
}

func rollbackZTAPIS89LaunchTx(tx *gorm.DB, in ZTAPIS89RollbackInput, res *ZTAPIS89RollbackResult) error {
	s89Set := make(map[string]bool, 6)
	for _, a := range s89AllPublicAliases() {
		s89Set[a] = true
	}
	active, err := loadZTAPIQuotedPublications(tx)
	if err != nil {
		return err
	}
	if len(active) != 45 {
		return fmt.Errorf("expected 45 active publications before S-89 rollback, got %d", len(active))
	}
	foundS89 := 0
	for _, p := range active {
		if s89Set[p.PublicName] {
			foundS89++
			continue
		}
		if p.SnapshotID <= 0 || p.SnapshotID != in.ExpectedIDs[p.PublicName] {
			return fmt.Errorf("baseline publication drift on %s", p.PublicName)
		}
		res.BaselineSnapshotIDs[p.PublicName] = p.SnapshotID
	}
	if foundS89 != 6 || len(res.BaselineSnapshotIDs) != 39 {
		return fmt.Errorf("active 45-model catalog does not match 39 baseline + 6 S-89 models (foundS89=%d)", foundS89)
	}

	// Protect in-flight customer reservations and active Nano stream writes;
	// preserve historical/pending settlements & nano_receipts untouched.
	var reservedInFlight int64
	if tx.Migrator().HasTable(&ZTAPIRequestSettlement{}) {
		if err := tx.Model(&ZTAPIRequestSettlement{}).
			Where("public_model IN ? AND status = ?", s89AllPublicAliases(), ZTAPISettlementReserved).
			Count(&reservedInFlight).Error; err != nil {
			return err
		}
		if err := tx.Model(&ZTAPIRequestSettlement{}).
			Where("public_model IN ? AND status = ?", s89AllPublicAliases(), ZTAPISettlementPending).
			Count(&res.PreservedPendingSettlements).Error; err != nil {
			return err
		}
	}
	var writingReceipts int64
	if err := tx.Model(&NanoReceipt{}).
		Where("public IN ? AND state = ?", s89NanoPublicAliases(), "writing").
		Count(&writingReceipts).Error; err != nil {
		return err
	}
	if err := tx.Model(&NanoReceipt{}).
		Where("public IN ?", s89NanoPublicAliases()).
		Count(&res.PreservedNanoReceipts).Error; err != nil {
		return err
	}
	if reservedInFlight > 0 || writingReceipts > 0 {
		return fmt.Errorf("%w: reserved_settlements=%d nano_writing_receipts=%d", ErrZTAPIS89RollbackInFlight, reservedInFlight, writingReceipts)
	}

	// Ensure managed channels #15 & #16 remain encrypted and intact for T-01G / reconcileNanoLosses late bills.
	var managedChCount int64
	if err := tx.Model(&Channel{}).
		Where("id IN ? AND ztapi_managed = ? AND ztapi_key_ciphertext <> ''", []int{types.QianxingGeminiChannel, NanoChannel}, true).
		Count(&managedChCount).Error; err != nil {
		return err
	}
	if managedChCount != 2 {
		return errors.New("managed channels 15/16 missing encrypted credentials required for reconciliation lineage")
	}

	// 1. Pause all 3 NanoGate rows (NanoGate.Paused = true), preserving Samples history.
	for _, nanoAlias := range s89NanoPublicAliases() {
		var gate NanoGate
		if err := tx.Where("public = ?", nanoAlias).Take(&gate).Error; err != nil {
			return fmt.Errorf("load nano_gates %s: %w", nanoAlias, err)
		}
		if err := tx.Model(&NanoGate{}).Where("public = ?", nanoAlias).Update("paused", true).Error; err != nil {
			return fmt.Errorf("pause nano_gates %s: %w", nanoAlias, err)
		}
		if NanoAvailable(tx, nanoAlias) {
			return fmt.Errorf("nano_gates %s still available after pause", nanoAlias)
		}
		res.PausedNanoGates = append(res.PausedNanoGates, nanoAlias)
	}

	// 2. Unpublish all 6 S-89 ZTAPIModelConfig rows (published = false, version + 1), keeping snapshot lineage intact.
	allSources := append(append([]string(nil), s89GeminiLaunchSources...), s89NanoLaunchSources...)
	for _, source := range allSources {
		alias := "zt-" + source
		var cfg ZTAPIModelConfig
		if err := tx.Where("source_model = ? AND published = ?", source, true).Take(&cfg).Error; err != nil {
			return fmt.Errorf("load S-89 config %s: %w", alias, err)
		}
		prevSnapID := cfg.PublicationSnapshotID
		nextVer := cfg.Version + 1
		upd := tx.Model(&ZTAPIModelConfig{}).
			Where("id = ? AND version = ? AND published = ?", cfg.ID, cfg.Version, true).
			Updates(map[string]any{
				"published":  false,
				"version":    nextVer,
				"updated_at": in.RollbackedAt,
			})
		if upd.Error != nil || upd.RowsAffected != 1 {
			return ErrZTAPIModelVersionConflict
		}
		if err := tx.Create(&ZTAPIAuditEvent{
			ModelConfigID: cfg.ID,
			PublicName:    alias,
			Version:       nextVer,
			Action:        ZTAPIS89RollbackAction,
			OperatorID:    in.OperatorID,
			CreatedAt:     in.RollbackedAt,
			Payload: common.MapToJsonStr(map[string]any{
				"previous_snapshot_id":          prevSnapID,
				"nano_gate_paused":              NanoSKU(alias),
				"preserved_pending_settlements": res.PreservedPendingSettlements,
				"preserved_nano_receipts":       res.PreservedNanoReceipts,
				"evidence_sha256":               in.EvidenceSHA256,
			}),
		}).Error; err != nil {
			return err
		}
		res.UnpublishedModels = append(res.UnpublishedModels, alias)
	}

	afterPubs, err := loadZTAPIQuotedPublications(tx)
	if err != nil {
		return err
	}
	if len(afterPubs) != 39 {
		return fmt.Errorf("expected 39 quoted publications after S-89 rollback, got %d", len(afterPubs))
	}
	for _, p := range afterPubs {
		if res.BaselineSnapshotIDs[p.PublicName] != p.SnapshotID {
			return fmt.Errorf("post-rollback baseline drift on %s", p.PublicName)
		}
	}
	return nil
}

// BuildZTAPIS89ReferralRollbackTransition constructs the two-phase 45 -> 39
// referral cost attestation transition using the immutable 39-model baseline proof.
func BuildZTAPIS89ReferralRollbackTransition(ctx context.Context, tx *gorm.DB, current45 ZTAPIReferralCostAttestation, pre45Hash string, pre45Keys []string, baseline39 ZTAPIReferralCostAttestation, now time.Time) (transition, final ZTAPIReferralCostAttestation, err error) {
	if current45.Version != 1 || current45.CatalogSHA256 != pre45Hash || !slices.Equal(current45.PriceGate.RequiredKeys, pre45Keys) ||
		current45.VerifiedAt <= 0 || current45.VerifiedAt > now.Unix() || current45.ExpiresAt <= now.Unix() || current45.TransitionCatalogSHA256 != "" ||
		!current45.PlatformFeeKnown || current45.FinanceCapability != "referral-v1" {
		return transition, final, errors.New("S-89 rollback requires an exact and current 45-model attestation")
	}
	if baseline39.Version != 1 || baseline39.TransitionCatalogSHA256 != "" || !baseline39.PlatformFeeKnown || baseline39.FinanceCapability != "referral-v1" {
		return transition, final, errors.New("S-89 rollback requires a valid sealed 39-model baseline proof")
	}
	postHash, postKeys, err := ZTAPIReferralCatalogIdentity(ctx, tx)
	if err != nil {
		return transition, final, err
	}
	if len(pre45Keys) != len(postKeys)+15 || postHash == pre45Hash || !slices.Equal(postKeys, baseline39.PriceGate.RequiredKeys) {
		return transition, final, fmt.Errorf("post-rollback catalog keys do not match 39-model baseline proof (got %d want %d)", len(postKeys), len(baseline39.PriceGate.RequiredKeys))
	}
	gate39 := baseline39.PriceGate
	evalGate39 := gate39
	if err := attachZTAPIProfitGate(ctx, tx, &evalGate39); err != nil {
		return transition, final, err
	}
	if verdict, checkErr := EvaluateZTAPIReferralPriceGate(evalGate39); checkErr != nil || !verdict.Allowed {
		return transition, final, fmt.Errorf("39-model baseline proof does not pass referral policy: %v", verdict.BlockedReasons)
	}
	transition = current45
	transition.TransitionCatalogSHA256 = postHash
	transition.TransitionPriceGate = &gate39
	transition.TransitionExpiresAt = min(current45.ExpiresAt, now.Add(30*time.Minute).Unix())

	final = current45
	final.CatalogSHA256 = postHash
	final.PriceGate = gate39
	final.TransitionCatalogSHA256 = ""
	final.TransitionPriceGate = nil
	final.TransitionExpiresAt = 0
	return transition, final, nil
}
