package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	driver "github.com/go-sql-driver/mysql"
	"github.com/shopspring/decimal"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type options struct {
	action, attestation, source, evidence, mysqlAddr string
	baselineAttestation                              string
	operator                                         int
}

type receipt struct {
	Action           string                                       `json:"action"`
	PreCatalogSHA    string                                       `json:"pre_catalog_sha256"`
	TargetCatalogSHA string                                       `json:"target_catalog_sha256"`
	RequiredKeyCount int                                          `json:"required_key_count"`
	PriceGateAllowed bool                                         `json:"price_gate_allowed"`
	PaidCalls        int                                          `json:"paidCalls"`
	Result           model.ZTAPIYunxinImageFullTierResult20261211 `json:"result"`
}

var safeCode = regexp.MustCompile(`^(multiref|fulltiers)_[a-z0-9_]{1,80}$`)

func main() {
	var o options
	flag.StringVar(&o.action, "action", "", "explicitly select preview, apply, or recover-seal")
	flag.StringVar(&o.attestation, "attestation", "", "new release's sealed host attestation path")
	flag.StringVar(&o.baselineAttestation, "baseline-attestation", "", "private pre-apply attestation backup for recover-seal")
	flag.StringVar(&o.source, "source-commit", "", "new running release's public source commit")
	flag.StringVar(&o.evidence, "yunxin-image-evidence", "", "private reviewed three-receipt evidence file")
	flag.StringVar(&o.mysqlAddr, "mysql-addr", "", "optional numeric MySQL address override")
	flag.IntVar(&o.operator, "operator", 1, "catalog operator ID")
	flag.Parse()
	if flag.NArg() != 0 {
		fail(errors.New("multiref_unexpected_arguments"))
	}
	if o.action == "rc70-preview" || o.action == "rc70-apply" || o.action == "rc70-seal" {
		result, err := runRC70(o)
		if err != nil {
			fail(err)
		}
		raw, err := common.Marshal(result)
		if err != nil {
			fail(err)
		}
		fmt.Println(string(raw))
		return
	}
	result, err := run(o)
	if err != nil {
		fail(err)
	}
	raw, err := common.Marshal(result)
	if err != nil {
		fail(errors.New("multiref_result_encoding_failed"))
	}
	fmt.Println(string(raw))
}

func fail(err error) {
	code := err.Error()
	if !safeCode.MatchString(code) {
		code = "multiref_transaction_blocked"
	}
	fmt.Fprintln(os.Stderr, code)
	os.Exit(1)
}

