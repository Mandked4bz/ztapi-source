package finance

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestCNYNativeReceiptsAndBonusReversal(t *testing.T) {
	at := moment("2026-12-20T00:00:00Z")
	refundAt := at.Add(time.Hour)
	trade := "cny-verified-fixture-trade"
	o := model.CNYTopUpOrder{ID: 1, OrderNo: "CNY-native", UserID: 1, Method: "alipay", PayFen: 7000,
		Quota: 5000000, BonusQuota: 250000, CNYPerUnit: "7", State: model.CNYTopUpRefunded,
		CreatedAt: at.Unix(), PaidAt: at.Unix(), RefundHeldAt: refundAt.Unix(), ProviderTradeNo: &trade}
	s := Snapshot{QuotaPerUnit: 500000, Users: []User{{ID: 1, Username: "customer"}}, CNYOrders: []model.CNYTopUpOrder{o}}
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
		s.Ledgers = append(s.Ledgers, Ledger{ID: i + 1, UserID: 1, SourceType: spec.source, RequestID: o.OrderNo,
			IdempotencyKey: spec.source + ":" + o.OrderNo, CreatedAt: spec.at, Delta: spec.delta, BalanceBefore: balance, BalanceAfter: balance + spec.delta})
		balance += spec.delta
	}
	r, err := Calculate(s, nil, "2026-12", at.Add(time.Minute))
	require.NoError(t, err)
	require.Equal(t, "10.000000", r.ReceiptsTotal)
	require.Len(t, r.Receipts, 1)
	require.EqualValues(t, 5000000, r.Receipts[0].Quota)
	require.Empty(t, r.ManualFunding)
	r, err = Calculate(s, nil, "2026-12", refundAt.Add(time.Minute))
	require.NoError(t, err)
	require.Equal(t, "0.000000", r.ReceiptsTotal)
	require.Len(t, r.Receipts, 2)
	require.Empty(t, r.ManualFunding)
	for _, issue := range r.Issues {
		require.NotContains(t, []string{"unclassified_funding", "ledger_gap", "cny_refund_basis_shortfall"}, issue.Code)
	}
	// A source-name-only or mismatched bonus must remain unclassified.
	s.Ledgers[1].IdempotencyKey = "invalid"
	r, err = Calculate(s, nil, "2026-12", at.Add(time.Minute))
	require.NoError(t, err)
	require.NotEmpty(t, r.ManualFunding)
	require.Equal(t, "0.000000", r.ReceiptsTotal)
}
