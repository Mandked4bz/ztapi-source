package model

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func haikuRoundingFixture(doubleRound bool) (ZTAPIRequestSettlement, xcloudSampleRequest) {
	row := ZTAPIRequestSettlement{PublicModel: "zt-claude-haiku-5.5", Status: ZTAPISettlementSettled, Dispatched: true, FinalAttempt: 1, ChargedQuota: 152, ReservedQuota: 1800,
		PriceSnapshotJSON:    `{"SourceModel":"claude-haiku-5-5","PricePolicy":"yunxin_b_tier_verified_20261210","AllowedChannelIDs":[4],"xcloud_cost_source_id":1904,"sale_multiplier":"1.0000000000","SaleUSD":{"input_tokens":"0.0637000000","output_tokens":"0.3182000000","cache_read":"0.0064000000","cache_write_5m":"0.0796000000","cache_write_1h":"0.1273000000"}}`,
		ChargeDimensionsJSON: `[{"dimension":"input_tokens","units":"4566","unit_quota":"0.03185","charged_quota":145},{"dimension":"output_tokens","units":"42","unit_quota":"0.1591","charged_quota":7}]`}
	sample := xcloudSampleRequest{SourceModel: "claude-haiku-5-5", ChannelID: 4, BillCount: 1, WireID: "fixture-wire", NetQuota: 152, BookedNetQuota: 152, CashMicroU: 239}
	if doubleRound {
		row.ChargedQuota, row.ReservedQuota = 198, 2650
		row.ChargeDimensionsJSON = `[{"dimension":"input_tokens","units":"6162","unit_quota":"0.03185","charged_quota":196},{"dimension":"output_tokens","units":"14","unit_quota":"0.1591","charged_quota":2}]`
		sample.NetQuota, sample.BookedNetQuota, sample.CashMicroU = 198, 198, 312
	}
	return row, sample
}

func TestHaikuExactRoundingProof(t *testing.T) {
	// Actual numeric shape from the settled Haiku request; no request content.
	row, sample := haikuRoundingFixture(false)
	require.False(t, xcloudSampleFloor(152, 239))
	require.True(t, haikuExactRoundingPass(row, sample))
	for _, tc := range []struct {
		name   string
		change func(*ZTAPIRequestSettlement, *xcloudSampleRequest)
	}{
		{"higher actual debit", func(_ *ZTAPIRequestSettlement, w *xcloudSampleRequest) { w.CashMicroU++ }},
		{"refund", func(s *ZTAPIRequestSettlement, _ *xcloudSampleRequest) { s.RefundedQuota = 1 }},
		{"debt", func(s *ZTAPIRequestSettlement, _ *xcloudSampleRequest) { s.ReservedQuota = 151 }},
		{"multi bill", func(_ *ZTAPIRequestSettlement, w *xcloudSampleRequest) { w.BillCount = 2 }},
		{"wrong unit rate", func(s *ZTAPIRequestSettlement, _ *xcloudSampleRequest) {
			s.ChargeDimensionsJSON = `[{"dimension":"input_tokens","units":"4566","unit_quota":"0.03184","charged_quota":145},{"dimension":"output_tokens","units":"42","unit_quota":"0.1591","charged_quota":7}]`
		}},
		{"true under-floor price", func(s *ZTAPIRequestSettlement, _ *xcloudSampleRequest) {
			s.PriceSnapshotJSON = `{"SourceModel":"claude-haiku-5-5","PricePolicy":"yunxin_b_tier_verified_20261210","AllowedChannelIDs":[4],"xcloud_cost_source_id":1904,"sale_multiplier":"1","SaleUSD":{"input_tokens":"0.0636","output_tokens":"0.3182","cache_read":"0.0064","cache_write_5m":"0.0796","cache_write_1h":"0.1273"}}`
			s.ChargeDimensionsJSON = `[{"dimension":"input_tokens","units":"4566","unit_quota":"0.0318","charged_quota":145},{"dimension":"output_tokens","units":"42","unit_quota":"0.1591","charged_quota":7}]`
		}},
		{"unpriced", func(s *ZTAPIRequestSettlement, _ *xcloudSampleRequest) { s.PriceSnapshotJSON = "{}" }},
		{"not settled", func(s *ZTAPIRequestSettlement, _ *xcloudSampleRequest) { s.Status = ZTAPISettlementPending }},
		{"other channel", func(_ *ZTAPIRequestSettlement, w *xcloudSampleRequest) { w.ChannelID = 8 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, w := row, sample
			tc.change(&r, &w)
			require.False(t, haikuExactRoundingPass(r, w))
		})
	}
}

