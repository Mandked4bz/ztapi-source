// Copyright (C) 2026 QuantumNous. SPDX-License-Identifier: AGPL-3.0-or-later
package finance

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/model"
	mysqldriver "github.com/go-sql-driver/mysql"
	"gorm.io/gorm"
)

const (
	snapshotPageSize = 50000
	snapshotMaxRows  = 2000000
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
type Reader struct {
	SourceCommit string
	DB           *gorm.DB
	QuotaPerUnit int64
	mu           sync.Mutex
	cached       Snapshot
	cachedAt     time.Time
	before       time.Time
}

func (r *Reader) Identity(ctx context.Context, id int) (User, error) {
	var u User
	e := r.DB.WithContext(ctx).Table("users").Select("id,username,role,status,deleted_at").Where("id = ? AND deleted_at IS NULL", id).Take(&u).Error
	return u, e
}
func boundedSliceWithLimits[T any](tx *gorm.DB, pageSize, maxRows int, table, columns, orderBy string, dest *[]T, where string, args ...any) error {
	*dest = nil
	for offset := 0; ; offset += pageSize {
		remaining := maxRows - len(*dest)
		fetchLimit := pageSize
		if remaining <= fetchLimit {
			fetchLimit = remaining + 1
		}
		var page []T
		query := tx.Table(table).Select(columns)
		if where != "" {
			query = query.Where(where, args...)
		}
		if orderBy != "" {
			query = query.Order(orderBy)
		}
		if err := query.Limit(fetchLimit).Offset(offset).Find(&page).Error; err != nil {
			return err
		}
		if len(*dest)+len(page) > maxRows {
			return errors.New("finance snapshot limit exceeded")
		}
		*dest = append(*dest, page...)
		if len(page) < fetchLimit {
			return nil
		}
	}
}

func boundedSlice[T any](tx *gorm.DB, table, columns, orderBy string, dest *[]T, where string, args ...any) error {
	return boundedSliceWithLimits(tx, snapshotPageSize, snapshotMaxRows, table, columns, orderBy, dest, where, args...)
}

func (r *Reader) Load(ctx context.Context, before time.Time) (Snapshot, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.cachedAt.IsZero() && time.Since(r.cachedAt) < 15*time.Second && r.before.Equal(before) {
		return r.cached, nil
	}
	s := Snapshot{AsOf: before, QuotaPerUnit: r.QuotaPerUnit, SourceCommit: r.SourceCommit}
	err := r.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if e := boundedSlice(tx, "users", "id,username,role,deleted_at", "id ASC", &s.Users, ""); e != nil {
			return e
		}
		if e := boundedSlice(tx, "balance_ledgers", "id,user_id,delta,balance_before,balance_after,source_type,request_id,idempotency_key,created_at", "id ASC", &s.Ledgers, "created_at < ?", before); e != nil {
			return e
		}
		settlementColumns := "s.id,s.user_id,s.request_id,s.operation_id,s.status,s.public_model,s.price_snapshot_json,s.charge_dimensions_json,s.missing_dimensions_json,s.reserved_quota,s.charged_quota,s.final_attempt,s.created_at,COALESCE(o.created_at,0) AS completed_at"
		// Historical databases can still be reported without inventing native
		// usage; per-image settlements lacking it remain explicitly unknown.
		if tx.Table("ztapi_request_settlements").Migrator().HasColumn(&Settlement{}, "usage_json") {
			settlementColumns += ",s.usage_json"
		}
		if e := boundedSlice(tx, "ztapi_request_settlements s LEFT JOIN ztapi_settlement_log_outboxes o ON o.operation_id = s.operation_id", settlementColumns, "s.id ASC, o.created_at ASC", &s.Settlements, "s.created_at < ?", before); e != nil {
			return e
		}
		if e := boundedSlice(tx, "ztapi_request_attempts", "settlement_id,attempt,channel_id,created_at", "settlement_id ASC, attempt ASC", &s.Attempts, "created_at < ?", before); e != nil {
			return e
		}
		if e := boundedSlice(tx, "top_ups t JOIN usdt_top_up_orders u ON u.top_up_id = t.id", "t.id,t.user_id,t.trade_no,t.status,u.credit_units,u.pay_amount_micros,t.complete_time", "t.id ASC", &s.Payments, "t.status = ? AND u.status = ? AND t.complete_time < ?", "success", "settled", before.Unix()); e != nil {
			return e
		}
		if tx.Migrator().HasTable(&model.CNYTopUpOrder{}) {
			bonusColumn := "bonus_quota"
			if !tx.Migrator().HasColumn(&model.CNYTopUpOrder{}, "bonus_quota") {
				bonusColumn = "0 AS bonus_quota"
			}
			columns := "id,order_no,user_id,method,pay_fen,quota," + bonusColumn + ",cny_per_unit,state,created_at,paid_at,refund_held_at,provider_trade_no"
			if e := boundedSlice(tx, "cny_top_up_orders", columns, "id ASC", &s.CNYOrders, "paid_at > 0 AND paid_at < ?", before.Unix()); e != nil {
				// Old read-only grants must remain fail-closed at the ledger
				// classification layer, not silently report invented revenue.
				if !isFinanceReadPermissionError(e) {
					return e
				}
				s.CNYOrders = nil
			}
		}
		if e := boundedSlice(tx, "channels", "id,name,base_url", "id ASC", &s.Channels, ""); e != nil {
			return e
		}
		if tx.Migrator().HasTable("ztapi_model_price_sources") {
			if e := boundedSlice(tx, "ztapi_model_price_sources", xcloudPriceSourceColumns, "id ASC", &s.XcloudPriceSources,
				"price_policy IN ? AND created_at < ?", []string{string(model.ZTAPIPricePolicyXcloud20261114), string(model.ZTAPIPricePolicyXcloud20261128), string(model.ZTAPIPricePolicyTokenQuotaGuardV1), string(model.ZTAPIPricePolicyYunxinBTier20261210), string(model.ZTAPIPricePolicyReduction20261107), string(model.ZTAPIPricePolicyReferralFloor20261107)}, before.Unix()); e != nil {
				// An older column grant must not take the existing report offline.
				if !isFinanceReadPermissionError(e) {
					return e
				}
				s.XcloudPriceSources = nil
			}
		}
		if e := boundedSlice(tx, "ztapi_model_verifications", "id,channel_id,model_config_id,verified_at", "id ASC", &s.Verifications, "verified_at < ?", before.Unix()); e != nil {
			return e
		}
		if e := boundedSlice(tx, "ztapi_supplier_refund_charges c LEFT JOIN ztapi_settlement_log_outboxes o ON o.operation_id=c.billing_operation_id", "c.id,c.request_id,c.user_id,c.original_ledger_id,c.charged_quota,c.billing_proof_id,c.channel_id,COALESCE(o.created_at,0) AS posted_at", "c.id ASC", &s.Charges, "c.created_at < ?", before); e != nil {
			return e
		}
		return boundedSlice(tx, "ztapi_supplier_refunds", "ledger_id,charge_id,refunded_quota", "ledger_id ASC, charge_id ASC", &s.Refunds, "status IN ? AND ledger_id > 0", []string{"applied", "completed"})
	}, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return Snapshot{}, err
	}
	s.Referral = r.loadReferrals(ctx, before)
	r.cached = s
	r.cachedAt = time.Now()
	r.before = before
	return s, nil
}
