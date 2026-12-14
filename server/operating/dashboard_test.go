package operating

import (
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestDashboardQuoteMetricsUseMatchedRevenue(t *testing.T) {
	now := time.Date(2026, 12, 10, 2, 0, 0, 0, time.UTC)
	w, err := NewWindow("today", "", "", now)
	require.NoError(t, err)
	b := newBook(w)
	rate := decimal.NewFromInt(7)
	b.report.Totals.CNYPerU = &rate
	b.usage(costEvent{model: "one", channel: 2, posted: now, amount: 100, quote: quote{present: true, value: decimal.NewFromInt(3)}},
		allocated{quota: 100, paid: decimal.NewFromInt(5)}, false)
	b.usage(costEvent{model: "one", channel: 2, posted: now}, allocated{paid: decimal.NewFromInt(20)}, false)
	b.usage(costEvent{model: "gift", channel: 6, posted: now, amount: 100, quote: quote{present: true, value: decimal.NewFromInt(1)}},
		allocated{quota: 100}, true)
	report := b.finish()
	require.Equal(t, "40", report.Totals.QuotedGrossMarginPct.String())
	require.Equal(t, "14", report.Totals.QuotedContributionCNY.String())
	require.Equal(t, "50", report.Totals.QuotedCoveragePct.String())
	require.Equal(t, "40", report.Channels[0].QuotedGrossMarginPct.String())
	require.Nil(t, report.Channels[1].QuotedContributionCNY)
	require.Nil(t, report.Channels[1].QuotedCostU)
	require.Nil(t, report.Channels[1].QuotedMatchedRev)
	require.Zero(t, report.Channels[1].QuoteCount)
	require.Equal(t, "1", report.Channels[1].InternalCostU.String())
	require.Nil(t, report.Channels[1].QuotedGrossMarginPct)
	require.Nil(t, report.Totals.ActualCostU)
}

func TestDashboardManualRunwayUsesSupplierWeekAndNotSelectedWindow(t *testing.T) {
	now := time.Date(2026, 12, 10, 4, 0, 0, 0, time.UTC)
	w, err := NewWindow("today", "", "", now)
	require.NoError(t, err)
	b := newBook(w)
	fx, cash := decimal.NewFromInt(7), decimal.RequireFromString("0.5")
	b.report.Totals.CNYPerU = &fx
	b.report.Coverage.XcloudCashFactor = &cash
	for _, item := range []struct {
		provider string
		days     int
		cost     int64
	}{
		{"Yunxin", 7, 14}, {"Xcloud", 1, 7}, {"Yunxin", 8, 100}, {"Xcloud", 0, 100},
	} {
		b.usage(costEvent{provider: item.provider, posted: now.AddDate(0, 0, -item.days), amount: 1,
			quote: quote{present: true, value: decimal.NewFromInt(item.cost)}}, allocated{quota: 1}, item.provider == "Xcloud")
	}
	snapshot, err := NewManualSupplierSnapshot("14000", "28", now)
	require.NoError(t, err)
	b.manualSupplierEvidence(&snapshot)
	balances := b.finish().SupplierBalances
	require.Len(t, balances, 2)
	require.Equal(t, "CNY_POINT", balances[0].Currency)
	require.Equal(t, "20", balances[0].CashBalanceU.String())
	require.Equal(t, "10", balances[0].RunwayDays.String())
	require.Equal(t, "14", balances[1].RunwayDays.String())
	require.Equal(t, "quote_7_closed_days", balances[0].RunwayBasis)
	require.Nil(t, b.report.Totals.ActualCostU)
}

func TestDashboardSnapshotValidationAndMissingRunway(t *testing.T) {
	now := time.Now()
	for _, bad := range []string{"", "-1", "1e2", "1.0000000000001", "1000000001", "NaN"} {
		_, err := NewManualSupplierSnapshot(bad, "10", now)
		require.Error(t, err, bad)
	}
	snapshot, err := NewManualSupplierSnapshot("0", "18.25", now)
	require.NoError(t, err)
	w, err := NewWindow("today", "", "", now)
	require.NoError(t, err)
	b := newBook(w)
	b.manualSupplierEvidence(&snapshot)
	require.Nil(t, b.report.SupplierBalances[0].RunwayDays)
	require.Nil(t, b.report.SupplierBalances[1].CashBalanceU)
}

func TestDashboardQianxingBalanceUsesCNYAndOwnObservation(t *testing.T) {
	require.Equal(t, "Qianxing", operatingSupplier("https://fast.qianxing.pro"))
	require.Equal(t, "Qianxing", operatingSupplier("https://qianxing.pro/"))
	require.Empty(t, operatingSupplier("https://fast.qianxing.pro.example.org"))
	now := time.Date(2026, time.December, 15, 6, 0, 0, 0, time.UTC)
	w, err := NewWindow("today", "", "", now)
	require.NoError(t, err)
	b := newBook(w)
	fx := decimal.RequireFromString("6.63")
	b.report.Totals.CNYPerU = &fx
	legacyAt := now.Add(-25 * time.Hour)
	s, err := NewManualSupplierSnapshot("108", "35", legacyAt)
	require.NoError(t, err)
	s, err = s.WithQianxingBalance("497.25", now)
	require.NoError(t, err)
	b.supplierWeek["Qianxing"] = supplierQuoteWeek{cost: decimal.NewFromInt(21), quoted: 3, settled: 4}
	b.manualSupplierEvidence(&s)
	balances := b.report.SupplierBalances
	require.Len(t, balances, 3)
	require.True(t, balances[0].Stale)
	require.Equal(t, legacyAt, balances[1].ObservedAt)
	q := balances[2]
	require.Equal(t, "qianxing", q.Supplier)
	require.False(t, q.Stale)
	require.Equal(t, "75", q.CashBalanceU.String())
	require.Equal(t, "25", q.RunwayDays.String())
	require.Equal(t, 3, q.QuoteCount)
	require.Equal(t, 4, q.SettledCount)
	require.False(t, b.report.Coverage.SupplierBalanceFresh)
}
