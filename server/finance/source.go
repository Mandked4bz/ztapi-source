// Copyright (C) 2026 QuantumNous. SPDX-License-Identifier: AGPL-3.0-or-later
package finance

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	mysqldriver "github.com/go-sql-driver/mysql"
	"gorm.io/gorm"
)

const (
	defaultSnapshotBatchSize = 10000
	defaultSnapshotTimeout   = 45 * time.Second
)

const xcloudPriceSourceColumns = "id,version,created_at,model_config_id,source_model,resource_type,price_policy,sale_multiplier," +
	"cash_margin_base_source_id,token_price_rules_json,media_price_contract_json,spend_tier,billing_dimensions,currency," +
	"input_per_million,output_per_million,cache_read_per_million,cache_write_per_million,cache_write5m_per_million,cache_write1h_per_million," +
	"image_unit_cost,audio_unit_cost,request_unit_cost,cny_per_usd,fx_mode,platform_cny_per_unit,upstream_cny_per_usd," +
	"quotation_effective_at,source_document_checksum,quotation_grade,quotation_cell,official_price_cell,quotation_model_code,operator_id"

func isFinanceReadPermissionError(err error) bool {
	var mysqlErr *mysqldriver.MySQLError
	return errors.As(err, &mysqlErr) && (mysqlErr.Number == 1142 || mysqlErr.Number == 1143)
}

type Source interface {
	Load(context.Context, time.Time) (Snapshot, error)
	Identity(context.Context, int) (User, error)
}

// ReferenceVerifier validates a single POST /facts reference via O(1) indexed
// read-only point queries instead of scanning the entire historical ledger.
type ReferenceVerifier interface {
	VerifyReference(ctx context.Context, in Submission, before, now time.Time) (bool, error)
}

type snapshotLoadJob struct {
	before  time.Time
	cancel  context.CancelFunc
	done    chan struct{}
	waiters int
	snap    Snapshot
	err     error
}

type Reader struct {
	SourceCommit string
	DB           *gorm.DB
	QuotaPerUnit int64
	BatchSize    int
	LoadTimeout  time.Duration
	mu           sync.Mutex
	cached       Snapshot
	cachedAt     time.Time
	before       time.Time
	inflight     *snapshotLoadJob
}

func (r *Reader) batchSize() int {
	if r.BatchSize > 0 {
		return r.BatchSize
	}
	return defaultSnapshotBatchSize
}

func (r *Reader) loadTimeout() time.Duration {
	if r.LoadTimeout > 0 {
		return r.LoadTimeout
	}
	return defaultSnapshotTimeout
}

func (r *Reader) Identity(ctx context.Context, id int) (User, error) {
	var u User
	e := r.DB.WithContext(ctx).Table("users").Select("id,username,role,status,deleted_at").Where("id = ? AND deleted_at IS NULL", id).Take(&u).Error
	return u, e
}

func cursorSliceID[T any](ctx context.Context, tx *gorm.DB, batchSize int, table, columns, idColumn, orderBy string, idOf func(T) int64, dest *[]T, where string, args ...any) error {
	if batchSize <= 0 {
		batchSize = defaultSnapshotBatchSize
	}
	*dest = nil
	var lastID int64
	hasCursor := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var page []T
		query := tx.WithContext(ctx).Table(table).Select(columns)
		if where != "" {
			query = query.Where(where, args...)
		}
		if hasCursor {
			query = query.Where(idColumn+" > ?", lastID)
		}
		if orderBy != "" {
			query = query.Order(orderBy)
		}
		if err := query.Limit(batchSize).Find(&page).Error; err != nil {
			return err
		}
		if len(page) == 0 {
			return nil
		}
		nextID := idOf(page[len(page)-1])
		if hasCursor && nextID <= lastID {
			return errors.New("non-monotonic finance cursor progression")
		}
		*dest = append(*dest, page...)
		if len(page) < batchSize {
			return nil
		}
		lastID = nextID
		hasCursor = true
	}
}

