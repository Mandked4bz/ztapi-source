package operating

import (
	"errors"
	"sort"
	"time"

	"github.com/shopspring/decimal"
)

var ErrCoverageLimit = errors.New("operating report ledger exceeds the replay limit")

type Aggregate struct {
	CashInU               decimal.Decimal  `json:"cash_in_u"`
	OnlineCashInU         decimal.Decimal  `json:"online_cash_in_u"`
	OfflineCashInU        decimal.Decimal  `json:"offline_cash_in_u"`
	PaidEarnedU           decimal.Decimal  `json:"paid_earned_u"`
	PaidAvailableU        decimal.Decimal  `json:"paid_available_u"`
	PaidReservedU         decimal.Decimal  `json:"paid_reserved_u"`
	PaidLiabilityU        decimal.Decimal  `json:"paid_wallet_liability_u"`
	GiftConsumptionU      decimal.Decimal  `json:"gift_consumption_u"`
	InternalUsageU        decimal.Decimal  `json:"internal_usage_u"`
	OverdraftU            decimal.Decimal  `json:"overdraft_u"`
	QuotedCostU           *decimal.Decimal `json:"quoted_cost_u"`
	QuotedCeilingU        *decimal.Decimal `json:"quoted_ceiling_u"`
	QuotedMatchedRev      *decimal.Decimal `json:"quoted_matched_revenue_u"`
	QuoteContribution     *decimal.Decimal `json:"quoted_contribution_u"`
	QuotedGrossMarginPct  *decimal.Decimal `json:"quoted_gross_margin_pct"`
	QuotedContributionCNY *decimal.Decimal `json:"quoted_contribution_cny"`
	QuotedCoveragePct     *decimal.Decimal `json:"quoted_coverage_pct"`
	ActualSampleU         *decimal.Decimal `json:"supplier_sample_cost_u"`
	ActualCostU           *decimal.Decimal `json:"supplier_actual_cost_u"`
	InternalCostU         *decimal.Decimal `json:"internal_cost_u"`
	IdentifiedGiftU       *decimal.Decimal `json:"identified_gift_cost_u"`
	ReferralCostU         *decimal.Decimal `json:"referral_cost_u"`
	GrossU                *decimal.Decimal `json:"gross_u"`
	GrossCNY              *decimal.Decimal `json:"gross_cny"`
	GrossMarginPct        *decimal.Decimal `json:"gross_margin_pct"`
	CNYPerU               *decimal.Decimal `json:"cny_per_u"`
	Settled               int              `json:"settled_count"`
	ActualSampleCount     int              `json:"supplier_sample_count"`
	QuoteCount            int              `json:"quoted_count"`
	QuoteCeilingCount     int              `json:"quoted_ceiling_count"`
	Unquoted              int              `json:"unquoted_count"`
}

type Daily struct {
	Date string `json:"date"`
	*Aggregate
}
type ByModel struct {
	Model string `json:"model"`
	*Aggregate
}
type ByChannel struct {
	ChannelID int `json:"channel_id"`
	*Aggregate
}

type Report struct {
	NanoLosses             *NanoLossSummary        `json:"nano_undelivered,omitempty"`
	Currency               string                  `json:"currency"`
	AsOf                   time.Time               `json:"as_of"`
	From                   string                  `json:"from,omitempty"`
	To                     string                  `json:"to"`
	Totals                 Aggregate               `json:"totals"`
	Daily                  []Daily                 `json:"daily_series"`
	Models                 []ByModel               `json:"by_model"`
	Channels               []ByChannel             `json:"by_channel"`
	SupplierBalances       []supplierWatermark     `json:"supplier_balances"`
	ManualSupplierSnapshot *ManualSupplierSnapshot `json:"manual_supplier_snapshot"`
	ManualSupplierDraft    *manualSupplierDraft    `json:"manual_supplier_draft,omitempty"`
	Coverage               Coverage                `json:"coverage"`
}

type Coverage struct {
	CostBasis             string           `json:"cost_basis"`
	FullSupplierActual    bool             `json:"full_supplier_actual"`
	LedgerDiscontinuities int              `json:"ledger_discontinuities"`
	UnrecognizedPaidBasis decimal.Decimal  `json:"unrecognized_paid_basis_u"`
	ExcludedInternalCash  decimal.Decimal  `json:"excluded_internal_cash_u"`
	XcloudCashFactor      *decimal.Decimal `json:"xcloud_cash_factor"`
	SupplierBalanceFresh  bool             `json:"supplier_balance_fresh"`
}

type quote struct {
	value   decimal.Decimal
	upper   bool
	present bool
}

type costEvent struct {
	model    string
	provider string
	channel  int
	posted   time.Time
	amount   int64
	quote    quote
	sample   *decimal.Decimal
}

type book struct {
	window             Window
	report             Report
	days               map[string]*Aggregate
	models             map[string]*Aggregate
	channels           map[int]*Aggregate
	weekStart, weekEnd time.Time
	supplierWeek       map[string]supplierQuoteWeek
}

func newBook(w Window) *book {
	now := w.cutoff.In(beijing)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, beijing)
	b := &book{window: w, report: Report{Currency: "U", AsOf: w.cutoff, To: w.end.AddDate(0, 0, -1).Format("2006-01-02"), Coverage: Coverage{CostBasis: "partial_quote_and_independent_supplier_sample"}},
		days: make(map[string]*Aggregate), models: make(map[string]*Aggregate), channels: make(map[int]*Aggregate),
		weekStart: today.AddDate(0, 0, -7), weekEnd: today, supplierWeek: make(map[string]supplierQuoteWeek)}
	if !w.start.IsZero() {
		b.report.From = w.start.Format("2006-01-02")
	}
	return b
}