func TestHaikuExactRoundingBothSides(t *testing.T) {
	// #32331: 198.4871 quota rounds down while 311.60 micro-U rounds up.
	row, w := haikuRoundingFixture(true)
	require.False(t, xcloudSampleFloor(198, 312))
	require.True(t, haikuExactRoundingPass(row, w))
	for _, debit := range []int64{313, 314} {
		changed := w
		changed.CashMicroU = debit
		require.False(t, haikuExactRoundingPass(row, changed))
	}
	for _, tc := range []struct {
		name, units  string
		booked, cash int64
		pass         bool
	}{
		{"integer loss", "30", 1, 2, false},
		{"positive but below five percent", "191", 6, 10, false},
		{"inclusive integer guard", "350", 11, 18, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, sample := row, w
			r.ChargedQuota, sample.NetQuota, sample.BookedNetQuota, sample.CashMicroU = tc.booked, tc.booked, tc.booked, tc.cash
			r.ChargeDimensionsJSON = `[{"dimension":"input_tokens","units":"` + tc.units + `","unit_quota":"0.03185","charged_quota":` + strconv.FormatInt(tc.booked, 10) + `}]`
			require.False(t, xcloudSampleFloor(tc.booked, tc.cash))
			require.Equal(t, tc.pass, haikuExactRoundingPass(r, sample))
		})
	}
}

// Exercise recovery through the actual polling transaction on a dedicated
// database. The settlement and ledger remain immutable.
func testHaikuRoundingRecovery(t *testing.T) {
	t.Run("27274", func(t *testing.T) { checkHaikuPollRecovery(t, false, 4566, 42) })
	t.Run("32331", func(t *testing.T) { checkHaikuPollRecovery(t, true, 6162, 14) })
}

