package operating

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestOperatingReportSeparatesCashQuotesAndInternalUse(t *testing.T) {
	db := operatingTestDB(t)
	now := time.Date(2026, 12, 10, 9, 30, 0, 0, time.UTC)
	t0 := now.Add(-time.Hour)
	require.NoError(t, db.Create(&[]model.User{
		{Id: 701, Username: "business", AffCode: "b701", Role: 1, Quota: 3_000_000},
		{Id: 702, Username: "qa_operating", AffCode: "b702", Role: 1, Quota: 2_000_000},
	}).Error)
	testOperatingCashQuotes(t, db, now, t0)
}

func operatingTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.User{}, &model.BalanceLedger{}, &model.AdminAdjustmentFunding{}, &model.AdminFundingTag{},
		&model.ZTAPIRequestSettlement{}, &model.ZTAPIRequestAttempt{}, &model.ZTAPIModelPriceSource{}, &model.Channel{},
		&model.USDTTopUpOrder{}, &model.CNYTopUpOrder{}, &model.TopUp{}, &model.Option{}, &model.ZTAPISettlementLogOutbox{}, &model.ZTAPIReferralCommission{},
	))
	require.NoError(t, db.Exec("CREATE TABLE ztapi_xcloud_sample_requests(settlement_id INTEGER PRIMARY KEY, channel_id INTEGER, bill_count INTEGER, cash_micro_u INTEGER, status TEXT)").Error)
	return db
}

func testOperatingCashQuotes(t *testing.T, db *gorm.DB, now, t0 time.Time) {
	t.Helper()
	require.NoError(t, db.Create(&[]model.BalanceLedger{
		{ID: 1, UserID: 701, Delta: 5_000_000, BalanceAfter: 5_000_000, SourceType: model.BalanceLedgerSourceAdmin, IdempotencyKey: "offline-receipt", CreatedAt: t0},
		{ID: 2, UserID: 702, Delta: 2_500_000, BalanceAfter: 2_500_000, SourceType: model.BalanceLedgerSourceAdmin, IdempotencyKey: "test-grant", CreatedAt: t0},
		{ID: 3, UserID: 701, Delta: -2_500_000, BalanceBefore: 5_000_000, BalanceAfter: 2_500_000, SourceType: model.BalanceLedgerSourceUsageReservation, IdempotencyKey: "live-hold", RequestID: "b701-a", CreatedAt: t0},
		{ID: reportPageSize + 3, UserID: 701, Delta: 500_000, BalanceBefore: 2_500_000, BalanceAfter: 3_000_000, SourceType: model.BalanceLedgerSourceUsageSettlement, IdempotencyKey: "live-complete", RequestID: "b701-a", CreatedAt: t0},
		{ID: reportPageSize + 4, UserID: 702, Delta: -500_000, BalanceBefore: 2_500_000, BalanceAfter: 2_000_000, SourceType: model.BalanceLedgerSourceUsageSettlement, IdempotencyKey: "test-complete", RequestID: "b702-a", CreatedAt: t0},
	}).Error)
	var zero []model.BalanceLedger
	for id := 4; id <= reportPageSize+2; id++ {
		zero = append(zero, model.BalanceLedger{ID: id, UserID: 703, IdempotencyKey: "deleted-user-ledger-" + strconv.Itoa(id), CreatedAt: t0})
	}
	require.NoError(t, db.CreateInBatches(zero, 50).Error)
	require.NoError(t, db.Create(&[]model.AdminAdjustmentFunding{{LedgerID: 1, FundingClass: model.FundingOfflinePaid}, {LedgerID: 2, FundingClass: model.FundingInternalTest}}).Error)
	base := "https://ai.yunxinapi.com/hub/"
	require.NoError(t, db.Create(&model.Channel{Id: 2, Name: "pool", BaseURL: &base, ZTAPIFamily: model.ZTAPIModelFamilyOpenAI}).Error)
	require.NoError(t, db.Create(&model.ZTAPIModelPriceSource{ID: 1, SourceModel: "request-model", Currency: "CNY", InputPerMillion: "6.63", PlatformCNYPerUnit: "6.63"}).Error)
	frozen := `{"PriceSourceID":1,"SourceModel":"request-model","Modality":"text"}`
	dims := `[{"dimension":"input_tokens","units":"1000000"}]`
	require.NoError(t, db.Create(&[]model.ZTAPIRequestSettlement{
		{ID: 1, OperationID: "b701-op", UserID: 701, RequestID: "b701-a", PublicModel: "request-model", Status: model.ZTAPISettlementSettled, ChargedQuota: 2_000_000, FinalAttempt: 1, CreatedAt: t0, PriceSnapshotJSON: frozen, ChargeDimensionsJSON: dims},
		{ID: 2, OperationID: "b702-op", UserID: 702, RequestID: "b702-a", PublicModel: "request-model", Status: model.ZTAPISettlementSettled, ChargedQuota: 500_000, FinalAttempt: 1, CreatedAt: t0, PriceSnapshotJSON: frozen, ChargeDimensionsJSON: dims},
	}).Error)
	require.NoError(t, db.Create(&[]model.ZTAPIRequestAttempt{
		{SettlementID: 1, Attempt: 1, ChannelID: 2, CreatedAt: t0}, {SettlementID: 2, Attempt: 1, ChannelID: 2, CreatedAt: t0},
		{SettlementID: 1, Attempt: 0, ChannelID: 91, CreatedAt: t0},
	}).Error)
	window, err := NewWindow("all", "", "", now)
	require.NoError(t, err)
	result, err := ReadReport(context.Background(), db, window)
	require.NoError(t, err)
	require.Equal(t, "10.000000", result.Totals.CashInU.StringFixed(6))
	require.Equal(t, "4.000000", result.Totals.PaidEarnedU.StringFixed(6))
	require.Equal(t, "6.000000", result.Totals.PaidLiabilityU.StringFixed(6))
	require.Equal(t, "1.000000", result.Totals.InternalUsageU.StringFixed(6))
	require.NotNil(t, result.Totals.QuotedCostU)
	require.Equal(t, "1.000000", result.Totals.QuotedCostU.StringFixed(6))
	require.Equal(t, "1.000000", result.Totals.InternalCostU.StringFixed(6))
	require.Equal(t, "3.000000", result.Totals.QuoteContribution.StringFixed(6))
	require.Equal(t, 1, result.Totals.QuoteCount)
	require.Nil(t, result.Totals.GrossU)
	require.Nil(t, result.Totals.ActualCostU)
	require.False(t, result.Coverage.FullSupplierActual)
	require.Zero(t, result.Coverage.LedgerDiscontinuities)
}

