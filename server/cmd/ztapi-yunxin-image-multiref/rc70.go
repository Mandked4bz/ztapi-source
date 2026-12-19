package main

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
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

type rc70Receipt struct {
	Action                string `json:"action"`
	Before                string `json:"before_catalog_sha256"`
	After                 string `json:"after_catalog_sha256"`
	BeforeKeys, AfterKeys int
	PaidCalls             int                          `json:"paidCalls"`
	Result                model.ZTAPIRC70CatalogResult `json:"result"`
}

func rc70ExtendedGate(ctx context.Context, db *gorm.DB, old model.ZTAPIReferralPriceGateInput, keys []string) (model.ZTAPIReferralPriceGateInput, error) {
	if len(keys) != len(old.RequiredKeys)+2 {
		return old, errors.New("multiref_rc70_unexpected_cost_keys")
	}
	oldReport, err := model.EvaluateZTAPIReferralPriceGate(old)
	if err != nil || !oldReport.Allowed {
		return old, errors.New("multiref_rc70_baseline_margin_blocked")
	}
	for _, key := range old.RequiredKeys {
		if !slices.Contains(keys, key) {
			return old, errors.New("multiref_rc70_existing_cost_key_removed")
		}
	}
	items, err := model.BuildZTAPIRC70KimiPriceGateItems(db.WithContext(ctx))
	if err != nil {
		return old, err
	}
	next := old
	next.RequiredKeys = slices.Clone(keys)
	next.Items = slices.Clone(old.Items)
	for _, key := range keys {
		if slices.Contains(old.RequiredKeys, key) {
			continue
		}
		if !strings.HasPrefix(key, "kimi-k3/"+model.ZTAPIProtocolOpenAICompatible+"/channel:2/tier:1/") {
			return old, errors.New("multiref_rc70_unapproved_cost_key")
		}
		if !strings.HasSuffix(key, "/cache_write_5m") && !strings.HasSuffix(key, "/cache_write_1h") {
			return old, errors.New("multiref_rc70_unapproved_cost_dimension")
		}
		item, ok := items[key]
		if !ok {
			return old, errors.New("multiref_rc70_cost_evidence_missing")
		}
		next.Items = append(next.Items, item)
	}
	sort.Slice(next.Items, func(i, j int) bool { return next.Items[i].Key < next.Items[j].Key })
	report, err := model.EvaluateZTAPIReferralPriceGate(next)
	if err != nil || !report.Allowed {
		return old, errors.New("multiref_rc70_prospective_margin_blocked")
	}
	return next, nil
}

