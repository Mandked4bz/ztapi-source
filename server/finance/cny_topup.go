package finance

import (
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
)

type cnyLedgerEntry struct {
	order model.CNYTopUpOrder
	cash  decimal.Decimal
}

// Recognize only immutable order/ledger pairs. Neither a new source name nor
// an unmatched promotional entry constitutes evidence of money received.
func cnyLedgerEntries(orders []model.CNYTopUpOrder, rows []Ledger, facts map[string]Fact, cutoff time.Time, quotaPerUnit int64) map[int]cnyLedgerEntry {
	type key struct {
		user int
		no   string
	}
	groups := make(map[key]map[string][]Ledger)
	for _, l := range rows {
		if !l.CreatedAt.Before(cutoff) {
			continue
		}
		switch l.SourceType {
		case model.CNYCreditSource, model.CNYBonusSource, model.CNYRefundSource, model.CNYBonusRefundSource:
			k := key{l.UserID, l.RequestID}
			if groups[k] == nil {
				groups[k] = make(map[string][]Ledger)
			}
			groups[k][l.SourceType] = append(groups[k][l.SourceType], l)
		}
	}
	result := make(map[int]cnyLedgerEntry)
	for _, o := range orders {
		if o.PaidAt <= 0 || o.CreatedAt > o.PaidAt || o.PayFen <= 0 ||
			(o.State != model.CNYTopUpPaid && o.State != model.CNYTopUpRefundHold && o.State != model.CNYTopUpRefunded) ||
			(o.Method != "alipay" && o.Method != "wxpay") || !model.ValidCNYPaymentID(o.OrderNo) ||
			o.ProviderTradeNo == nil || !model.ValidCNYPaymentID(*o.ProviderTradeNo) {
			continue
		}
		rate, err := decimal.NewFromString(o.CNYPerUnit)
		quota, quoteErr := model.CNYTopUpQuota(o.PayFen, rate, decimal.NewFromInt(quotaPerUnit))
		if err != nil || quoteErr != nil || quota != o.Quota ||
			(o.BonusQuota != 0 && o.BonusQuota != quota/model.CNYTopUpBonusDivisor) {
			continue
		}
		g := groups[key{o.UserID, o.OrderNo}]
		match := func(source string, delta, at int64) (Ledger, bool) {
			ls := g[source]
			if delta == 0 {
				return Ledger{}, len(ls) == 0
			}
			if len(ls) != 1 {
				return Ledger{}, false
			}
			l := ls[0]
			return l, l.Delta == delta && l.CreatedAt.Unix() == at &&
				l.IdempotencyKey == source+":"+o.OrderNo && l.BalanceAfter-l.BalanceBefore == delta
		}
		p, ok := match(model.CNYCreditSource, o.Quota, o.PaidAt)
		b, bonusOK := match(model.CNYBonusSource, o.BonusQuota, o.PaidAt)
		if !ok || !bonusOK || (o.BonusQuota > 0 && (b.ID <= p.ID || b.BalanceBefore != p.BalanceAfter)) {
			continue
		}
		// Preserve previously audited historical classifications; the new
		// frozen bonus contract always uses native order lineage.
		if o.BonusQuota == 0 {
			if _, manual := facts[fmt.Sprintf("ledger:%d", p.ID)]; manual {
				continue
			}
			if rs := g[model.CNYRefundSource]; len(rs) == 1 {
				if _, manual := facts[fmt.Sprintf("ledger:%d", rs[0].ID)]; manual {
					continue
				}
			}
		}
		cash := decimal.NewFromInt(o.PayFen).Shift(-2).DivRound(rate, 18)
		result[p.ID] = cnyLedgerEntry{o, cash}
		if o.BonusQuota > 0 {
			result[b.ID] = cnyLedgerEntry{o, decimal.Zero}
		}
		if o.RefundHeldAt < o.PaidAt || !time.Unix(o.RefundHeldAt, 0).Before(cutoff) ||
			(o.State != model.CNYTopUpRefundHold && o.State != model.CNYTopUpRefunded) {
			continue
		}
		refund, ok := match(model.CNYRefundSource, -o.Quota, o.RefundHeldAt)
		bonusRefund, bonusOK := match(model.CNYBonusRefundSource, -o.BonusQuota, o.RefundHeldAt)
		if !ok || !bonusOK || refund.ID <= p.ID ||
			(o.BonusQuota > 0 && (refund.ID <= b.ID || bonusRefund.ID <= refund.ID || bonusRefund.BalanceBefore != refund.BalanceAfter)) {
			continue
		}
		result[refund.ID] = cnyLedgerEntry{o, cash.Neg()}
		if o.BonusQuota > 0 {
			result[bonusRefund.ID] = cnyLedgerEntry{o, decimal.Zero}
		}
	}
	return result
}

func (r *replay) applyCNYLedger(pool *basis, l Ledger, entry cnyLedgerEntry) {
	q := decimal.NewFromInt(l.Delta)
	if l.Delta > 0 {
		pool.add(basis{quota: q, cash: entry.cash, cnyCash: entry.cash})
	} else {
		// Revoke the original CNY cash basis only. A bonus reversal has
		// no cash basis; never subtract a proportion of other paid funds.
		cash := entry.cash.Abs()
		reversed := decimal.Min(pool.cnyCash, cash)
		pool.cnyCash = pool.cnyCash.Sub(reversed)
		pool.cash = pool.cash.Sub(reversed)
		pool.quota = pool.quota.Add(q)
		if reversed.LessThan(cash) || pool.quota.IsNegative() || (!pool.quota.IsPositive() && pool.cash.IsPositive()) {
			r.issue("cny_refund_basis_shortfall", fmt.Sprintf("ledger:%d", l.ID), l.UserID)
			r.unknownRevenue = true
			pool.unverified = true
		}
		if !pool.quota.IsPositive() {
			pool.cash, pool.cnyCash = zero, zero
		}
	}
	if entry.cash.IsZero() || !r.inMonth(l.CreatedAt) {
		return
	}
	o := entry.order
	amount := decimal.NewFromInt(o.PayFen).Shift(-2)
	if entry.cash.IsNegative() {
		amount = amount.Neg()
	}
	rate, _ := decimal.NewFromString(o.CNYPerUnit)
	r.report.Receipts = append(r.report.Receipts, Receipt{
		Ref: fmt.Sprintf("ledger:%d", l.ID), UserID: l.UserID, Username: r.usernames[l.UserID],
		Amount: amount.StringFixed(2), Currency: "CNY", Rate: decimal.NewFromInt(1).DivRound(rate, 12).String(),
		AmountUSDT: fixed(entry.cash), Quota: l.Delta, ReceivedAt: l.CreatedAt.Unix(), Evidence: o.OrderNo,
	})
}