func TestOperatingTrialRegrantNoCashOrProcurement(t *testing.T) {
	for _, seats := range []int{9, 10} {
		t.Run(strconv.Itoa(seats), func(t *testing.T) {
			db := operatingTestDB(t)
			now := time.Date(2026, 12, 28, 2, 0, 0, 0, time.UTC)
			t0 := now.Add(-time.Hour)
			require.NoError(t, db.Create(&[]model.User{
				{Id: 701, Username: "business", AffCode: "b701", Role: 1, Quota: 3_000_000},
				{Id: 702, Username: "qa_operating", AffCode: "b702", Role: 1, Quota: 2_000_000},
			}).Error)
			testOperatingCashQuotes(t, db, now, t0)
			window, err := NewWindow("all", "", "", now)
			require.NoError(t, err)
			before, err := ReadReport(context.Background(), db, window)
			require.NoError(t, err)
			var entries []model.BalanceLedger
			var funding []model.AdminAdjustmentFunding
			appendEntry := func(id int, balance, delta int64) {
				rowID := reportPageSize + 10 + len(entries)
				entries = append(entries, model.BalanceLedger{ID: rowID, UserID: id, Delta: delta, BalanceBefore: balance,
					BalanceAfter: balance + delta, SourceType: model.BalanceLedgerSourceAdmin, IdempotencyKey: "trial:" + strconv.Itoa(rowID), CreatedAt: t0})
				funding = append(funding, model.AdminAdjustmentFunding{LedgerID: rowID, FundingClass: model.FundingFreeGrant, RequestedFundingClass: model.FundingFreeGrant})
			}
			for slot := 1; slot <= 100; slot++ {
				id := 1000 + slot
				quota := 5_000_000
				if slot <= seats {
					quota = 50_000_000
				} else if slot >= 11 && slot <= 98 {
					quota = 0
				}
				require.NoError(t, db.Omit("AffCode").Create(&model.User{Id: id, Role: 1, Username: "synthetic-" + strconv.Itoa(slot), Quota: quota}).Error)
				appendEntry(id, 0, 5_000_000)
			}
			for slot := 11; slot <= 98; slot++ {
				appendEntry(1000+slot, 5_000_000, -5_000_000)
			}
			for slot := 1; slot <= seats; slot++ {
				appendEntry(1000+slot, 5_000_000, 45_000_000)
			}
			require.NoError(t, db.CreateInBatches(entries, 50).Error)
			require.NoError(t, db.CreateInBatches(funding, 50).Error)
			after, err := ReadReport(context.Background(), db, window)
			require.NoError(t, err)
			require.Equal(t, before.Totals.CashInU, after.Totals.CashInU)
			require.Equal(t, before.Totals.PaidEarnedU, after.Totals.PaidEarnedU)
			require.Equal(t, before.Totals.PaidLiabilityU, after.Totals.PaidLiabilityU)
			require.Equal(t, before.Totals.QuotedCostU, after.Totals.QuotedCostU)
			require.Equal(t, before.Totals.QuoteContribution, after.Totals.QuoteContribution)
			require.Equal(t, before.Totals.QuoteCount, after.Totals.QuoteCount)
			require.Zero(t, after.Coverage.LedgerDiscontinuities)
		})
	}
}