func cursorSlicePair[T any](ctx context.Context, tx *gorm.DB, batchSize int, table, columns, colA, colB, orderBy string, keyOf func(T) (int64, int64), dest *[]T, where string, args ...any) error {
	if batchSize <= 0 {
		batchSize = defaultSnapshotBatchSize
	}
	*dest = nil
	var lastA, lastB int64
	hasCursor := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var page []T
		query := tx.WithContext(ctx).Table(table).Select(columns)
		if where != "" {
			query = query.Where(where, args...)
		}
		if hasCursor {
			query = query.Where("("+colA+" > ? OR ("+colA+" = ? AND "+colB+" > ?))", lastA, lastA, lastB)
		}
		if orderBy != "" {
			query = query.Order(orderBy)
		}
		if err := query.Limit(batchSize).Find(&page).Error; err != nil {
			return err
		}
		if len(page) == 0 {
			return nil
		}
		nextA, nextB := keyOf(page[len(page)-1])
		if hasCursor && (nextA < lastA || (nextA == lastA && nextB <= lastB)) {
			return errors.New("non-monotonic finance composite cursor progression")
		}
		*dest = append(*dest, page...)
		if len(page) < batchSize {
			return nil
		}
		lastA, lastB = nextA, nextB
		hasCursor = true
	}
}

func (r *Reader) Load(ctx context.Context, before time.Time) (Snapshot, error) {
	for {
		if err := ctx.Err(); err != nil {
			return Snapshot{}, err
		}
		r.mu.Lock()
		if !r.cachedAt.IsZero() && time.Since(r.cachedAt) < 15*time.Second && r.before.Equal(before) {
			snap := r.cached
			r.mu.Unlock()
			return snap, nil
		}
		if r.inflight != nil {
			job := r.inflight
			if job.before.Equal(before) {
				job.waiters++
				r.mu.Unlock()
				return r.awaitLoadJob(ctx, job)
			}
			// Bound concurrent MySQL snapshot scans to a single async worker.
			done := job.done
			r.mu.Unlock()
			select {
			case <-done:
				continue
			case <-ctx.Done():
				return Snapshot{}, ctx.Err()
			}
		}
		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), r.loadTimeout())
		job := &snapshotLoadJob{
			before:  before,
			cancel:  cancel,
			done:    make(chan struct{}),
			waiters: 1,
		}
		r.inflight = job
		r.mu.Unlock()

		go func() {
			defer cancel()
			snap, err := r.loadSnapshot(loadCtx, before)
			r.mu.Lock()
			job.snap = snap
			job.err = err
			if err == nil {
				r.cached = snap
				r.cachedAt = time.Now()
				r.before = before
			}
			if r.inflight == job {
				r.inflight = nil
			}
			close(job.done)
			r.mu.Unlock()
		}()

		return r.awaitLoadJob(ctx, job)
	}
}

func (r *Reader) awaitLoadJob(ctx context.Context, job *snapshotLoadJob) (Snapshot, error) {
	select {
	case <-job.done:
		return job.snap, job.err
	case <-ctx.Done():
		r.mu.Lock()
		job.waiters--
		lastWaiter := job.waiters <= 0
		r.mu.Unlock()
		if lastWaiter {
			job.cancel()
			<-job.done
		}
		return Snapshot{}, ctx.Err()
	}
}

