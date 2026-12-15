package finance

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/support"
	"github.com/stretchr/testify/require"
)

func TestFinanceSupportQianxingQuotePreservesLegacyCreditAndPrecision(t *testing.T) {
	base, token := api(t, common.RoleRootUser)
	h := base.(*handler)
	source := &testSource{Snapshot{QuotaPerUnit: 500000, Referral: referralFixture()}, common.RoleRootUser}
	old := supportUsageFixture()
	next := old
	next.CallID, next.ChannelID, next.Supplier, next.Model = "qianxing-support-quote", 13, "qianxing", support.QianxingGPT62Sol
	cost := "0.000036802413"
	next.QuoteCostU, next.UpstreamCredit = &cost, nil
	next.QuoteEvidence = "qianxing_codex_dedicated_20261215:USD0.20_CNYperU6.63"
	report := func(rows ...support.FinancialUsage) Report {
		x := NewHandlerWithSupportReader(source, h.store, h.origin, h.now,
			func(context.Context, time.Time, time.Time) ([]support.FinancialUsage, error) { return rows, nil })
		w := request(x, token, http.MethodGet, prefix+"report?month=2026-09", "", "")
		require.Equal(t, 200, w.Code)
		var wire struct {
			Data Report `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &wire))
		require.Equal(t, SupportSourceAvailable, wire.Data.SupportSourceStatus)
		require.True(t, wire.Data.EstimateComplete)
		return wire.Data
	}
	before, after := report(old), report(old, next)
	require.Equal(t, before.CustomerServiceXcloudCreditTotal, after.CustomerServiceXcloudCreditTotal)
	require.Len(t, after.CustomerServiceCosts, 2)
	found := false
	for _, row := range after.CustomerServiceCosts {
		if row.CallID == next.CallID {
			require.Equal(t, cost, row.Amount)
			require.Equal(t, "estimate", row.Status)
			require.Empty(t, row.NetCredit)
			found = true
		} else {
			require.True(t, reflect.DeepEqual(before.CustomerServiceCosts[0], row))
		}
	}
	require.True(t, found)
	require.Equal(t, "0.06000000", after.CustomerServiceXcloudCreditTotal)
	require.Equal(t, "0.030037", after.CustomerServiceEstimateTotal)
	require.Equal(t, "available", reportMap(t, after)["support_source_status"])
}