func TestOperatingCNYCreditAndRefundAtFrozenRate(t *testing.T) {
	db := operatingTestDB(t)
	credit := time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)
	refund := credit.Add(24 * time.Hour)
	now := refund.Add(time.Hour)
	require.NoError(t, db.Create(&[]model.User{
		{Id: 901, Username: "buyer", AffCode: "c901", Role: 1, Quota: 3_300_000},
		{Id: 902, Username: "qa_cny", AffCode: "c902", Role: 1, Quota: 5_000_000},
	}).Error)
	require.NoError(t, db.Create(&[]model.CNYTopUpOrder{
		{OrderNo: "full-refund", RequestKey: "r1", UserID: 901, PayFen: 7000, Quota: 5_000_000, CNYPerUnit: "7", State: model.CNYTopUpRefunded, CreatedAt: credit.Add(-time.Minute).Unix(), PaidAt: credit.Unix(), RefundHeldAt: refund.Unix()},
		{OrderNo: "keep-paid", RequestKey: "r2", UserID: 901, PayFen: 3500, Quota: 2_800_000, CNYPerUnit: "6.25", State: model.CNYTopUpPaid, CreatedAt: credit.Unix(), PaidAt: credit.Unix()},
		{OrderNo: "quota-conflict", RequestKey: "r3", UserID: 901, PayFen: 100, Quota: 500_001, CNYPerUnit: "7", State: model.CNYTopUpPaid, CreatedAt: credit.Unix(), PaidAt: credit.Unix()},
		{OrderNo: "test-paid", RequestKey: "r4", UserID: 902, PayFen: 7000, Quota: 5_000_000, CNYPerUnit: "7", State: model.CNYTopUpPaid, CreatedAt: credit.Unix(), PaidAt: credit.Unix()},
	}).Error)
	require.NoError(t, db.Create(&[]model.BalanceLedger{
		{ID: 1, UserID: 901, RequestID: "full-refund", IdempotencyKey: "l1", Delta: 5_000_000, BalanceAfter: 5_000_000, CreatedAt: credit, SourceType: model.CNYCreditSource},
		{ID: 2, UserID: 901, RequestID: "keep-paid", IdempotencyKey: "l2", Delta: 2_800_000, BalanceBefore: 5_000_000, BalanceAfter: 7_800_000, CreatedAt: credit, SourceType: model.CNYCreditSource},
		{ID: 3, UserID: 901, RequestID: "quota-conflict", IdempotencyKey: "l3", Delta: 500_000, BalanceBefore: 7_800_000, BalanceAfter: 8_300_000, CreatedAt: credit, SourceType: model.CNYCreditSource},
		{ID: 4, UserID: 902, RequestID: "test-paid", IdempotencyKey: "l4", Delta: 5_000_000, BalanceAfter: 5_000_000, CreatedAt: credit, SourceType: model.CNYCreditSource},
		{ID: 5, UserID: 901, RequestID: "full-refund", IdempotencyKey: "l5", Delta: -5_000_000, BalanceBefore: 8_300_000, BalanceAfter: 3_300_000, CreatedAt: refund, SourceType: model.CNYRefundSource},
	}).Error)
	w, err := NewWindow("all", "", "", now)
	require.NoError(t, err)
	result, err := ReadReport(context.Background(), db, w)
	require.NoError(t, err)
	require.Equal(t, "5.6", result.Totals.OnlineCashInU.String())
	require.Equal(t, "5.6", result.Totals.PaidLiabilityU.String())
	require.Len(t, result.Daily, 2)
	require.Equal(t, "15.6", result.Daily[0].OnlineCashInU.String())
	require.Equal(t, "-10", result.Daily[1].OnlineCashInU.String())
	require.Zero(t, result.Coverage.LedgerDiscontinuities)
	before, err := NewWindow("all", "", "", refund.Add(-time.Second))
	require.NoError(t, err)
	result, err = ReadReport(context.Background(), db, before)
	require.NoError(t, err)
	require.Equal(t, "15.6", result.Totals.OnlineCashInU.String(), "refund must not move cash before its ledger timestamp")
}

