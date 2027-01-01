package operating

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const reportRowLimit = 5_000_000
const reportPageSize = 5_000
const XcloudRateOption = "ZTAPIOperatingXcloudCashFactor"

type reqKey struct {
	user int
	id   string
}

func load[T any](q *gorm.DB, out *[]T) error {
	if err := q.Limit(reportRowLimit + 1).Find(out).Error; err != nil {
		return err
	}
	if len(*out) > reportRowLimit {
		return ErrCoverageLimit
	}
	return nil
}

type ledgerEntry struct {
	model.BalanceLedger
	SettlementID         uint
	SettlementRequestID  string
	PublicModel          string
	SettlementStatus     string
	ChargedQuota         int64
	PriceSnapshotJSON    string
	ChargeDimensionsJSON string
	UsageJSON            string
	ChannelID            int
	DeliveredAt          int64
	SampleCashMicroU     *int64
}

// Follow the ledger primary key under a single snapshot. The joins are
// single-row lookups on the request, final attempt, outbox and sample indexes.
func replayPages[T any](size, limit int, next func(after, size int) ([]T, error), id func(T) int, use func(T) error) error {
	after, count := 0, 0
	for {
		sizeNow := min(size, limit-count+1)
		rows, err := next(after, sizeNow)
		if err != nil {
			return err
		}
		if len(rows) > limit-count {
			return ErrCoverageLimit
		}
		for _, row := range rows {
			k := id(row)
			if k <= after {
				return errors.New("operating replay key out of order")
			}
			after = k
			if err := use(row); err != nil {
				return err
			}
		}
		count += len(rows)
		if len(rows) < sizeNow {
			return nil
		}
	}
}

func ReadReport(ctx context.Context, db *gorm.DB, w Window) (Report, error) {
	if db == nil || common.QuotaPerUnit != 500000 {
		return Report{}, errors.New("operating report is unavailable")
	}
	t := &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead}
	if db.Dialector.Name() == "sqlite" {
		t.Isolation = sql.LevelSerializable
	}
	var r Report
	projection, projectionErr := fromSupplierFile(w.cutoff)
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		b := newBook(w)
		if err := b.read(tx); err != nil {
			return err
		}
		if projectionErr != nil {
			b.report.Coverage.CostBasis = "supplier_projection_invalid"
		}
		b.supplierEvidence(projection)
		snapshot, _, err := ReadManualSupplierSnapshot(tx)
		if err != nil {
			return err
		}
		b.manualSupplierEvidence(snapshot)
		if snapshot == nil {
			b.report.ManualSupplierDraft = manualSupplierDraftFromEnv(w.cutoff)
		}
		r = b.finish()
		if tx.Migrator().HasTable(&model.NanoReceipt{}) {
			r.NanoLosses, err = readNanoLosses(tx, w)
			if err != nil {
				return err
			}
		}
		return nil
	}, t)
	return r, err
}