func (r *Reader) loadSnapshot(ctx context.Context, before time.Time) (Snapshot, error) {
	batch := r.batchSize()
	s := Snapshot{AsOf: before, QuotaPerUnit: r.QuotaPerUnit, SourceCommit: r.SourceCommit}
	err := r.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if e := cursorSliceID(ctx, tx, batch, "users", "id,username,role,deleted_at", "id", "id ASC",
			func(row User) int64 { return int64(row.ID) }, &s.Users, ""); e != nil {
			return e
		}
		if e := cursorSliceID(ctx, tx, batch, "balance_ledgers", "id,user_id,delta,balance_before,balance_after,source_type,request_id,idempotency_key,created_at", "id", "id ASC",
			func(row Ledger) int64 { return int64(row.ID) }, &s.Ledgers, "created_at < ?", before); e != nil {
			return e
		}
		settlementColumns := "s.id,s.user_id,s.request_id,s.operation_id,s.status,s.public_model,s.price_snapshot_json,s.charge_dimensions_json,s.missing_dimensions_json,s.reserved_quota,s.charged_quota,s.final_attempt,s.created_at,COALESCE(o.created_at,0) AS completed_at"
		// Historical databases can still be reported without inventing native
		// usage; per-image settlements lacking it remain explicitly unknown.
		if tx.Table("ztapi_request_settlements").Migrator().HasColumn(&Settlement{}, "usage_json") {
			settlementColumns += ",s.usage_json"
		}
		if e := cursorSlicePair(ctx, tx, batch, "ztapi_request_settlements s LEFT JOIN ztapi_settlement_log_outboxes o ON o.operation_id = s.operation_id", settlementColumns, "s.id", "COALESCE(o.created_at,0)", "s.id ASC, COALESCE(o.created_at,0) ASC",
			func(row Settlement) (int64, int64) { return int64(row.ID), row.CompletedAt }, &s.Settlements, "s.created_at < ?", before); e != nil {
			return e
		}
		if e := cursorSlicePair(ctx, tx, batch, "ztapi_request_attempts", "settlement_id,attempt,channel_id,created_at", "settlement_id", "attempt", "settlement_id ASC, attempt ASC",
			func(row Attempt) (int64, int64) { return int64(row.SettlementID), int64(row.Attempt) }, &s.Attempts, "created_at < ?", before); e != nil {
			return e
		}
		if e := cursorSliceID(ctx, tx, batch, "top_ups t JOIN usdt_top_up_orders u ON u.top_up_id = t.id", "t.id,t.user_id,t.trade_no,t.status,u.credit_units,u.pay_amount_micros,t.complete_time", "t.id", "t.id ASC",
			func(row Payment) int64 { return int64(row.ID) }, &s.Payments, "t.status = ? AND u.status = ? AND t.complete_time < ?", "success", "settled", before.Unix()); e != nil {
			return e
		}
		if tx.Migrator().HasTable(&model.CNYTopUpOrder{}) {
			bonusColumn := "bonus_quota"
			if !tx.Migrator().HasColumn(&model.CNYTopUpOrder{}, "bonus_quota") {
				bonusColumn = "0 AS bonus_quota"
			}
			columns := "id,order_no,user_id,method,pay_fen,quota," + bonusColumn + ",cny_per_unit,state,created_at,paid_at,refund_held_at,provider_trade_no"
			if e := cursorSliceID(ctx, tx, batch, "cny_top_up_orders", columns, "id", "id ASC",
				func(row model.CNYTopUpOrder) int64 { return row.ID }, &s.CNYOrders, "paid_at > 0 AND paid_at < ?", before.Unix()); e != nil {
				// Old read-only grants must remain fail-closed at the ledger
				// classification layer, not silently report invented revenue.
				if !isFinanceReadPermissionError(e) {
					return e
				}
				s.CNYOrders = nil
			}
		}
		if e := cursorSliceID(ctx, tx, batch, "channels", "id,name,base_url", "id", "id ASC",
			func(row Channel) int64 { return int64(row.ID) }, &s.Channels, ""); e != nil {
			return e
		}
		if tx.Migrator().HasTable("ztapi_model_price_sources") {
			if e := cursorSliceID(ctx, tx, batch, "ztapi_model_price_sources", xcloudPriceSourceColumns, "id", "id ASC",
				func(row model.ZTAPIModelPriceSource) int64 { return row.ID }, &s.XcloudPriceSources,
				"price_policy IN ? AND created_at < ?", []string{string(model.ZTAPIPricePolicyXcloud20261114), string(model.ZTAPIPricePolicyXcloud20261128), string(model.ZTAPIPricePolicyTokenQuotaGuardV1), string(model.ZTAPIPricePolicyYunxinBTier20261210), string(model.ZTAPIPricePolicyReduction20261107), string(model.ZTAPIPricePolicyReferralFloor20261107)}, before.Unix()); e != nil {
				// An older column grant must not take the existing report offline.
				if !isFinanceReadPermissionError(e) {
					return e
				}
				s.XcloudPriceSources = nil
			}
		}
		if e := cursorSliceID(ctx, tx, batch, "ztapi_model_verifications", "id,channel_id,model_config_id,verified_at", "id", "id ASC",
			func(row Verification) int64 { return row.ID }, &s.Verifications, "verified_at < ?", before.Unix()); e != nil {
			return e
		}
		if e := cursorSlicePair(ctx, tx, batch, "ztapi_supplier_refund_charges c LEFT JOIN ztapi_settlement_log_outboxes o ON o.operation_id=c.billing_operation_id", "c.id,c.request_id,c.user_id,c.original_ledger_id,c.charged_quota,c.billing_proof_id,c.channel_id,COALESCE(o.created_at,0) AS posted_at", "c.id", "COALESCE(o.created_at,0)", "c.id ASC, COALESCE(o.created_at,0) ASC",
			func(row Charge) (int64, int64) { return int64(row.ID), row.PostedAt }, &s.Charges, "c.created_at < ?", before); e != nil {
			return e
		}
		return cursorSlicePair(ctx, tx, batch, "ztapi_supplier_refunds", "ledger_id,charge_id,refunded_quota", "ledger_id", "charge_id", "ledger_id ASC, charge_id ASC",
			func(row Refund) (int64, int64) { return int64(row.LedgerID), int64(row.ChargeID) }, &s.Refunds, "status IN ? AND ledger_id > 0", []string{"applied", "completed"})
	}, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return Snapshot{}, err
	}
	s.Referral = r.loadReferrals(ctx, before)
	return s, nil
}

