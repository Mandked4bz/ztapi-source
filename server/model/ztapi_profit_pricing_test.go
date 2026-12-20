package model

import (
	"testing"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestZTAPIProfitPricingExactFloor(t *testing.T) {
	fx := decimal.RequireFromString("6.63")
	n, d, err := ztapiProfitFraction(fx)
	require.NoError(t, err)
	require.Equal(t, "624.85", n.Mul(decimal.NewFromInt(100)).StringFixed(2))
	require.Equal(t, "0.8975795446383682", n.DivRound(d, 16).String())
	for _, raw := range []string{"0.000000001", "0.1234567891", "1", "1000"} {
		cost := decimal.RequireFromString(raw)
		sale, err := ZTAPIProfitSale(cost, fx, decimal.NewFromInt(5))
		require.NoError(t, err)
		_, pass := ZTAPIProfitPercent(cost, sale, fx)
		require.True(t, pass)
		_, pass = ZTAPIProfitPercent(cost, sale.Sub(decimal.New(1, -8)), fx)
		require.False(t, pass)
	}
	_, err = ZTAPIProfitSale(decimal.NewFromInt(1), fx, decimal.RequireFromString("4.99999999"))
	require.Error(t, err)
	_, err = ZTAPIProfitSale(decimal.NewFromInt(1), fx, decimal.NewFromInt(100))
	require.Error(t, err)
}

func TestZTAPIProfitPreviewRejectsBelowFloorAndUsesEveryBucket(t *testing.T) {
	fx := decimal.RequireFromString("6.63")
	items := []ZTAPIProfitBucket{{Key: "a/input_tokens", CostU: "1", SaleU: "2"}, {Key: "a/output_tokens", CostU: "5", SaleU: "6"}, {Key: "a/cache_read", CostU: "0", SaleU: "0"}}
	_, err := PreviewZTAPIProfitTarget(items, fx, ZTAPIProfitTarget{TargetProfitPct: "4.999999"})
	require.Error(t, err)
	_, err = PreviewZTAPIProfitTarget(items, fx, ZTAPIProfitTarget{TargetSaleU: "1.1", ReferenceKey: "a/input_tokens"})
	require.Error(t, err)
	rows, err := PreviewZTAPIProfitTarget(items, fx, ZTAPIProfitTarget{TargetProfitPct: "5"})
	require.NoError(t, err)
	require.Len(t, rows, 3)
	for _, row := range rows {
		require.True(t, row.MeetsFloor)
	}
	require.Equal(t, "2", items[0].SaleU)
	_, err = PreviewZTAPIProfitTarget(items, fx, ZTAPIProfitTarget{TargetProfitPct: "5e0"})
	require.Error(t, err)
	_, err = PreviewZTAPIProfitTarget(items, fx, ZTAPIProfitTarget{TargetSaleU: "100", ReferenceKey: "not-a-bucket"})
	require.Error(t, err)
	rows, err = PreviewZTAPIProfitTarget(items, fx, ZTAPIProfitTarget{TargetSaleU: "1.23456789", ReferenceKey: "a/input_tokens"})
	require.NoError(t, err)
	require.Equal(t, "1.23456789", rows[0].SaleU)
	require.Equal(t, "6.17283945", rows[1].SaleU)
	_, err = ztapiProfitDecimal("0.123456789123456789123456")
	require.NoError(t, err)
}
