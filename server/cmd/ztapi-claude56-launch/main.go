//go:build linux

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
	"syscall"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	driver "github.com/go-sql-driver/mysql"
	"golang.org/x/sys/unix"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type plan struct {
	OldSource  string           `json:"old_source"`
	Source     string           `json:"source"`
	Evidence   string           `json:"evidence_sha256"`
	Operator   int              `json:"operator_id"`
	ApprovedAt int64            `json:"approved_at"`
	Baseline   map[string]int64 `json:"baseline_snapshot_ids"`

	ClaudeSHA string `json:"claude_credential_sha256"`
}

var sha40 = regexp.MustCompile(`^[0-9a-f]{40}$`)
var sha64 = regexp.MustCompile(`^[0-9a-f]{64}$`)

func read0600(path string, out any) error {
	if !filepath.IsAbs(path) {
		return errors.New("protected file path must be absolute")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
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
	var owner *syscall.Stat_t
	if err == nil {
		owner, _ = info.Sys().(*syscall.Stat_t)
		if owner == nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
			return errors.New("unsafe attestation target")
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".qianxing-attestation-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if owner != nil {
		if err := f.Chown(int(owner.Uid), int(owner.Gid)); err != nil {
			return err
		}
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
	if err := os.Rename(f.Name(), path); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}

func verifyBaseline(ctx context.Context, db *gorm.DB, p plan) error {
	var configs []model.ZTAPIModelConfig
	if err := db.WithContext(ctx).Where("published = ?", true).Find(&configs).Error; err != nil {
		return err
	}
	if len(configs) != 37 || len(p.Baseline) != 37 || p.Baseline["zt-claude-sonnet-5"] != 1705 {
		return errors.New("37-model baseline not proven")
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
		return errors.New("live referral readiness blocked")
	}
	verdict, err := model.EvaluateZTAPIReferralPriceGate(input.PriceGate)
	if err != nil || !verdict.Allowed {
		return errors.New("referral margin blocked")
	}
	return nil
}

func run(ctx context.Context, action, planPath, oldPath, targetPath string) (any, error) {
	var p plan
	if read0600(planPath, &p) != nil || !sha40.MatchString(p.Source) || !sha40.MatchString(p.OldSource) || p.Source == p.OldSource ||
		p.Evidence != "300663fbf68e2f3040640cfebd72432ebbb25b5d2f98dc5808538e37f97998b3" || !sha64.MatchString(p.ClaudeSHA) ||
		p.Operator <= 0 || p.ApprovedAt <= 0 || p.ApprovedAt > time.Now().Unix() {
		return nil, errors.New("plan gate")
	}
	if !filepath.IsAbs(targetPath) || filepath.Base(targetPath) != "attestation.json" ||
		filepath.Base(filepath.Dir(targetPath)) != "cost" || !strings.HasSuffix(filepath.Base(filepath.Dir(filepath.Dir(targetPath))), p.Source) ||
		filepath.Clean(oldPath) == filepath.Clean(targetPath) {
		return nil, errors.New("release-scoped attestation path gate")
	}
	dir := filepath.Dir(targetPath)
	actualDir, err := filepath.EvalSymlinks(dir)
	if err != nil || actualDir != dir {
		return nil, errors.New("attestation directory identity gate")
	}
	lock, err := os.Open(dir)
	if err != nil {
		return nil, errors.New("attestation lock unavailable")
	}
	defer lock.Close()
	if unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return nil, errors.New("attestation operation already in progress")
	}
	config, err := driver.ParseDSN(os.Getenv("SQL_DSN"))
	if err != nil || config.Net != "tcp" || config.DBName == "" {
		return nil, errors.New("MySQL connection configuration unavailable")
	}
	config.Timeout, config.ReadTimeout, config.WriteTimeout = 5*time.Second, 25*time.Second, 25*time.Second
	common.UsingMySQL = true
	db, err := gorm.Open(mysql.Open(config.FormatDSN()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return nil, errors.New("MySQL connection failed")
	}
	conn, err := db.DB()
	if err != nil {
		return nil, errors.New("MySQL connection pool unavailable")
	}
	defer conn.Close()
	model.DB = db
	model.ZTAPIReferralWorkerCapabilityCheck = service.ZTAPIReferralWorkerReady
	model.ZTAPIReferralFinanceCapabilityCheck = service.ZTAPIReferralFinanceCapabilityReady
	now := time.Now().UTC()
	if action != "seed" && action != "apply" && action != "preview" && action != "verify" {
		return nil, errors.New("invalid action")
	}
	if action == "seed" {
		if _, err := os.Lstat(targetPath); !os.IsNotExist(err) {
			return nil, errors.New("refusing to overwrite initial release proof")
		}
		if err := verifyBaseline(ctx, db, p); err != nil {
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
		return map[string]any{"catalog_sha256": hash, "paid_calls": 0}, nil
	}

	_ = os.Setenv("ZTAPI_SOURCE_COMMIT", p.Source)
	_ = os.Setenv("ZTAPI_REFERRAL_COST_ATTESTATION_FILE", targetPath)
	if err := requireReady(ctx, db, now); err != nil {
		return nil, err
	}
	if action == "verify" {
		return verifyProfit(ctx, db, now)
	}
	var current model.ZTAPIReferralCostAttestation
	if read0600(targetPath, &current) != nil || current.TransitionCatalogSHA256 != "" {
		return nil, errors.New("active seal not final")
	}
	preHash, keys, err := model.ZTAPIReferralCatalogIdentity(ctx, db)
	if err != nil || current.CatalogSHA256 != preHash || !slices.Equal(keys, current.PriceGate.RequiredKeys) {
		return nil, errors.New("pre-flip seal drift")
	}
	var final model.ZTAPIReferralCostAttestation
	result, err := model.ApplyZTAPIClaude56Launch(ctx, model.ZTAPIClaude56LaunchInput{ExpectedIDs: p.Baseline, OperatorID: p.Operator, ApprovedAt: p.ApprovedAt, CredentialSHA256: p.ClaudeSHA}, action == "preview", func(tx *gorm.DB, ids map[string]int64) error {
		transition, target, err := model.BuildZTAPIClaude56ReferralTransition(ctx, tx, current, preHash, keys, now)
		if err != nil {
			return err
		}
		final = target
		if action == "apply" && writeAttestation(targetPath, transition) != nil {
			return errors.New("stage proof failed")
		}
		if action == "apply" {
			if err := requireReady(ctx, tx, now); err != nil {
				return err
			}
			if _, err := verifyProfit(ctx, tx, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		// Preserve a staged dual proof on ambiguous commit; it admits either
		// known catalog while the operator reads back the real commit outcome.
		return nil, errors.New("transaction did not complete; read back catalog and staged proof before retry")
	}
	if action != "preview" && (writeAttestation(targetPath, final) != nil || requireReady(ctx, db, now) != nil) {
		return nil, errors.New("transaction committed; final seal requires readback")
	}
	return map[string]any{"catalog_sha256": final.CatalogSHA256, "result": result, "action": action, "paid_calls": 0}, nil
}

func verifyProfit(ctx context.Context, db *gorm.DB, at time.Time) (map[string]any, error) {
	catalog, err := model.ReadZTAPIProfitCatalog(ctx, db, at)
	if err != nil || len(catalog.Buckets) != 39 {
		return nil, errors.New("profit catalog not ready")
	}
	buckets := 0
	for source, items := range catalog.Buckets {
		if len(items) == 0 || ((source == "claude-opus-5-6" || source == "claude-sonnet-5-6") && len(items) != 5) {
			return nil, errors.New("incomplete supplier bucket coverage")
		}
		for _, item := range items {
			if !item.MeetsFloor {
				return nil, errors.New("net margin below floor")
			}
			buckets++
		}
	}
	return map[string]any{"models": len(catalog.Buckets), "buckets": buckets, "fx": catalog.Basis.FX, "all_meet_floor": true}, nil
}
func main() {
	action := flag.String("action", "", "seed, preview, apply, verify")
	planPath := flag.String("plan", "", "protected release plan")
	oldPath := flag.String("old-proof", "", "historical immutable attestation")
	target := flag.String("attestation", "", "new release attestation")
	flag.Parse()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	result, err := run(ctx, *action, *planPath, *oldPath, *target)
	if err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
	_ = json.NewEncoder(os.Stdout).Encode(result)
}