func runRC70(o options) (rc70Receipt, error) {
	out := rc70Receipt{Action: o.action}
	dir := filepath.Dir(o.attestation)
	if o.operator <= 0 || !validSHA(o.source, 40) || !filepath.IsAbs(o.attestation) || filepath.Clean(o.attestation) != o.attestation || filepath.Base(o.attestation) != "attestation.json" || filepath.Base(dir) != "cost" || !strings.HasPrefix(filepath.Base(filepath.Dir(dir)), "rc70-adaptation-") || !realDirectory(dir) {
		return out, errors.New("multiref_rc70_independent_attestation_required")
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return out, errors.New("multiref_rc70_private_directory_required")
	}
	baseline := o.attestation
	if o.action == "rc70-seal" {
		baseline = o.baselineAttestation
		if !filepath.IsAbs(baseline) || filepath.Clean(baseline) != baseline || baseline == o.attestation || !realDirectory(filepath.Dir(baseline)) {
			return out, errors.New("multiref_rc70_baseline_backup_required")
		}
	} else if o.baselineAttestation != "" {
		return out, errors.New("multiref_rc70_invalid_arguments")
	}
	old, oldRaw, oldInfo, err := readSealedAttestation(baseline)
	if err != nil {
		return out, err
	}
	out.Before, out.BeforeKeys = old.CatalogSHA256, len(old.PriceGate.RequiredKeys)
	dsn, err := driver.ParseDSN(os.Getenv("ZTAPI_STABILITY_MYSQL_DSN"))
	if err != nil || dsn.Net != "tcp" || dsn.DBName == "" || dsn.User == "" || dsn.Passwd == "" {
		return out, errors.New("multiref_rc70_mysql_dsn_required")
	}
	if o.mysqlAddr != "" {
		_, port, err := net.SplitHostPort(dsn.Addr)
		if err != nil || net.ParseIP(o.mysqlAddr) == nil {
			return out, errors.New("multiref_rc70_invalid_mysql_addr")
		}
		dsn.Addr = net.JoinHostPort(o.mysqlAddr, port)
	}
	dsn.Timeout, dsn.ReadTimeout, dsn.WriteTimeout = 5*time.Second, 60*time.Second, 60*time.Second
	common.UsingMySQL, common.UsingSQLite = true, false
	db, err := gorm.Open(mysql.Open(dsn.FormatDSN()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return out, errors.New("multiref_rc70_database_unavailable")
	}
	conn, err := db.DB()
	if err != nil {
		return out, err
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	model.DB = db.WithContext(ctx)
	model.ZTAPIReferralFinanceCapabilityCheck = service.ZTAPIReferralFinanceCapabilityReady
	model.ZTAPIReferralWorkerCapabilityCheck = service.ZTAPIReferralWorkerReady
	if err := os.Setenv("ZTAPI_REFERRAL_COST_ATTESTATION_FILE", o.attestation); err != nil {
		return out, err
	}
	var staged, sealed []byte
	fill := func(tx *gorm.DB) error {
		hash, keys, err := model.ZTAPIReferralCatalogIdentity(ctx, tx)
		if err != nil || !validSHA(hash, 64) || hash == old.CatalogSHA256 {
			return errors.New("multiref_rc70_prospective_identity_invalid")
		}
		gate, err := rc70ExtendedGate(ctx, tx, old.PriceGate, keys)
		if err != nil {
			return err
		}
		out.After, out.AfterKeys = hash, len(keys)
		transition, final := old, old
		final.CatalogSHA256, final.PriceGate = hash, gate
		transition.TransitionCatalogSHA256, transition.TransitionPriceGate = hash, &gate
		transition.TransitionExpiresAt = min(old.ExpiresAt, time.Now().Add(30*time.Minute).Unix())
		staged, err = encodeAttestation(transition)
		if err != nil {
			return err
		}
		sealed, err = encodeAttestation(final)
		return err
	}
	if o.action == "rc70-seal" {
		err := model.WithZTAPICatalogRecoveryLock(ctx, db, func(tx *gorm.DB) error {
			if err := fill(tx); err != nil {
				return err
			}
			current, currentInfo, err := readPrivateFile(o.attestation, maxAttestation)
			var dual model.ZTAPIReferralCostAttestation
			if err != nil || common.RejectDuplicateJsonObjectMembers(bytes.NewReader(current)) != nil || common.Unmarshal(current, &dual) != nil {
				return errors.New("multiref_rc70_transition_invalid")
			}
			// A recovery cannot invent a target. The staged proof must contain
			// precisely the baseline and target reviewed cost envelopes.
			if dual.CatalogSHA256 != out.Before || dual.TransitionCatalogSHA256 != out.After || dual.TransitionPriceGate == nil {
				return errors.New("multiref_rc70_transition_identity_changed")
			}
			var want model.ZTAPIReferralCostAttestation
			if common.Unmarshal(staged, &want) != nil {
				return errors.New("multiref_rc70_transition_invalid")
			}
			want.TransitionExpiresAt = dual.TransitionExpiresAt
			wantRaw, err := encodeAttestation(want)
			if err != nil || !bytes.Equal(wantRaw, current) {
				return errors.New("multiref_rc70_transition_changed")
			}
			if err := atomicReplaceChecked(o.attestation, currentInfo, current, sealed); err != nil {
				return err
			}
			return checkReady(ctx, tx)
		})
		return out, err
	}
	preview := o.action == "rc70-preview"
	checkBaseline := func(tx *gorm.DB) error {
		hash, keys, err := model.ZTAPIReferralCatalogIdentity(ctx, tx)
		current, currentInfo, fileErr := readPrivateFile(o.attestation, maxAttestation)
		if err != nil || hash != old.CatalogSHA256 || !slices.Equal(keys, old.PriceGate.RequiredKeys) || fileErr != nil || !os.SameFile(oldInfo, currentInfo) || !bytes.Equal(oldRaw, current) {
			return errors.New("multiref_rc70_baseline_changed")
		}
		return checkReady(ctx, tx)
	}
	var attempted bool
	checkAndStage := func(tx *gorm.DB) error {
		if err := fill(tx); err != nil {
			return err
		}
		if preview {
			return nil
		}
		attempted = true
		if err := atomicReplaceChecked(o.attestation, oldInfo, oldRaw, staged); err != nil {
			return err
		}
		return checkReady(ctx, tx)
	}
	out.Result, err = model.ApplyZTAPIRC70Catalog(ctx, o.operator, preview, checkBaseline, checkAndStage)
	if err != nil {
		if attempted {
			recoveryCtx, stop := context.WithTimeout(context.Background(), 15*time.Second)
			defer stop()
			if restoreErr := restoreBaselineAfterAmbiguousCommit(recoveryCtx, db, o.attestation, out.Before, old.PriceGate.RequiredKeys, oldRaw, staged, model.WithZTAPICatalogRecoveryLock, model.ZTAPIReferralCatalogIdentity); restoreErr != nil {
				return out, restoreErr
			}
		}
		return out, err
	}
	if preview {
		return out, checkBaseline(db)
	}
	err = model.WithZTAPICatalogRecoveryLock(ctx, db, func(tx *gorm.DB) error {
		hash, keys, err := model.ZTAPIReferralCatalogIdentity(ctx, tx)
		if err != nil || hash != out.After || len(keys) != out.AfterKeys {
			return errors.New("multiref_rc70_commit_seal_uncertain")
		}
		current, currentInfo, err := readPrivateFile(o.attestation, maxAttestation)
		if err != nil || !bytes.Equal(current, staged) {
			return errors.New("multiref_rc70_commit_seal_uncertain")
		}
		if err = checkReady(ctx, tx); err != nil {
			return err
		}
		return atomicReplaceChecked(o.attestation, currentInfo, current, sealed)
	})
	return out, err
}