func (b *book) read(tx *gorm.DB) error {
	var users []model.User
	var priceSources []model.ZTAPIModelPriceSource
	var channels []model.Channel
	var deposits []model.USDTTopUpOrder
	var cnyDeposits []model.CNYTopUpOrder
	var cashier []model.AdminAdjustmentFunding
	var tags []model.AdminFundingTag
	for _, read := range []func() error{
		func() error {
			return load(tx.Model(&model.User{}).Unscoped().Select("id", "username", "role", "quota"), &users)
		},
		func() error {
			return load(tx.Select("id", "version", "model_config_id", "source_model", "spend_tier", "currency", "price_policy", "input_per_million", "output_per_million", "cache_read_per_million",
				"cache_write_per_million", "cache_write5m_per_million", "cache_write1h_per_million", "platform_cny_per_unit", "cny_per_usd",
				"token_price_rules_json", "media_price_contract_json"), &priceSources)
		},
		func() error { return load(tx.Select("id", "base_url"), &channels) },
		func() error {
			return load(tx.Table("usdt_top_up_orders AS u").Select("u.id, u.user_id, u.trade_no, u.credit_units, u.pay_amount_micros, u.settled_at").
				Joins("JOIN top_ups AS t ON t.id = u.top_up_id AND t.user_id = u.user_id AND t.trade_no = u.trade_no").
				Where("u.status = ? AND t.status = ? AND u.settled_at <= ?", model.USDTTopUpStatusSettled, common.TopUpStatusSuccess, b.window.cutoff.Unix()), &deposits)
		},
		func() error {
			return load(tx.Select("order_no", "user_id", "pay_fen", "quota", "bonus_quota", "cny_per_unit", "paid_at", "refund_held_at").
				Where("state IN ? AND paid_at > 0 AND paid_at <= ? AND created_at <= ?",
					[]string{model.CNYTopUpPaid, model.CNYTopUpRefundHold, model.CNYTopUpRefunded}, b.window.cutoff.Unix(), b.window.cutoff.Unix()), &cnyDeposits)
		},
		func() error { return load(tx.Select("ledger_id", "funding_class"), &cashier) },
		func() error { return load(tx.Select("user_id", "funding_tag"), &tags) },
	} {
		if err := read(); err != nil {
			return err
		}
	}
	fx, err := model.CurrentZTAPIFXPolicy(tx)
	if err == nil && fx != nil {
		if rate := parsePositive(fx.PlatformCNYPerUSDT); rate.IsPositive() {
			b.report.Totals.CNYPerU = &rate
		}
	} else if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	var option model.Option
	if err := tx.Take(&option, &model.Option{Key: XcloudRateOption}).Error; err == nil {
		if rate := CashFactor(option.Value); rate != nil {
			b.report.Coverage.XcloudCashFactor = rate
		}
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	owner := make(map[int]model.User, len(users))
	explicit := make(map[int]model.FundingClass, len(tags))
	funding := make(map[int]model.FundingClass, len(users))
	for _, t := range tags {
		explicit[t.UserID] = t.FundingTag
	}
	byOperator := make(map[int][]model.BalanceLedger)
	acceptance := make(map[int]string)
	if err := replayPages(reportPageSize, reportRowLimit, func(after, size int) ([]model.BalanceLedger, error) {
		var batch []model.BalanceLedger
		err := tx.Select("id", "user_id", "delta", "request_id", "idempotency_key", "created_at", "reason", "source_type").
			Where("source_type = ? AND created_at <= ? AND id > ?", model.BalanceLedgerSourceAdmin, b.window.cutoff.UTC(), after).
			Order("id ASC").Limit(size).Find(&batch).Error
		return batch, err
	}, func(l model.BalanceLedger) int { return l.ID }, func(l model.BalanceLedger) error {
		byOperator[l.UserID] = append(byOperator[l.UserID], l)
		if model.IsAdminFundingAcceptanceLedger(l) {
			acceptance[l.UserID] = l.Reason
		}
		return nil
	}); err != nil {
		return err
	}
	class := make(map[int]model.FundingClass, len(cashier))
	for _, c := range cashier {
		if c.FundingClass.Valid() {
			class[c.LedgerID] = c.FundingClass
		}
	}
	for _, u := range users {
		owner[u.Id] = u
		funding[u.Id] = model.ResolveAdminFundingTag(u.Id, u.FundingIdentityUsername(), acceptance[u.Id], u.Role, explicit[u.Id])
		ids, err := model.VerifiedLegacyAdminOfflineLedgerIDs(u.Id, u.FundingIdentityUsername(), byOperator[u.Id])
		if err != nil {
			return err
		}
		for _, id := range ids {
			class[id] = model.FundingOfflinePaid
		}
	}
	paid := make(map[reqKey]model.USDTTopUpOrder, len(deposits))
	for _, d := range deposits {
		paid[reqKey{d.UserID, d.TradeNo}] = d
	}
	cnyPaid := make(map[reqKey]model.CNYTopUpOrder, len(cnyDeposits))
	for _, d := range cnyDeposits {
		cnyPaid[reqKey{d.UserID, d.OrderNo}] = d
	}
	providers := make(map[int]string, len(channels))
	prices := make(map[int64]*model.ZTAPIModelPriceSource, len(priceSources))
	for _, c := range channels {
		providers[c.Id] = operatingSupplier(c.GetBaseURL())
	}
	for i := range priceSources {
		p := &priceSources[i]
		prices[p.ID] = p
	}
	pools := make(map[int]*wallet, len(users))
	holds := make(map[reqKey]allocated)
	finalized := make(map[uint]struct{})
	funded := make(map[reqKey]bool)
	cnyFunded := make(map[reqKey]decimal.Decimal)
	cnyReversed := make(map[reqKey]int64)
	cnyBonusFunded := make(map[reqKey]bool)
	cnyBonusReversed := make(map[reqKey]bool)
	c := &b.report.Coverage
	uncertain := func(amount decimal.Decimal) { c.UnrecognizedPaidBasis = c.UnrecognizedPaidBasis.Add(amount) }
	hasUsageJSON := tx.Table("ztapi_request_settlements").Migrator().HasColumn(&model.ZTAPIRequestSettlement{}, "usage_json")
	usageProjection := "'' AS usage_json"
	if hasUsageJSON {
		usageProjection = "COALESCE(CASE WHEN l.source_type = 'usage_settlement' AND (s.usage_json LIKE '%unsolicited_upstream_web_search%' OR s.usage_json LIKE '%yunxin_included_write%') THEN s.usage_json END,'') AS usage_json"
	}
	if err := replayPages(reportPageSize, reportRowLimit, func(after, size int) ([]ledgerEntry, error) {
		var batch []ledgerEntry
		err := tx.Table("balance_ledgers AS l").Select(`
			l.id,l.user_id,l.delta,l.balance_before,l.balance_after,l.source_type,l.request_id,l.idempotency_key,l.created_at,
			COALESCE(s.id,0) AS settlement_id,COALESCE(s.request_id,'') AS settlement_request_id,COALESCE(s.public_model,'') AS public_model,
			COALESCE(s.status,'') AS settlement_status,COALESCE(s.charged_quota,0) AS charged_quota,
			COALESCE(CASE WHEN l.source_type = ? THEN s.price_snapshot_json END,'') AS price_snapshot_json,
			COALESCE(CASE WHEN l.source_type = ? THEN s.charge_dimensions_json END,'') AS charge_dimensions_json,
			`+usageProjection+`,
			COALESCE(a.channel_id,0) AS channel_id,COALESCE(o.delivered_at,0) AS delivered_at,x.cash_micro_u AS sample_cash_micro_u`,
			model.BalanceLedgerSourceUsageSettlement, model.BalanceLedgerSourceUsageSettlement).
			Joins("LEFT JOIN ztapi_request_settlements s ON s.request_id = l.request_id AND s.user_id = l.user_id AND s.created_at <= ? AND l.source_type IN ?", b.window.cutoff.UTC(),
				[]string{model.BalanceLedgerSourceUsageReservation, model.BalanceLedgerSourceUsageSettlement}).
			Joins("LEFT JOIN ztapi_request_attempts a ON a.settlement_id = s.id AND a.attempt = s.final_attempt AND l.source_type = ?", model.BalanceLedgerSourceUsageSettlement).
			Joins("LEFT JOIN ztapi_settlement_log_outboxes o ON o.operation_id = s.operation_id AND o.delivered_at > 0 AND l.source_type = ?", model.BalanceLedgerSourceUsageSettlement).
			Joins("LEFT JOIN ztapi_xcloud_sample_requests x ON x.settlement_id = s.id AND x.channel_id = COALESCE(a.channel_id,0) AND x.status = 'pass' AND x.bill_count > 0 AND x.cash_micro_u >= 0").
			Where("l.id > ? AND l.created_at <= ?", after, b.window.cutoff.UTC()).Order("l.id ASC").Limit(size).Find(&batch).Error
		return batch, err
	}, func(l ledgerEntry) int { return l.ID }, func(l ledgerEntry) error {
		if _, ok := owner[l.UserID]; !ok {
			return nil
		}
		w := pools[l.UserID]
		if w == nil {
			w = &wallet{balance: l.BalanceBefore}
			pools[l.UserID] = w
		}
		if w.balance != l.BalanceBefore {
			c.LedgerDiscontinuities++
			if w.balance > l.BalanceBefore {
				uncertain(w.take(w.balance - l.BalanceBefore).paid)
			}
			w.balance = l.BalanceBefore
		}
		key := reqKey{l.UserID, l.RequestID}
		located := l.SettlementID != 0 && l.RequestID == l.SettlementRequestID
		isInternal := funding[l.UserID] == model.FundingInternalTest
		switch {
		case l.SourceType == model.BalanceLedgerSourceUSDTTopUp && l.Delta > 0:
			d, ok := paid[key]
			if !ok || funded[key] || d.SettledAt == nil || d.CreditUnits <= 0 ||
				d.CreditUnits != l.Delta/500000 || l.Delta%500000 != 0 || d.PayAmountMicros <= 0 {
				w.restore(allocated{quota: l.Delta})
				break
			}
			funded[key] = true
			u := decimal.NewFromInt(d.PayAmountMicros).Shift(-6)
			if !isInternal {
				b.receipt(time.Unix(*d.SettledAt, 0), u, false)
			} else {
				u = decimal.Zero
			}
			uncertain(w.credit(l.Delta, u, false))
		case l.SourceType == model.CNYCreditSource && l.Delta > 0:
			d, ok := cnyPaid[key]
			rate := parsePositive(d.CNYPerUnit)
			if !ok || cnyFunded[key].IsPositive() || !rate.IsPositive() || d.PayFen <= 0 ||
				d.Quota != l.Delta || d.PaidAt != l.CreatedAt.Unix() {
				w.credit(l.Delta, decimal.Zero, false)
				break
			}
			u := decimal.NewFromInt(d.PayFen).Shift(-2).DivRound(rate, 18)
			cnyFunded[key] = u
			if !isInternal {
				b.receipt(time.Unix(d.PaidAt, 0), u, false)
				uncertain(w.restore(allocated{quota: l.Delta, paid: u, cny: u}))
			} else {
				w.credit(l.Delta, decimal.Zero, false)
			}
		case l.SourceType == model.CNYBonusSource && l.Delta > 0:
			d, ok := cnyPaid[key]
			if !ok || !cnyFunded[key].IsPositive() || cnyBonusFunded[key] ||
				d.BonusQuota != l.Delta || d.BonusQuota != d.Quota/model.CNYTopUpBonusDivisor ||
				d.PaidAt != l.CreatedAt.Unix() || l.IdempotencyKey != model.CNYBonusSource+":"+d.OrderNo {
				w.credit(l.Delta, decimal.Zero, false)
				b.report.Coverage.LedgerDiscontinuities++
				break
			}
			cnyBonusFunded[key] = true
			w.credit(l.Delta, decimal.Zero, true)
		case l.SourceType == model.CNYRefundSource && l.Delta < 0:
			d, ok := cnyPaid[key]
			if !ok || !cnyFunded[key].IsPositive() || d.RefundHeldAt != l.CreatedAt.Unix() ||
				-l.Delta > d.Quota-cnyReversed[key] {
				uncertain(w.take(-l.Delta).paid)
				break
			}
			previous := cnyReversed[key]
			cnyReversed[key] += -l.Delta
			cashFor := func(q int64) decimal.Decimal {
				return cnyFunded[key].Mul(decimal.NewFromInt(q)).DivRound(decimal.NewFromInt(d.Quota), 18)
			}
			u := cashFor(cnyReversed[key]).Sub(cashFor(previous))
			if !isInternal {
				b.receipt(l.CreatedAt, u.Neg(), false)
				uncertain(w.reverseCNY(-l.Delta, u))
			} else {
				w.take(-l.Delta)
			}
		case l.SourceType == model.CNYBonusRefundSource && l.Delta < 0:
			d, ok := cnyPaid[key]
			if !ok || !cnyBonusFunded[key] || cnyBonusReversed[key] || cnyReversed[key] != d.Quota ||
				d.BonusQuota != -l.Delta || d.RefundHeldAt != l.CreatedAt.Unix() ||
				l.IdempotencyKey != model.CNYBonusRefundSource+":"+d.OrderNo {
				uncertain(w.take(-l.Delta).paid)
				b.report.Coverage.LedgerDiscontinuities++
				break
			}
			cnyBonusReversed[key] = true
			uncertain(w.reverseGift(-l.Delta))
		case l.SourceType == model.BalanceLedgerSourceAdmin && class[l.ID] == model.FundingOfflinePaid && !isInternal:
			u := toU(decimal.NewFromInt(l.Delta))
			b.receipt(l.CreatedAt, u, true)
			if l.Delta > 0 {
				uncertain(w.restore(allocated{quota: l.Delta, paid: u, offline: u}))
			} else {
				reverse := decimal.Min(w.offline, u.Abs())
				w.offline = w.offline.Sub(reverse)
				w.paid = w.paid.Sub(reverse)
				w.balance += l.Delta
				uncertain(u.Abs().Sub(reverse))
			}
		case l.SourceType == model.BalanceLedgerSourceUsageReservation && l.Delta < 0 && located:
			holds[key] = holds[key].add(w.take(-l.Delta))
		case l.SourceType == model.BalanceLedgerSourceUsageSettlement && located:
			retry := strings.HasPrefix(l.IdempotencyKey, "attempt-billing:")
			if retry && l.Delta < 0 {
				b.usage(costEvent{model: l.PublicModel, posted: l.CreatedAt}, w.take(-l.Delta), isInternal)
				break
			}
			if _, exists := finalized[l.SettlementID]; exists {
				return errors.New("duplicate operating settlement entry")
			}
			finalized[l.SettlementID] = struct{}{}
			a := holds[key]
			delete(holds, key)
			if l.Delta > 0 {
				release := a.part(min(a.quota, l.Delta))
				w.restore(release)
				w.restore(allocated{quota: l.Delta - release.quota})
				a = a.subtract(release)
			} else if l.Delta < 0 {
				a = a.add(w.take(-l.Delta))
			}
			e := costEvent{model: l.PublicModel, channel: l.ChannelID, provider: providers[l.ChannelID], amount: l.ChargedQuota, posted: l.CreatedAt}
			if l.DeliveredAt > 0 {
				e.posted = time.Unix(l.DeliveredAt, 0)
			}
			var frozen frozenPricing
			if json.Unmarshal([]byte(l.PriceSnapshotJSON), &frozen) == nil {
				if priceID, ok := frozen.routeCostSource(e.provider, e.channel); ok {
					e.quote = quotedCost(model.ZTAPIRequestSettlement{
						Status: l.SettlementStatus, ChargedQuota: l.ChargedQuota, PriceSnapshotJSON: l.PriceSnapshotJSON, ChargeDimensionsJSON: l.ChargeDimensionsJSON, UsageJSON: l.UsageJSON,
					}, prices[priceID], e.provider, b.report.Coverage.XcloudCashFactor, e.channel)
				}
			}
			if l.SampleCashMicroU != nil {
				u := decimal.NewFromInt(*l.SampleCashMicroU).Shift(-6)
				e.sample = &u
			}
			b.usage(e, a, isInternal)
		case l.SourceType == model.BalanceLedgerSourceBillingRefund && l.Delta > 0:
			a := holds[key]
			release := a.part(min(a.quota, l.Delta))
			holds[key] = a.subtract(release)
			w.restore(release)
			w.restore(allocated{quota: l.Delta - release.quota})
		case l.SourceType == model.BalanceLedgerSourceSupplierRefund && l.Delta > 0:
			// The actual reversal may belong to a distinct retry. Without a proven
			// charge link it cannot be assigned the main attempt's cash fraction.
			w.restore(allocated{quota: l.Delta})
			b.report.Coverage.LedgerDiscontinuities++
		case l.SourceType == model.BalanceLedgerSourceReferralCommission && l.Delta > 0:
			// Previously accrued commission becomes noncash spending credit.
			w.credit(l.Delta, decimal.Zero, false)
		case l.Delta > 0:
			w.credit(l.Delta, decimal.Zero, l.SourceType == model.BalanceLedgerSourceUSDTTopUpBonus || class[l.ID] == model.FundingFreeGrant)
		case l.Delta < 0:
			uncertain(w.take(-l.Delta).paid)
		}
		if w.balance != l.BalanceAfter {
			return errors.New("invalid operating ledger arithmetic")
		}
		return nil
	}); err != nil {
		return err
	}
	r := &b.report.Totals
	for i, u := range owner {
		if u.Quota < 0 {
			r.OverdraftU = r.OverdraftU.Add(toU(decimal.NewFromInt(-int64(u.Quota))))
		}
		if w := pools[i]; w != nil {
			if w.balance > int64(u.Quota) {
				uncertain(w.take(w.balance - int64(u.Quota)).paid)
			}
			if funding[i] != model.FundingInternalTest {
				r.PaidAvailableU = r.PaidAvailableU.Add(w.paid)
			}
		}
	}
	for k, a := range holds {
		if funding[k.user] != model.FundingInternalTest {
			r.PaidReservedU = r.PaidReservedU.Add(a.paid)
		}
	}
	r.PaidLiabilityU = r.PaidAvailableU.Add(r.PaidReservedU)
	addAmount(&r.ReferralCostU, decimal.Zero)
	return replayPages(reportPageSize, reportRowLimit, func(after, size int) ([]model.ZTAPIReferralCommission, error) {
		var batch []model.ZTAPIReferralCommission
		err := tx.Select("id", "earned_at", "commission_micros", "reversed_micros", "manual_loss_micros").
			Where("earned_at <= ? AND id > ?", b.window.cutoff.Unix(), after).Order("id ASC").Limit(size).Find(&batch).Error
		return batch, err
	}, func(x model.ZTAPIReferralCommission) int { return int(x.ID) }, func(x model.ZTAPIReferralCommission) error {
		t := time.Unix(x.EarnedAt, 0)
		if !b.window.includes(t) {
			return nil
		}
		if x.CommissionMicros < 0 || x.ReversedMicros < 0 || x.ReversedMicros > x.CommissionMicros || x.ManualLossMicros < 0 || x.ManualLossMicros > x.ReversedMicros {
			return errors.New("invalid commission amount in operating snapshot")
		}
		u := decimal.NewFromInt(x.CommissionMicros - x.ReversedMicros + x.ManualLossMicros).Shift(-6)
		addAmount(&r.ReferralCostU, u)
		addAmount(&bucket(b.days, t.In(beijing).Format("2006-01-02")).ReferralCostU, u)
		return nil
	})
}

func CashFactor(raw string) *decimal.Decimal {
	x := parsePositive(raw)
	if x.IsPositive() && x.LessThanOrEqual(decimal.NewFromInt(2)) {
		return &x
	}
	return nil
}
