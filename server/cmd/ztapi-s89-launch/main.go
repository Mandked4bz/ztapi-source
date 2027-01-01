// This operator command runs in the origin network. It never calls an upstream model.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	driver "github.com/go-sql-driver/mysql"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type s89Plan struct {
	OldSource  string           `json:"old_source"`
	Source     string           `json:"source"`
	Evidence   string           `json:"evidence_sha256"`
	Operator   int              `json:"operator_id"`
	ApprovedAt int64            `json:"approved_at"`
	Baseline   map[string]int64 `json:"baseline_snapshot_ids"`
	GeminiSHA  string           `json:"gemini_credential_sha256,omitempty"`
	NanoSHA    string           `json:"nano_credential_sha256,omitempty"`
}

type s89Credentials struct {
	Gemini string `json:"gemini_key"`
	Nano   string `json:"nano_key"`
}

const s89LockedEvidenceSHA256 = "4aa0b0b9d08b5281098063ba462510e29871340637eeb6e07584dea4ed08fe42"

var (
	sha40 = regexp.MustCompile(`^[0-9a-f]{40}$`)
	sha64 = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func read0600(path string, out any) error {
	if !filepath.IsAbs(path) {
		return errors.New("protected file path must be absolute")
	}
	info, err := os.Lstat(path)
	if err != nil || !checkProtectedFilePerm(info) {
		return errors.New("expected a protected 0600 file")
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return errors.New("protected file changed")
	}
	raw, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 || common.RejectDuplicateJsonObjectMembers(strings.NewReader(string(raw))) != nil ||
		common.DecodeJsonStrict(strings.NewReader(string(raw)), out) != nil {
		return errors.New("invalid protected JSON")
	}
	return nil
}

func writeAttestation(path string, proof model.ZTAPIReferralCostAttestation) error {
	info, err := os.Lstat(path)
	if err == nil {
		if !checkProtectedFilePerm(info) {
			return errors.New("unsafe attestation target")
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".s89-attestation-")
	if err != nil {
		return err
	}
	tmpName := f.Name()
	defer func() {
		_ = f.Close()
		_ = os.Remove(tmpName)
	}()
	if err := applyProtectedFileOwnerAndPerm(f, info); err != nil {
		return err
	}
	if err := json.NewEncoder(f).Encode(proof); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	return syncAttestationDir(dir)
}

func verifyBaseline39(ctx context.Context, db *gorm.DB, p s89Plan) error {
	var configs []model.ZTAPIModelConfig
	if err := db.WithContext(ctx).Where("published = ?", true).Find(&configs).Error; err != nil {
		return err
	}
	if len(configs) != 39 || len(p.Baseline) != 39 || p.Baseline["zt-claude-sonnet-5"] != 1705 {
		return errors.New("39-model baseline not proven")
	}
	for _, cfg := range configs {
		if cfg.PublicationSnapshotID <= 0 || p.Baseline[cfg.PublicNameValue()] != cfg.PublicationSnapshotID {
			return errors.New("baseline snapshot mismatch")
		}
	}
	return nil
}

func requireReady(ctx context.Context, db *gorm.DB, now time.Time) error {
	input, blockers, err := model.ProductionZTAPIReferralReadiness(ctx, db, now)
	if err != nil || len(blockers) != 0 || !input.FinanceReady || !input.WorkerReady || !input.PlatformFeeKnown {
		return fmt.Errorf("live referral readiness blocked: %v %w", blockers, err)
	}
	verdict, err := model.EvaluateZTAPIReferralPriceGate(input.PriceGate)
	if err != nil || !verdict.Allowed {
		return errors.New("referral margin blocked")
	}
	return nil
}

// verifyReadyAndProfitWithTempProof validates ProductionZTAPIReferralReadiness,
// EvaluateZTAPIReferralPriceGate, and full-bucket ReadZTAPIProfitCatalog against
// an uncommitted transaction tx using an ephemeral 0600 proof file in a private
// temp directory, leaving targetPath on disk 100% untouched during preview / rollback-preview.
func verifyReadyAndProfitWithTempProof(ctx context.Context, tx *gorm.DB, proof model.ZTAPIReferralCostAttestation, now time.Time, expectedModels int) (map[string]any, error) {
	tmpDir, err := os.MkdirTemp("", "s89-preview-proof-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)
	tmpProofPath := filepath.Join(tmpDir, "attestation.json")
	if err := writeAttestation(tmpProofPath, proof); err != nil {
		return nil, err
	}
	prevEnv := os.Getenv("ZTAPI_REFERRAL_COST_ATTESTATION_FILE")
	_ = os.Setenv("ZTAPI_REFERRAL_COST_ATTESTATION_FILE", tmpProofPath)
	defer func() { _ = os.Setenv("ZTAPI_REFERRAL_COST_ATTESTATION_FILE", prevEnv) }()
	if err := requireReady(ctx, tx, now); err != nil {
		return nil, err
	}
	return verifyProfitCatalog(ctx, tx, now, expectedModels)
}

func verifyProfitCatalog(ctx context.Context, db *gorm.DB, at time.Time, expectedModels int) (map[string]any, error) {
	if expectedModels != 39 && expectedModels != 45 {
		return nil, fmt.Errorf("unsupported expected model count: %d", expectedModels)
	}
	catalog, err := model.ReadZTAPIProfitCatalog(ctx, db, at)
	if err != nil || len(catalog.Buckets) != expectedModels {
		return nil, fmt.Errorf("profit catalog not ready: len=%d want=%d err=%v", len(catalog.Buckets), expectedModels, err)
	}
	buckets := 0
	seenGemini := 0
	seenNano := 0
	for source, items := range catalog.Buckets {
		if len(items) == 0 {
			return nil, fmt.Errorf("empty bucket coverage for %s", source)
		}
		switch source {
		case "gemini-4-hydrogen", "gemini-helium", "gemini-4-neon":
			if expectedModels == 39 {
				return nil, fmt.Errorf("unexpected S-89 Gemini model %s still active in 39-model catalog", source)
			}
			if len(items) != 4 {
				return nil, fmt.Errorf("incomplete Gemini bucket coverage on %s: got %d", source, len(items))
			}
			seenGemini++
		case "nano-banana-pro", "nano-banana-2", "nano-banana-3":
			if expectedModels == 39 {
				return nil, fmt.Errorf("unexpected S-89 Nano model %s still active in 39-model catalog", source)
			}
			if len(items) != 1 {
				return nil, fmt.Errorf("incomplete Nano bucket coverage on %s: got %d", source, len(items))
			}
			if !model.NanoAvailable(db, "zt-"+source) {
				return nil, fmt.Errorf("nano gate closed for active model zt-%s", source)
			}
			seenNano++
		}
		for _, item := range items {
			if !item.MeetsFloor {
				return nil, fmt.Errorf("net margin below floor on %s (pct=%s)", item.Key, item.ProfitPct)
			}
			buckets++
		}
	}
	if expectedModels == 45 && (seenGemini != 3 || seenNano != 3) {
		return nil, fmt.Errorf("incomplete S-89 model coverage: gemini=%d nano=%d", seenGemini, seenNano)
	}
	if expectedModels == 39 && db.Migrator().HasTable(&model.NanoGate{}) {
		for _, alias := range []string{"zt-nano-banana-pro", "zt-nano-banana-2", "zt-nano-banana-3"} {
			if model.NanoAvailable(db, alias) {
				return nil, fmt.Errorf("nano gate %s must not remain open in 39-model state", alias)
			}
		}
	}
	return map[string]any{"models": len(catalog.Buckets), "buckets": buckets, "fx": catalog.Basis.FX, "all_meet_floor": true}, nil
}

func validatePlanForAction(action string, p s89Plan, now time.Time) error {
	if !sha40.MatchString(p.Source) || !sha40.MatchString(p.OldSource) || p.Source == p.OldSource ||
		p.Evidence != s89LockedEvidenceSHA256 || len(p.Baseline) != 39 || p.Baseline["zt-claude-sonnet-5"] != 1705 ||
		p.Operator <= 0 || p.ApprovedAt <= 0 || p.ApprovedAt > now.Unix() {
		return errors.New("plan gate")
	}
	// If credential digests are present in plan.json for any action, reject malformed or duplicate digests immediately.
	if p.GeminiSHA != "" || p.NanoSHA != "" {
		if !sha64.MatchString(p.GeminiSHA) || !sha64.MatchString(p.NanoSHA) || p.GeminiSHA == p.NanoSHA {
			return errors.New("plan credential digest gate")
		}
	}
	// Only preview and apply require the 2 real production credential SHA-256 bindings;
	// seed, migrate-schema, verify, rollback-preview, and rollback do not force premature credential creation.
	if (action == "preview" || action == "apply") && (p.GeminiSHA == "" || p.NanoSHA == "") {
		return errors.New("preview/apply require distinct gemini_credential_sha256 and nano_credential_sha256 in plan")
	}
	return nil
}

func openMySQLFromEnv() (*gorm.DB, func(), error) {
	config, err := driver.ParseDSN(os.Getenv("SQL_DSN"))
	if err != nil || config.Net != "tcp" || config.DBName == "" {
		return nil, nil, errors.New("MySQL connection configuration unavailable")
	}
	config.Timeout, config.ReadTimeout, config.WriteTimeout = 5*time.Second, 25*time.Second, 25*time.Second
	common.UsingMySQL = true
	db, err := gorm.Open(mysql.Open(config.FormatDSN()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return nil, nil, errors.New("MySQL connection failed")
	}
	conn, err := db.DB()
	if err != nil {
		return nil, nil, errors.New("MySQL connection pool unavailable")
	}
	return db, func() { _ = conn.Close() }, nil
}

func run(ctx context.Context, action, planPath, credPath, oldPath, targetPath string, expectedModels int) (any, error) {
	return runWithOpener(ctx, action, planPath, credPath, oldPath, targetPath, expectedModels, openMySQLFromEnv,
		service.ZTAPIReferralWorkerReady, service.ZTAPIReferralFinanceCapabilityReady)
}

func runWithOpener(
	ctx context.Context,
	action, planPath, credPath, oldPath, targetPath string,
	expectedModels int,
	openDB func() (*gorm.DB, func(), error),
	workerCheck func(time.Time) bool,
	financeCheck func(context.Context) bool,
) (any, error) {
	switch action {
	case "seed", "migrate-schema", "preview", "apply", "verify", "rollback-preview", "rollback":
	default:
		return nil, errors.New("invalid action")
	}
	now := time.Now().UTC()
	var p s89Plan
	if err := read0600(planPath, &p); err != nil {
		return nil, errors.New("plan gate")
	}
	if err := validatePlanForAction(action, p, now); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(targetPath) || filepath.Base(targetPath) != "attestation.json" ||
		filepath.Base(filepath.Dir(targetPath)) != "cost" || !strings.HasSuffix(filepath.Base(filepath.Dir(filepath.Dir(targetPath))), p.Source) ||
		(oldPath != "" && filepath.Clean(oldPath) == filepath.Clean(targetPath)) {
		return nil, errors.New("release-scoped attestation path gate")
	}
	dir := filepath.Dir(targetPath)
	actualDir, err := filepath.EvalSymlinks(dir)
	if err != nil || filepath.Clean(actualDir) != filepath.Clean(dir) {
		return nil, errors.New("attestation directory identity gate")
	}
	unlock, err := lockAttestationDir(dir)
	if err != nil {
		return nil, err
	}
	defer unlock()

	db, closeDB, err := openDB()
	if err != nil {
		return nil, err
	}
	if closeDB != nil {
		defer closeDB()
	}
	prevDB := model.DB
	prevW, prevF := model.ZTAPIReferralWorkerCapabilityCheck, model.ZTAPIReferralFinanceCapabilityCheck
	model.DB = db
	model.ZTAPIReferralWorkerCapabilityCheck = workerCheck
	model.ZTAPIReferralFinanceCapabilityCheck = financeCheck
	defer func() {
		model.DB = prevDB
		model.ZTAPIReferralWorkerCapabilityCheck, model.ZTAPIReferralFinanceCapabilityCheck = prevW, prevF
	}()

	if action == "seed" {
		if _, err := os.Lstat(targetPath); !os.IsNotExist(err) {
			return nil, errors.New("refusing to overwrite initial release proof")
		}
		if err := verifyBaseline39(ctx, db, p); err != nil {
			return nil, err
		}
		var proof model.ZTAPIReferralCostAttestation
		if read0600(oldPath, &proof) != nil || proof.TransitionCatalogSHA256 != "" {
			return nil, errors.New("sealed baseline proof unavailable")
		}
		_ = os.Setenv("ZTAPI_SOURCE_COMMIT", p.OldSource)
		_ = os.Setenv("ZTAPI_REFERRAL_COST_ATTESTATION_FILE", oldPath)
		if err := requireReady(ctx, db, now); err != nil {
			return nil, err
		}
		_ = os.Setenv("ZTAPI_SOURCE_COMMIT", p.Source)
		hash, keys, err := model.ZTAPIReferralCatalogIdentity(ctx, db)
		if err != nil || !slices.Equal(keys, proof.PriceGate.RequiredKeys) {
			return nil, errors.New("baseline price evidence changed")
		}
		proof.CatalogSHA256 = hash
		if writeAttestation(targetPath, proof) != nil {
			return nil, errors.New("seed attestation write failed")
		}
		_ = os.Setenv("ZTAPI_REFERRAL_COST_ATTESTATION_FILE", targetPath)
		if err := requireReady(ctx, db, now); err != nil {
			return nil, err
		}
		return map[string]any{"action": "seed", "catalog_sha256": hash, "paid_calls": 0}, nil
	}

	_ = os.Setenv("ZTAPI_SOURCE_COMMIT", p.Source)
	_ = os.Setenv("ZTAPI_REFERRAL_COST_ATTESTATION_FILE", targetPath)
	var current model.ZTAPIReferralCostAttestation
	if read0600(targetPath, &current) != nil || current.TransitionCatalogSHA256 != "" {
		return nil, errors.New("active seal not final")
	}
	if err := requireReady(ctx, db, now); err != nil {
		return nil, err
	}

	if action == "migrate-schema" {
		if err := verifyBaseline39(ctx, db, p); err != nil {
			return nil, err
		}
		created, err := model.MigrateZTAPIS89NanoSchema(ctx, db)
		if err != nil {
			return nil, err
		}
		if err := requireReady(ctx, db, now); err != nil {
			return nil, err
		}
		return map[string]any{"action": "migrate-schema", "created_tables": created, "schema_verified": true, "paid_calls": 0}, nil
	}

	if action == "verify" {
		if expectedModels == 39 {
			if err := verifyBaseline39(ctx, db, p); err != nil {
				return nil, err
			}
		}
		profit, err := verifyProfitCatalog(ctx, db, now, expectedModels)
		if err != nil {
			return nil, err
		}
		profit["action"] = "verify"
		profit["catalog_sha256"] = current.CatalogSHA256
		profit["paid_calls"] = 0
		return profit, nil
	}

	// Strictly read-only schema check for preview, apply, rollback-preview, and rollback (NEVER executes AutoMigrate / DDL).
	if err := model.VerifyZTAPIS89NanoSchemaReadOnly(ctx, db); err != nil {
		return nil, err
	}

	preHash, keys, err := model.ZTAPIReferralCatalogIdentity(ctx, db)
	if err != nil || current.CatalogSHA256 != preHash || !slices.Equal(keys, current.PriceGate.RequiredKeys) {
		return nil, errors.New("pre-flip seal drift")
	}

	if action == "rollback-preview" || action == "rollback" {
		var baselineProof model.ZTAPIReferralCostAttestation
		if read0600(oldPath, &baselineProof) != nil || baselineProof.TransitionCatalogSHA256 != "" {
			return nil, errors.New("sealed 39-model baseline proof unavailable")
		}
		var final39 model.ZTAPIReferralCostAttestation
		var profit39 map[string]any
		stagedTransition := false
		rbRes, rbErr := model.RollbackZTAPIS89Launch(ctx, model.ZTAPIS89RollbackInput{
			ExpectedIDs:    p.Baseline,
			EvidenceSHA256: p.Evidence,
			OperatorID:     p.Operator,
			RollbackedAt:   now.Unix(),
		}, action == "rollback-preview", func(tx *gorm.DB, _ model.ZTAPIS89RollbackResult) error {
			transition, target, err := model.BuildZTAPIS89ReferralRollbackTransition(ctx, tx, current, preHash, keys, baselineProof, now)
			if err != nil {
				return err
			}
			final39 = target
			if action == "rollback" {
				if writeAttestation(targetPath, transition) != nil {
					return errors.New("stage rollback transition proof failed")
				}
				stagedTransition = true
				if err := requireReady(ctx, tx, now); err != nil {
					return err
				}
				p39, err := verifyProfitCatalog(ctx, tx, now, 39)
				if err != nil {
					return err
				}
				profit39 = p39
			} else {
				p39, err := verifyReadyAndProfitWithTempProof(ctx, tx, target, now, 39)
				if err != nil {
					return err
				}
				profit39 = p39
			}
			return nil
		})
		if rbErr != nil {
			if stagedTransition {
				_ = writeAttestation(targetPath, current)
			}
			return nil, fmt.Errorf("rollback did not complete; catalog and staged proof verified/restored: %w", rbErr)
		}
		if action == "rollback" {
			if writeAttestation(targetPath, final39) != nil || requireReady(ctx, db, now) != nil {
				return nil, errors.New("rollback transaction committed; final 39-model seal requires readback")
			}
			if _, err := verifyProfitCatalog(ctx, db, now, 39); err != nil {
				return nil, err
			}
		} else {
			afterHash, _, err := model.ZTAPIReferralCatalogIdentity(ctx, db)
			if err != nil || afterHash != preHash {
				return nil, errors.New("rollback-preview mutated active catalog")
			}
		}
		return map[string]any{
			"action":         action,
			"catalog_sha256": final39.CatalogSHA256,
			"profit":         profit39,
			"result":         rbRes,
			"paid_calls":     0,
		}, nil
	}

	// action == "preview" || action == "apply"
	if err := verifyBaseline39(ctx, db, p); err != nil {
		return nil, err
	}
	var creds s89Credentials
	if read0600(credPath, &creds) != nil || common.HashZTAPIKey(creds.Gemini) != p.GeminiSHA || common.HashZTAPIKey(creds.Nano) != p.NanoSHA {
		return nil, errors.New("production credential binding mismatch")
	}
	var final model.ZTAPIReferralCostAttestation
	var profit45 map[string]any
	stagedTransition := false
	result, err := model.ApplyZTAPIS89Launch(ctx, model.ZTAPIS89LaunchInput{
		ExpectedIDs:      p.Baseline,
		GeminiCredential: creds.Gemini,
		NanoCredential:   creds.Nano,
		EvidenceSHA256:   p.Evidence,
		OperatorID:       p.Operator,
		ApprovedAt:       p.ApprovedAt,
	}, action == "preview", func(tx *gorm.DB, _ model.ZTAPIS89LaunchResult) error {
		transition, target, err := model.BuildZTAPIS89ReferralTransition(ctx, tx, current, preHash, keys, now)
		if err != nil {
			return err
		}
		final = target
		if action == "apply" {
			if writeAttestation(targetPath, transition) != nil {
				return errors.New("stage proof failed")
			}
			stagedTransition = true
			if err := requireReady(ctx, tx, now); err != nil {
				return err
			}
			p45, err := verifyProfitCatalog(ctx, tx, now, 45)
			if err != nil {
				return err
			}
			profit45 = p45
		} else {
			// Both preview AND apply MUST pass the full 45-model all-bucket ReadZTAPIProfitCatalog MeetsFloor gate before commit/rollback!
			p45, err := verifyReadyAndProfitWithTempProof(ctx, tx, target, now, 45)
			if err != nil {
				return err
			}
			profit45 = p45
		}
		return nil
	})
	if err != nil {
		if stagedTransition {
			_ = writeAttestation(targetPath, current)
		}
		return nil, fmt.Errorf("transaction did not complete; read back catalog and staged proof before retry: %w", err)
	}
	if action == "apply" {
		if writeAttestation(targetPath, final) != nil || requireReady(ctx, db, now) != nil {
			return nil, errors.New("transaction committed; final seal requires readback")
		}
		if _, err := verifyProfitCatalog(ctx, db, now, 45); err != nil {
			return nil, err
		}
	} else {
		afterHash, _, err := model.ZTAPIReferralCatalogIdentity(ctx, db)
		if err != nil || afterHash != preHash || verifyBaseline39(ctx, db, p) != nil {
			return nil, errors.New("preview mutated baseline catalog")
		}
	}
	return map[string]any{
		"action":         action,
		"catalog_sha256": final.CatalogSHA256,
		"profit":         profit45,
		"result":         result,
		"paid_calls":     0,
	}, nil
}

func main() {
	action := flag.String("action", "", "seed, migrate-schema, preview, apply, verify, rollback-preview, rollback")
	planPath := flag.String("plan", "", "protected release plan (0600)")
	credPath := flag.String("credentials", "", "protected runtime credentials for channels #15 & #16 (0600)")
	oldPath := flag.String("old-proof", "", "historical immutable 39-model attestation (0600)")
	target := flag.String("attestation", "", "new release attestation (0600)")
	expectedModels := flag.Int("expected-models", 45, "expected published model count for -action=verify (45 or 39)")
	flag.Parse()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	result, err := run(ctx, *action, *planPath, *credPath, *oldPath, *target, *expectedModels)
	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
	_ = json.NewEncoder(os.Stdout).Encode(result)
}