func bucket[K comparable](m map[K]*Aggregate, k K) *Aggregate {
	if m[k] == nil {
		m[k] = &Aggregate{}
	}
	return m[k]
}

func addAmount(dst **decimal.Decimal, x decimal.Decimal) {
	if *dst != nil {
		x = (*dst).Add(x)
	}
	y := x.Round(12)
	*dst = &y
}

func (b *book) receipt(t time.Time, u decimal.Decimal, offline bool) {
	if !b.window.includes(t) {
		return
	}
	for _, r := range []*Aggregate{&b.report.Totals, bucket(b.days, t.In(beijing).Format("2006-01-02"))} {
		r.CashInU = r.CashInU.Add(u)
		if offline {
			r.OfflineCashInU = r.OfflineCashInU.Add(u)
		} else {
			r.OnlineCashInU = r.OnlineCashInU.Add(u)
		}
	}
}

func (b *book) usage(e costEvent, a allocated, internal bool) {
	if (e.provider == "Yunxin" || e.provider == "Xcloud" || e.provider == "Qianxing") && !e.posted.Before(b.weekStart) && e.posted.Before(b.weekEnd) {
		week := b.supplierWeek[e.provider]
		week.settled++
		if e.quote.present && !e.quote.upper && a.quota == e.amount {
			week.quoted++
			week.cost = week.cost.Add(e.quote.value)
		}
		b.supplierWeek[e.provider] = week
	}
	if !b.window.includes(e.posted) {
		return
	}
	if internal {
		b.report.Coverage.ExcludedInternalCash = b.report.Coverage.ExcludedInternalCash.Add(a.paid)
	}
	for _, r := range []*Aggregate{&b.report.Totals, bucket(b.days, e.posted.In(beijing).Format("2006-01-02")), bucket(b.models, e.model), bucket(b.channels, e.channel)} {
		r.GiftConsumptionU = r.GiftConsumptionU.Add(toU(a.gift))
		if e.sample != nil {
			r.ActualSampleCount++
			addAmount(&r.ActualSampleU, *e.sample)
		}
		if internal {
			r.InternalUsageU = r.InternalUsageU.Add(toU(decimal.NewFromInt(a.quota)))
			if e.quote.present && !e.quote.upper && a.quota == e.amount {
				addAmount(&r.InternalCostU, e.quote.value)
			}
			continue
		}
		r.Settled++
		r.PaidEarnedU = r.PaidEarnedU.Add(a.paid)
		if !e.quote.present || a.quota != e.amount {
			r.Unquoted++
		} else if e.quote.upper {
			r.QuoteCeilingCount++
			addAmount(&r.QuotedCeilingU, e.quote.value)
		} else {
			r.QuoteCount++
			addAmount(&r.QuotedCostU, e.quote.value)
			addAmount(&r.QuotedMatchedRev, a.paid)
			addAmount(&r.QuoteContribution, a.paid.Sub(e.quote.value))
			if a.gift.IsPositive() && a.quota > 0 {
				addAmount(&r.IdentifiedGiftU, e.quote.value.Mul(a.gift.DivRound(decimal.NewFromInt(a.quota), 18)))
			}
		}
	}
}

func (b *book) finish() Report {
	r := &b.report
	r.Totals.finishQuote(r.Totals.CNYPerU)
	r.Daily, r.Models, r.Channels = []Daily{}, []ByModel{}, []ByChannel{}
	for key, a := range b.days {
		a.finishQuote(r.Totals.CNYPerU)
		r.Daily = append(r.Daily, Daily{key, a})
	}
	for key, a := range b.models {
		a.finishQuote(r.Totals.CNYPerU)
		r.Models = append(r.Models, ByModel{key, a})
	}
	for key, a := range b.channels {
		a.finishQuote(r.Totals.CNYPerU)
		r.Channels = append(r.Channels, ByChannel{key, a})
	}
	sort.Slice(r.Daily, func(i, j int) bool { return r.Daily[i].Date < r.Daily[j].Date })
	sort.Slice(r.Models, func(i, j int) bool {
		a, b := r.Models[i], r.Models[j]
		if a.PaidEarnedU.Equal(b.PaidEarnedU) {
			return a.Model < b.Model
		}
		return a.PaidEarnedU.GreaterThan(b.PaidEarnedU)
	})
	sort.Slice(r.Channels, func(i, j int) bool { return r.Channels[i].ChannelID < r.Channels[j].ChannelID })
	return *r
}

func (a *Aggregate) finishQuote(cnyPerU *decimal.Decimal) {
	hundred := decimal.NewFromInt(100)
	if a.Settled > 0 {
		pct := decimal.NewFromInt(int64(a.QuoteCount)).Mul(hundred).DivRound(decimal.NewFromInt(int64(a.Settled)), 6)
		a.QuotedCoveragePct = &pct
	}
	if a.QuoteContribution == nil {
		return
	}
	if a.QuotedMatchedRev != nil && a.QuotedMatchedRev.IsPositive() {
		margin := a.QuoteContribution.Mul(hundred).DivRound(*a.QuotedMatchedRev, 6)
		a.QuotedGrossMarginPct = &margin
	}
	if cnyPerU != nil {
		cny := a.QuoteContribution.Mul(*cnyPerU).Round(6)
		a.QuotedContributionCNY = &cny
	}
}

func toU(q decimal.Decimal) decimal.Decimal {
	return q.DivRound(decimal.NewFromInt(500000), 12)
}
