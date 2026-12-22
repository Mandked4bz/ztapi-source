package model

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestHaikuExactRoundingProof(t *testing.T) {
	// Actual numeric shape from the settled Haiku request; no request content.
	row := ZTAPIRequestSettlement{PublicModel: "zt-claude-haiku-5.5", Status: ZTAPISettlementSettled, Dispatched: true, FinalAttempt: 1, ChargedQuota: 152, ReservedQuota: 1800,
		PriceSnapshotJSON:    `{"SourceModel":"claude-haiku-5-5","PricePolicy":"yunxin_b_tier_verified_20261210","AllowedChannelIDs":[4],"xcloud_cost_source_id":1904,"sale_multiplier":"1.0000000000","SaleUSD":{"input_tokens":"0.0637000000","output_tokens":"0.3182000000","cache_read":"0.0064000000","cache_write_5m":"0.0796000000","cache_write_1h":"0.1273000000"}}`,
		ChargeDimensionsJSON: `[{"dimension":"input_tokens","units":"4566","unit_quota":"0.03185","charged_quota":145},{"dimension":"output_tokens","units":"42","unit_quota":"0.1591","charged_quota":7}]`}
	sample := xcloudSampleRequest{SourceModel: "claude-haiku-5-5", ChannelID: 4, BillCount: 1, WireID: "fixture-wire", NetQuota: 152, BookedNetQuota: 152, CashMicroU: 239}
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

// Exercise recovery through the actual polling transaction on a dedicated
// database. The settlement and ledger remain immutable.
func testHaikuRoundingRecovery(t *testing.T) {
	require.NoError(t, MigrateZTAPIXcloudSampleMargin(DB))
	const src = "claude-haiku-5-5"
	cred := strings.Repeat("a", 64)
	now := time.Now().UTC()
	f := newCommercialMySQLFixture(t, DB, 2000)
	var channel Channel
	if err := DB.Take(&channel, 4).Error; err != nil {
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		require.NoError(t, DB.Create(&Channel{Id: 4, Name: "haiku-rounding-fixture", Type: 1, Status: 1}).Error)
		t.Cleanup(func() { _ = DB.Delete(&Channel{}, 4).Error })
	}
	f.input.PublicModel = "zt-claude-haiku-5.5"
	f.input.PriceSnapshotJSON = `{"SourceModel":"claude-haiku-5-5","PricePolicy":"yunxin_b_tier_verified_20261210","AllowedChannelIDs":[4],"xcloud_cost_source_id":1904,"sale_multiplier":"1","SaleUSD":{"input_tokens":"0.0637","output_tokens":"0.3182","cache_read":"0.0064","cache_write_5m":"0.0796","cache_write_1h":"0.1273"}}`
	f.input.ReservedQuota = 900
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
	dims := `[{"dimension":"input_tokens","units":"4566","unit_quota":"0.03185","charged_quota":145},{"dimension":"output_tokens","units":"42","unit_quota":"0.1591","charged_quota":7}]`
	evidence := ZTAPISettlementEvidence{FinalAttempt: 1, ConsumeLog: Log{Type: LogTypeConsume, UserId: row.UserID, TokenId: row.TokenID, RequestId: row.RequestID, ModelName: row.PublicModel, ChannelId: 4, CreatedAt: row.CreatedAt.Unix(), Quota: 152, PromptTokens: 4566, CompletionTokens: 42, UpstreamRequestId: wire}}
	_, err = FinalizeZTAPIRequestSettlementWithEvidence(row.OperationID, 152, `{}`, dims, evidence)
	require.NoError(t, err)
	bill := XcloudSampleDebit{CredentialSHA256: cred, BillID: ztapiSupplierRefundHash("xcloud/token-debit/v1\x00" + cred + "\x00" + wire), UpstreamRequestID: wire, SourceModel: src, Group: "claude-max", EvidenceSHA256: strings.Repeat("b", 64), CashMicroU: 239}
	require.NoError(t, RecordXcloudSampleDebit(DB, bill))
	require.NoError(t, DB.Model(&xcloudSampleRequest{}).Where("settlement_id = ?", row.ID).Update("status", "below_floor").Error)
	require.NoError(t, DB.Model(&xcloudSampleRoute{}).Where("source_model = ? AND channel_id = ?", src, 4).Updates(map[string]any{"paused_settlement_id": row.ID, "paused_at": now.Unix()}).Error)
	require.NoError(t, ObserveXcloudSamplePoll(DB, src, 4, cred, time.Now().UTC()))
	var route xcloudSampleRoute
	require.NoError(t, DB.Where("source_model = ? AND channel_id = ?", src, 4).Take(&route).Error)
	require.Zero(t, route.PausedSettlementID)
	var w xcloudSampleRequest
	require.NoError(t, DB.Take(&w, row.ID).Error)
	require.Equal(t, "pass", w.Status)
	require.EqualValues(t, 152, w.NetQuota)
	var after ZTAPIRequestSettlement
	require.NoError(t, DB.Take(&after, row.ID).Error)
	require.EqualValues(t, 152, after.ChargedQuota)
	assertZTAPISettlementBalances(t, DB, after, 1848, 848)
}