func run(o options) (receipt, error) {
	var result receipt
	if (o.action != "preview" && o.action != "apply" && o.action != "recover-seal") || o.operator <= 0 || !validSHA(o.source, 40) ||
		o.source == model.ZTAPIYunxinImageMultiRefBaselineSource20261211 || !filepath.IsAbs(o.evidence) || filepath.Base(o.evidence) == "attestation.json" {
		return result, errors.New("multiref_invalid_arguments")
	}
	baselinePath := o.attestation
	if o.action == "recover-seal" {
		if !filepath.IsAbs(o.baselineAttestation) || filepath.Clean(o.baselineAttestation) != o.baselineAttestation || o.baselineAttestation == o.attestation {
			return result, errors.New("multiref_requires_independent_baseline_backup")
		}
		if dir := filepath.Dir(o.baselineAttestation); !realDirectory(dir) {
			return result, errors.New("multiref_requires_independent_baseline_backup")
		}
		baselinePath = o.baselineAttestation
	} else if o.baselineAttestation != "" {
		return result, errors.New("multiref_invalid_arguments")
	}
	if err := validateCandidatePath(o.attestation); err != nil {
		return result, err
	}
	evidence, _, err := readPrivateFile(o.evidence, 512<<10)
	if err != nil {
		return result, errors.New("multiref_evidence_not_regular_or_private")
	}
	if fmt.Sprintf("%x", sha256.Sum256(evidence)) != model.ZTAPIYunxinImageMultiRefEvidenceSHA20261211 {
		return result, errors.New("multiref_evidence_digest_mismatch")
	}
	old, oldRaw, oldInfo, err := readSealedAttestation(baselinePath)
	if err != nil {
		return result, err
	}
	dsn, err := driver.ParseDSN(os.Getenv("ZTAPI_STABILITY_MYSQL_DSN"))
	if err != nil || dsn.Net != "tcp" || dsn.DBName == "" || dsn.User == "" || dsn.Passwd == "" {
		return result, errors.New("multiref_requires_private_mysql_dsn")
	}
	if o.mysqlAddr != "" {
		_, port, err := net.SplitHostPort(dsn.Addr)
		if err != nil || net.ParseIP(o.mysqlAddr) == nil {
			return result, errors.New("multiref_invalid_mysql_address_override")
		}
		dsn.Addr = net.JoinHostPort(o.mysqlAddr, port)
	}
	dsn.Timeout, dsn.ReadTimeout, dsn.WriteTimeout = 5*time.Second, 60*time.Second, 60*time.Second
	common.UsingMySQL, common.UsingSQLite = true, false
	db, err := gorm.Open(mysql.Open(dsn.FormatDSN()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return result, errors.New("multiref_database_unavailable")
	}
	conn, err := db.DB()
	if err != nil {
		return result, errors.New("multiref_database_unavailable")
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	model.DB = db.WithContext(ctx)

	// The release runbook independently verifies the actual main's finance and
	// worker probes. The one-shot process checks catalog and cost readiness only.
	model.ZTAPIReferralFinanceCapabilityCheck = func(context.Context) bool { return true }
	model.ZTAPIReferralWorkerCapabilityCheck = func(time.Time) bool { return true }
	for k, v := range map[string]string{
		"ZTAPI_REFERRAL_WORKER_ENABLED": "true", "ZTAPI_SOURCE_COMMIT": o.source,
		"ZTAPI_REFERRAL_COST_ATTESTATION_FILE": o.attestation,
	} {
		if os.Setenv(k, v) != nil {
			return result, errors.New("multiref_cli_environment_failed")
		}
	}

	if o.action == "recover-seal" {
		return sealCommitted(ctx, db, o, old, oldRaw)
	}
	return migrate(ctx, db, o, evidence, old, oldRaw, oldInfo)
}

func migrate(ctx context.Context, db *gorm.DB, o options, evidence []byte, old model.ZTAPIReferralCostAttestation, oldRaw []byte, oldInfo os.FileInfo) (receipt, error) {
	var out receipt
	preview := o.action == "preview"
	target, targetInfo := o.attestation, oldInfo
	if preview {
		f, err := os.CreateTemp(filepath.Dir(target), ".multiref-preview-*")
		if err != nil {
			return out, errors.New("multiref_preview_attestation_unavailable")
		}
		target = f.Name()
		defer os.Remove(target)
		if f.Close() != nil {
			return out, errors.New("multiref_preview_attestation_unavailable")
		}
		targetInfo, err = os.Lstat(target)
		if err != nil {
			return out, errors.New("multiref_preview_attestation_unavailable")
		}
	}
	preHash := old.CatalogSHA256
	var prospective, transitionRaw []byte
	var targetHash string
	var lastSnapshotID int64
	var attemptedStage bool
	checkBaseline := func(tx *gorm.DB) error {
		hash, keys, err := model.ZTAPIReferralCatalogIdentity(ctx, tx)
		current, info, fileErr := readPrivateFile(o.attestation, maxAttestation)
		if err != nil || hash != preHash || validateUnchangedGate(old.PriceGate, keys) != nil ||
			fileErr != nil || !os.SameFile(oldInfo, info) || !bytes.Equal(current, oldRaw) || checkReady(ctx, tx) != nil {
			return errors.New("multiref_candidate_referral_baseline_not_verified")
		}
		if err := checkProductionPublication(tx); err != nil {
			return err
		}
		if err := tx.Model(&model.ZTAPIModelPublicationSnapshot{}).Select("COALESCE(MAX(id), 0)").Scan(&lastSnapshotID).Error; err != nil || lastSnapshotID <= 0 {
			return errors.New("multiref_baseline_snapshot_ceiling_unavailable")
		}
		return nil
	}
	checkAndStage := func(tx *gorm.DB) error {
		hash, keys, err := model.ZTAPIReferralCatalogIdentity(ctx, tx)
		if err != nil || !validSHA(hash, 64) || hash == preHash || validateUnchangedGate(old.PriceGate, keys) != nil {
			return errors.New("multiref_prospective_cost_identity_failed")
		}
		targetHash = hash
		stagedAt := time.Now().UTC().Truncate(time.Second)
		transition, final, err := attestationPhases(old, hash, stagedAt)
		if err != nil {
			return err
		}
		prospective, err = encodeAttestation(final)
		if err != nil {
			return err
		}
		transitionRaw, err = encodeAttestation(transition)
		if err != nil {
			return err
		}
		if !preview {
			appends, err := readMultiRefAppends(tx, o.operator)
			if err != nil {
				return err
			}
			if err := verifyMultiRefSnapshotDelta(tx, lastSnapshotID, appends); err != nil {
				return err
			}
			plan := recoveryPlan{Version: 1, Source: o.source, Operator: o.operator, EvidenceSHA: digestBytes(evidence), StagedAt: stagedAt.Unix(),
				PreCatalogSHA: preHash, TargetCatalogSHA: hash, BaselineProofSHA: digestBytes(oldRaw), TransitionProofSHA: digestBytes(transitionRaw),
				SealedProofSHA: digestBytes(prospective), LastBaselineSnapshotID: lastSnapshotID, Result: appends}
			if err := saveRecoveryPlan(recoveryPlanPath(target), plan); err != nil {
				return errors.New("multiref_recovery_plan_write_failed")
			}
		}
		attemptedStage = true
		expectedRaw := oldRaw
		if preview {
			expectedRaw = nil
		}
		if err := atomicReplaceChecked(target, targetInfo, expectedRaw, transitionRaw); err != nil {
			return errors.New("multiref_transition_write_failed")
		}
		if os.Setenv("ZTAPI_REFERRAL_COST_ATTESTATION_FILE", target) != nil {
			return errors.New("multiref_cli_environment_failed")
		}
		defer os.Setenv("ZTAPI_REFERRAL_COST_ATTESTATION_FILE", o.attestation)
		return checkReady(ctx, tx)
	}

	result, err := model.ApplyZTAPIYunxinImageMultiRef20261211(ctx, o.operator, evidence, preview, checkBaseline, checkAndStage)
	if err != nil {
		if attemptedStage && !preview {
			recoverCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if err := restoreBaselineAfterAmbiguousCommit(recoverCtx, db, target, preHash, old.PriceGate.RequiredKeys,
				oldRaw, transitionRaw, model.WithZTAPICatalogRecoveryLock, model.ZTAPIReferralCatalogIdentity); err != nil {
				return out, err
			}
		}
		return out, err
	}
	if preview {
		if err := checkBaseline(db); err != nil {
			return out, errors.New("multiref_preview_baseline_not_restored")
		}
	} else {
		sealCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return sealCommitted(sealCtx, db, o, old, oldRaw)
	}
	return receipt{Action: o.action, PreCatalogSHA: preHash, TargetCatalogSHA: targetHash, RequiredKeyCount: len(old.PriceGate.RequiredKeys),
		PriceGateAllowed: true, PaidCalls: 0, Result: result}, nil
}

type productionPublication struct {
	ConfigID      int
	SnapshotID    int64
	Version       uint64
	PriceSourceID int64
}

// The committed fulltiers receipt, not its rolled-back preview.
var productionFullTierPublications = []productionPublication{
	{ConfigID: 85, SnapshotID: 1718, Version: 31, PriceSourceID: 1949},
	{ConfigID: 119, SnapshotID: 1719, Version: 3, PriceSourceID: 1950},
	{ConfigID: 120, SnapshotID: 1720, Version: 3, PriceSourceID: 1951},
}

func checkProductionPublication(tx *gorm.DB) error {
	ids := make([]int, 0, len(productionFullTierPublications))
	for _, item := range productionFullTierPublications {
		ids = append(ids, item.ConfigID)
	}
	var current []productionPublication
	if err := tx.Table("ztapi_model_configs AS c").
		Select("c.id AS config_id, c.publication_snapshot_id AS snapshot_id, c.version AS version, s.price_source_id AS price_source_id").
		Joins("JOIN ztapi_model_publication_snapshots AS s ON s.id = c.publication_snapshot_id AND s.model_config_id = c.id AND s.model_version = c.version").
		Where("c.published = ? AND c.id IN ?", true, ids).Order("c.id ASC").Scan(&current).Error; err != nil {
		return errors.New("multiref_production_fulltiers_baseline_unavailable")
	}
	return validateProductionPublication(current)
}

func validateProductionPublication(current []productionPublication) error {
	if !slices.Equal(current, productionFullTierPublications) {
		return errors.New("multiref_production_fulltiers_baseline_changed")
	}
	return nil
}

func attestationPhases(old model.ZTAPIReferralCostAttestation, target string, now time.Time) (transition, sealed model.ZTAPIReferralCostAttestation, err error) {
	if !validSHA(target, 64) || target == old.CatalogSHA256 ||
		old.TransitionCatalogSHA256 != "" || old.TransitionPriceGate != nil || old.TransitionExpiresAt != 0 ||
		old.ExpiresAt <= now.Add(5*time.Minute).Unix() {
		return transition, sealed, errors.New("multiref_attestation_transition_not_safe")
	}
	transition, sealed = old, old
	sealed.CatalogSHA256 = target
	transition.TransitionCatalogSHA256 = target
	gate := old.PriceGate
	transition.TransitionPriceGate = &gate
	transition.TransitionExpiresAt = min(old.ExpiresAt, now.Add(30*time.Minute).Unix())
	return transition, sealed, nil
}

const requiredCostKeys = 206

func validateUnchangedGate(gate model.ZTAPIReferralPriceGateInput, keys []string) error {
	if len(keys) != requiredCostKeys || !slices.Equal(gate.RequiredKeys, keys) {
		return errors.New("multiref_required_cost_keys_changed")
	}
	reviewed, err := model.BuildZTAPIYunxinImagePriceGate20261211()
	if err != nil || len(reviewed) != 15 {
		return errors.New("multiref_reviewed_cost_keys_unavailable")
	}
	for _, current := range gate.Items {
		want, ok := reviewed[current.Key]
		if !ok {
			continue
		}
		if !slices.Contains(keys, current.Key) || !sameDecimal(current.CustomerRevenue, want.CustomerRevenue) ||
			!sameDecimal(current.SupplierCostUpperBound, want.SupplierCostUpperBound) {
			return errors.New("multiref_reviewed_cost_price_mismatch")
		}
		delete(reviewed, current.Key)
	}
	if len(reviewed) != 0 {
		return errors.New("multiref_reviewed_cost_evidence_missing")
	}
	out, err := model.EvaluateZTAPIReferralPriceGate(gate)
	if err != nil || !out.Allowed || len(out.BlockedReasons) != 0 {
		return errors.New("multiref_referral_margin_gate_blocked")
	}
	return nil
}

func checkReady(ctx context.Context, db *gorm.DB) error {
	in, blockers, err := model.ProductionZTAPIReferralReadiness(ctx, db, time.Now().UTC())
	if err != nil || len(blockers) != 0 || !in.FinanceReady || !in.WorkerReady || !in.PlatformFeeKnown {
		return errors.New("multiref_referral_cost_readiness_blocked")
	}
	out, err := model.EvaluateZTAPIReferralPriceGate(in.PriceGate)
	if err != nil || !out.Allowed || len(out.BlockedReasons) != 0 {
		return errors.New("multiref_referral_margin_gate_blocked")
	}
	return nil
}

func sameDecimal(a, b string) bool {
	x, errX := decimal.NewFromString(a)
	y, errY := decimal.NewFromString(b)
	return errX == nil && errY == nil && x.Equal(y)
}

func validSHA(s string, size int) bool {
	decoded, err := hex.DecodeString(s)
	return len(s) == size && err == nil && hex.EncodeToString(decoded) == s
}