func TestOperatingCNYBonusDoesNotCreateCashAndRefundRemovesGift(t *testing.T) {
	db := operatingTestDB(t)
	at := time.Date(2026, 12, 20, 8, 0, 0, 0, time.UTC)
	refundAt := at.Add(time.Hour)
	require.NoError(t, db.Create(&model.User{Id: 903, Username: "bonus-buyer", AffCode: "c903", Role: 1}).Error)
	order := model.CNYTopUpOrder{OrderNo: "bonus-order", RequestKey: "bonus-key", UserID: 903, PayFen: 7000, Quota: 5000000, BonusQuota: 250000,
		CNYPerUnit: "7", State: model.CNYTopUpRefunded, CreatedAt: at.Unix(), PaidAt: at.Unix(), RefundHeldAt: refundAt.Unix()}
	require.NoError(t, db.Create(&order).Error)
	balance := int64(0)
	for i, spec := range []struct {
		source string
		delta  int64
		at     time.Time
	}{
		{model.CNYCreditSource, 5000000, at},
		{model.CNYBonusSource, 250000, at},
		{model.CNYRefundSource, -5000000, refundAt},
		{model.CNYBonusRefundSource, -250000, refundAt},
	} {
		require.NoError(t, db.Create(&model.BalanceLedger{ID: i + 1, UserID: 903, RequestID: order.OrderNo, SourceType: spec.source,
			IdempotencyKey: spec.source + ":" + order.OrderNo, Delta: spec.delta, BalanceBefore: balance, BalanceAfter: balance + spec.delta, CreatedAt: spec.at}).Error)
		balance += spec.delta
	}
	for _, stage := range []struct {
		at     time.Time
		cash   string
		wallet int
	}{{at.Add(time.Minute), "10", 5250000}, {refundAt.Add(time.Minute), "0", 0}} {
		require.NoError(t, db.Model(&model.User{}).Where("id = ?", 903).Update("quota", stage.wallet).Error)
		window, err := NewWindow("all", "", "", stage.at)
		require.NoError(t, err)
		got, err := ReadReport(context.Background(), db, window)
		require.NoError(t, err)
		require.Equal(t, stage.cash, got.Totals.OnlineCashInU.String())
		require.Equal(t, stage.cash, got.Totals.PaidLiabilityU.String())
		require.Zero(t, got.Coverage.LedgerDiscontinuities)
	}
}

func TestOperatingReplayPagesCrossesOldCap(t *testing.T) {
	var seen int
	next := func(after, num int) ([]int, error) {
		var rows []int
		for i := after + 2; i <= 510_006 && len(rows) < num; i += 2 {
			rows = append(rows, i)
		}
		return rows, nil
	}
	use := func(id int) error {
		seen++
		require.Equal(t, seen*2, id)
		return nil
	}
	require.NoError(t, replayPages(reportPageSize, reportRowLimit, next, func(x int) int { return x }, use))
	require.Equal(t, 255_003, seen)
	seen = 0
	require.ErrorIs(t, replayPages(reportPageSize, 250_000, next, func(x int) int { return x }, use), ErrCoverageLimit)
	require.Equal(t, 250_000, seen)
}

func TestOperatingSupplierUsesExactTrustedOriginNotModelFamily(t *testing.T) {
	for origin, want := range map[string]string{
		"https://ai.yunxinapi.com/hub/":             "Yunxin",
		"https://www.xcloudtoken.com":               "Xcloud",
		"https://www.xcloudtoken.com/":              "Xcloud",
		"https://www.xcloudtoken.com.invalid":       "",
		"https://ai.yunxinapi.com/hub?proxy=1":      "",
		"http://www.xcloudtoken.com":                "",
		"https://www.xcloudtoken.com@proxy.invalid": "",
		"https://ai.yunxinapi.com/other":            "",
		"":                                          "",
	} {
		require.Equal(t, want, operatingSupplier(origin), origin)
	}
}
