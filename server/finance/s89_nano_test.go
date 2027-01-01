package finance

import (
	"github.com/stretchr/testify/require"
	"testing"
)

func TestS89P05MonthlyReplay(t *testing.T) {
	s := fixture()
	// 100 paid U fund 105 U of quota. Of 525000 consumed, exactly 1 U is earned.
	s.Ledgers = []Ledger{s.Ledgers[0],
		ledger(2, -485000, 52500000, "usage_reservation", "r1", "ztapi:op1:begin"),
		ledger(3, -40000, 52015000, "usage_reservation", "r2", "ztapi:op2:begin"),
		ledger(4, -40000, 51975000, "usage_reservation", "r3", "ztapi:op3:begin"),
		ledger(5, 40000, 51935000, "billing_refund", "r3", "ztapi:op3:media-no-charge")}
	s.Settlements[0].PublicModel = "zt-gemini-4-neon"
	s.Settlements[0].ReservedQuota = 485000
	s.Settlements[0].ChargedQuota = 485000
	s.Settlements[0].UsageJSON = `{"input_tokens":500000,"output_tokens":61667}`
	s.Attempts[0].ChannelID = 15
	for _, x := range []struct {
		id                uint
		op, request, name string
	}{{2, "op2", "r2", "zt-nano-banana-2"}, {3, "op3", "r3", "zt-nano-banana-pro"}} {
		a := s.Settlements[0]
		a.ID = x.id
		a.OperationID = x.op
		a.RequestID = x.request
		a.PublicModel = x.name
		a.ReservedQuota = 40000
		a.ChargedQuota = 40000
		a.UsageJSON = `{"image_count":1}`
		a.ChargeDimensionsJSON = `[{"dimension":"image_count","units":"1","unit_quota":"40000","charged_quota":40000}]`
		if x.id == 3 {
			a.Status = "released"
			a.ChargedQuota = 0
			a.UsageJSON = `{"image_count":0,"delivery_failed":true}`
			a.ChargeDimensionsJSON = "[]"
		}
		s.Settlements = append(s.Settlements, a)
		s.Attempts = append(s.Attempts, Attempt{SettlementID: x.id, Attempt: 1, ChannelID: 16, CreatedAt: s.Ledgers[x.id].CreatedAt})
	}
	s.Referral.Entries = []ReferralLedgerEntry{referralEntry(1, "commission", 5000000, "2026-09-16T02:00:00Z", "2026-09-16T02:00:00Z"), referralEntry(2, "refund", -1000000, "2026-09-17T02:00:00Z", "2026-09-17T02:00:00Z")}
	f := facts()[:1]
	for _, ch := range []int{15, 16} {
		ref := "2026-09:15"
		if ch == 16 {
			ref = "2026-09:16"
		}
		f = append(f, Fact{ID: uint(ch), Kind: "cost", Ref: ref, Payload: Cost{Month: "2026-09", ChannelID: ch, Supplier: "fixture", Gross: "0.1", Refund: "0", Currency: "USDT", Rate: "1", Complete: true, Evidence: "fixture-" + ref}})
	}
	check := func(want string, quota int64) {
		a, b := calculate(t, s, f), calculate(t, s, f)
		require.Equal(t, a.KnownRevenue, b.KnownRevenue)
		require.Equal(t, want, a.KnownRevenue)
		require.Equal(t, quota, a.ChargedQuota)
		require.Equal(t, a.Referral, b.Referral)
		require.Equal(t, "5.000000", *a.Referral.Accrued)
		require.Equal(t, "-1.000000", *a.Referral.RefundReversal)
		require.Equal(t, "4.000000", *a.Referral.NetCommissionExpense)
		require.NotNil(t, a.Revenue)
		require.Equal(t, want, *a.Revenue)
		require.Empty(t, a.Issues)
	}
	check("1.000000", 525000)
	refund := ledger(6, 40000, 51975000, "supplier_refund", "r2", "supplier-refund:fixture")
	refund.CreatedAt = moment("2026-09-17T01:00:00Z")
	s.Ledgers = append(s.Ledgers, refund)
	check("0.923810", 485000)
}