func checkHaikuPollRecovery(t *testing.T, doubleRound bool, prompt, completion int) {
	expected, sample := haikuRoundingFixture(doubleRound)
	require.NoError(t, MigrateZTAPIXcloudSampleMargin(DB))
	const src = "claude-haiku-5-5"
	cred := strings.Repeat("a", 64)
	now := time.Now().UTC()
	const initial = 4000
	f := newCommercialMySQLFixture(t, DB, initial)
	require.NoError(t, DB.Model(&f.token).Update("remain_quota", initial).Error)
	var channel Channel
	if err := DB.Take(&channel, 4).Error; err != nil {
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		require.NoError(t, DB.Create(&Channel{Id: 4, Name: "haiku-rounding-fixture", Type: 1, Status: 1}).Error)
		t.Cleanup(func() { _ = DB.Delete(&Channel{}, 4).Error })
	}
	f.input.PublicModel = "zt-claude-haiku-5.5"
	f.input.PriceSnapshotJSON = expected.PriceSnapshotJSON
	f.input.ReservedQuota = expected.ReservedQuota
	row, err := BeginZTAPIRequestSettlement(f.input)
	require.NoError(t, err)
	require.NoError(t, DB.Create(&xcloudSampleRoute{SourceModel: src, ChannelID: 4, CredentialSHA256: cred, ObservedAt: now.Unix()}).Error)
	t.Cleanup(func() {
		for _, table := range []string{"ztapi_xcloud_sample_bills", "ztapi_xcloud_sample_wire_claims", "ztapi_xcloud_sample_requests"} {
			_ = DB.Exec("DELETE FROM "+table+" WHERE settlement_id = ?", row.ID).Error
		}
		_ = DB.Where("source_model = ? AND channel_id = ?", src, 4).Delete(&xcloudSampleRoute{}).Error
	})
	wire := "rounding-" + row.RequestID
	_, err = BeginZTAPIRequestAttempt(row.OperationID, 4, cred, "/v1/messages")
	require.NoError(t, err)
	require.NoError(t, RecordZTAPIRequestAttemptResponse(row.OperationID, 1, 4, 200, wire))
	require.NoError(t, RecordXcloudSampleWireID(DB, row.ID, 4, cred, wire))
	// Set up the already finalized numeric fixture with the normal service
	// transaction, then recreate the historical monitor's pause.
	dims := expected.ChargeDimensionsJSON
	evidence := ZTAPISettlementEvidence{FinalAttempt: 1, ConsumeLog: Log{Type: LogTypeConsume, UserId: row.UserID, TokenId: row.TokenID, RequestId: row.RequestID, ModelName: row.PublicModel, ChannelId: 4, CreatedAt: row.CreatedAt.Unix(), Quota: int(expected.ChargedQuota), PromptTokens: prompt, CompletionTokens: completion, UpstreamRequestId: wire}}
	_, err = FinalizeZTAPIRequestSettlementWithEvidence(row.OperationID, expected.ChargedQuota, `{}`, dims, evidence)
	require.NoError(t, err)
	bill := XcloudSampleDebit{CredentialSHA256: cred, BillID: ztapiSupplierRefundHash("xcloud/token-debit/v1\x00" + cred + "\x00" + wire), UpstreamRequestID: wire, SourceModel: src, Group: "claude-max", EvidenceSHA256: strings.Repeat("b", 64), CashMicroU: sample.CashMicroU}
	require.NoError(t, RecordXcloudSampleDebit(DB, bill))
	require.NoError(t, DB.Model(&xcloudSampleRequest{}).Where("settlement_id = ?", row.ID).Update("status", "below_floor").Error)
	require.NoError(t, DB.Model(&xcloudSampleRoute{}).Where("source_model = ? AND channel_id = ?", src, 4).Updates(map[string]any{"paused_settlement_id": row.ID, "paused_at": now.Unix()}).Error)
	var before ZTAPIRequestSettlement
	require.NoError(t, DB.Take(&before, row.ID).Error)
	readLedger := func() []BalanceLedger {
		var rows []BalanceLedger
		require.NoError(t, DB.Where("user_id = ?", row.UserID).Order("id").Find(&rows).Error)
		require.NotEmpty(t, rows)
		return rows
	}
	ledgers := readLedger()
	require.NoError(t, ObserveXcloudSamplePoll(DB, src, 4, cred, time.Now().UTC()))
	require.NoError(t, ObserveXcloudSamplePoll(DB, src, 4, cred, time.Now().UTC()))
	var route xcloudSampleRoute
	require.NoError(t, DB.Where("source_model = ? AND channel_id = ?", src, 4).Take(&route).Error)
	require.Zero(t, route.PausedSettlementID)
	require.Zero(t, route.PausedAt)
	var w xcloudSampleRequest
	require.NoError(t, DB.Take(&w, row.ID).Error)
	require.Equal(t, "pass", w.Status)
	require.EqualValues(t, expected.ChargedQuota, w.NetQuota)
	require.EqualValues(t, sample.CashMicroU, w.CashMicroU)
	var after ZTAPIRequestSettlement
	require.NoError(t, DB.Take(&after, row.ID).Error)
	require.EqualValues(t, expected.ChargedQuota, after.ChargedQuota)
	require.Equal(t, before, after)
	require.Equal(t, ledgers, readLedger())
	remaining := initial - int(expected.ChargedQuota)
	assertZTAPISettlementBalances(t, DB, after, remaining, remaining)
}