func (r *Reader) VerifyReference(ctx context.Context, in Submission, before, now time.Time) (bool, error) {
	var valid bool
	err := r.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		switch in.Kind {
		case "direct_cost":
			c := in.DirectCost
			if c == nil || c.OccurredAt.IsZero() {
				return nil
			}
			if c.Diagnostic != nil {
				var channels []Channel
				if err := tx.Table("channels").Select("id,name,base_url").Where("id = ?", c.ChannelID).Limit(2).Find(&channels).Error; err != nil {
					return err
				}
				valid = directDiagnosticApproved(Snapshot{Channels: channels}, c, getDirectDiagnosticApproval())
				return nil
			}
			var verifications []Verification
			if err := tx.Table("ztapi_model_verifications").Select("id,channel_id,model_config_id,verified_at").
				Where("id = ? AND channel_id = ? AND verified_at < ?", c.VerificationID, c.ChannelID, before.Unix()).
				Limit(2).Find(&verifications).Error; err != nil {
				return err
			}
			valid = directVerificationMatches(Snapshot{Verifications: verifications}, c)
			return nil
		case "test_cost":
			c := in.TestCost
			if c == nil {
				return nil
			}
			if c.VerificationID != 0 {
				var verifications []Verification
				if err := tx.Table("ztapi_model_verifications").Select("id,channel_id,model_config_id,verified_at").
					Where("id = ? AND verified_at < ?", c.VerificationID, before.Unix()).
					Limit(2).Find(&verifications).Error; err != nil {
					return err
				}
				_, valid = testCostVerification(Snapshot{Verifications: verifications}, c, now)
				return nil
			}
			var settlements []Settlement
			if err := tx.Table("ztapi_request_settlements").Select("id,user_id,request_id,created_at").
				Where("request_id = ? AND created_at < ?", c.RequestID, before).
				Limit(3).Find(&settlements).Error; err != nil {
				return err
			}
			matches := 0
			for _, settlement := range settlements {
				if c.Purpose == customerServicePurpose {
					var users []User
					if err := tx.Table("users").Select("id,username,role,deleted_at").
						Where("id = ?", settlement.UserID).Limit(2).Find(&users).Error; err != nil {
						return err
					}
					owner := false
					for _, u := range users {
						if u.ID == settlement.UserID && u.DeletedAt == nil &&
							(u.Role == common.RoleAdminUser || u.Role == common.RoleRootUser) {
							owner = true
							break
						}
					}
					if !owner {
						valid = false
						return nil
					}
				}
				var attempts []Attempt
				if err := tx.Table("ztapi_request_attempts").Select("settlement_id,attempt,channel_id,created_at").
					Where("settlement_id = ? AND attempt = ? AND channel_id = ? AND created_at < ?", settlement.ID, c.Attempt, c.ChannelID, before).
					Limit(2).Find(&attempts).Error; err != nil {
					return err
				}
				for _, attempt := range attempts {
					if !attempt.CreatedAt.IsZero() {
						matches++
					}
				}
			}
			valid = matches == 1
			return nil
		case "cost":
			if in.Cost == nil {
				return nil
			}
			var channels []Channel
			if err := tx.Table("channels").Select("id").Where("id = ?", in.Cost.ChannelID).Limit(1).Find(&channels).Error; err != nil {
				return err
			}
			if len(channels) > 0 {
				valid = true
				return nil
			}
			var attempts []Attempt
			if err := tx.Table("ztapi_request_attempts").Select("settlement_id,attempt,channel_id,created_at").
				Where("channel_id = ? AND created_at < ?", in.Cost.ChannelID, before).Limit(1).Find(&attempts).Error; err != nil {
				return err
			}
			valid = len(attempts) > 0
			return nil
		case "funding":
			if in.Funding == nil {
				return nil
			}
			if strings.HasPrefix(in.Ref, "ledger:") {
				rawID := strings.TrimPrefix(in.Ref, "ledger:")
				targetID, err := strconv.Atoi(rawID)
				if err != nil || strconv.Itoa(targetID) != rawID {
					return nil
				}
				var ledgers []Ledger
				if err := tx.Table("balance_ledgers").
					Select("id,user_id,delta,balance_before,balance_after,source_type,request_id,idempotency_key,created_at").
					Where("id = ? AND created_at < ?", targetID, before).Limit(2).Find(&ledgers).Error; err != nil {
					return err
				}
				if len(ledgers) != 1 || ledgers[0].SourceType != "admin_adjustment" {
					return nil
				}
				q := ledgers[0].Delta
				if q > 0 && in.Funding.Kind == "correction" || q < 0 && in.Funding.Kind != "correction" || q == 0 {
					return nil
				}
				valid = in.Funding.Kind != "cash" || in.Funding.ReceivedAt <= ledgers[0].CreatedAt.Unix()
				return nil
			}
			if strings.HasPrefix(in.Ref, "opening:") {
				rawUID := strings.TrimPrefix(in.Ref, "opening:")
				targetUserID, err := strconv.Atoi(rawUID)
				if err != nil || strconv.Itoa(targetUserID) != rawUID {
					return nil
				}
				var ledgers []Ledger
				if err := tx.Table("balance_ledgers").
					Select("id,user_id,delta,balance_before,balance_after,source_type,request_id,idempotency_key,created_at").
					Where("user_id = ? AND created_at < ?", targetUserID, before).Order("id ASC").Limit(1).Find(&ledgers).Error; err != nil {
					return err
				}
				if len(ledgers) == 0 {
					return nil
				}
				q := ledgers[0].BalanceBefore
				if q > 0 && in.Funding.Kind == "correction" || q < 0 && in.Funding.Kind != "correction" || q == 0 {
					return nil
				}
				valid = in.Funding.Kind != "cash" || in.Funding.ReceivedAt <= ledgers[0].CreatedAt.Unix()
				return nil
			}
		}
		return nil
	}, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return false, err
	}
	return valid, nil
}
