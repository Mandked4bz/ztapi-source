package model

import (
	"math"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// The legacy Haiku publication rounds the order to the nearest quota. A
// rounding exception requires the exact frozen bucket prices, independently
// observed cash, and a fully funded, unrefunded charge. It is not a blanket
// one-quota or percentage tolerance on the actual cash margin.
func haikuExactRoundingPass(s ZTAPIRequestSettlement, w xcloudSampleRequest) bool {
	if s.PublicModel != "zt-claude-haiku-5.5" || w.SourceModel != "claude-haiku-5-5" || w.ChannelID != 4 || w.BillCount != 1 || w.WireID == "" ||
		s.Status != ZTAPISettlementSettled || !s.Dispatched || s.FinalAttempt != 1 || s.RefundedQuota != 0 ||
		s.ChargedQuota <= 0 || s.ChargedQuota > s.ReservedQuota || w.NetQuota != s.ChargedQuota ||
		w.BookedNetQuota != s.ChargedQuota || w.CashMicroU <= 0 || xcloudSampleFloor(w.NetQuota, w.CashMicroU) {
		return false
	}
	var snap struct {
		SourceModel       string
		PricePolicy       string
		AllowedChannelIDs []int
		SaleUSD           map[string]string
		CostSourceID      int64  `json:"xcloud_cost_source_id"`
		Multiplier        string `json:"sale_multiplier"`
	}
	if common.UnmarshalJsonStr(s.PriceSnapshotJSON, &snap) != nil || snap.SourceModel != w.SourceModel ||
		snap.PricePolicy != "yunxin_b_tier_verified_20261210" || snap.CostSourceID != 1904 ||
		len(snap.AllowedChannelIDs) != 1 || snap.AllowedChannelIDs[0] != 4 || !ztapiSameDecimal(snap.Multiplier, "1") {
		return false
	}
	quotes, _, _, err := ztapiXcloudSourceQuotes20261128(w.SourceModel, "claude-max")
	if err != nil || len(quotes) != 1 || quotes[0].MinInputTokens != 0 || quotes[0].MaxInputTokens != 0 ||
		len(snap.SaleUSD) != len(quotes[0].CashRates) {
		return false
	}
	rates := map[string]decimal.Decimal{}
	eleven, seven := decimal.NewFromInt(11), decimal.NewFromInt(7)
	for dim, cost := range quotes[0].CashRates {
		p, err := decimal.NewFromString(snap.SaleUSD[dim])
		if err != nil || !p.IsPositive() || p.Mul(decimal.New(5, -1)).Mul(eleven).LessThan(cost.Mul(seven)) {
			return false
		}
		rates[dim] = p.Mul(decimal.New(5, -1))
	}
	var dims []ZTAPISupplierRefundDimension
	if common.UnmarshalJsonStr(s.ChargeDimensionsJSON, &dims) != nil || len(dims) == 0 || len(dims) > len(rates) {
		return false
	}
	exact, cash := decimal.Zero, decimal.Zero
	var booked int64
	for _, d := range dims {
		rate, ok := rates[d.Dimension]
		n, err := strconv.ParseInt(d.Units, 10, 64)
		unit, ue := decimal.NewFromString(d.UnitQuota)
		if !ok || err != nil || n <= 0 || n > math.MaxInt32 || ue != nil || !unit.Equal(rate) ||
			d.OrderRoundingQuota != 0 || d.ChargedQuota < 0 || d.ChargedQuota > math.MaxInt32 {
			return false
		}
		delete(rates, d.Dimension)
		amount := rate.Mul(decimal.NewFromInt(n))
		if d.ChargedQuota < amount.Floor().IntPart() || d.ChargedQuota > amount.Ceil().IntPart() {
			return false
		}
		exact = exact.Add(amount)
		cash = cash.Add(quotes[0].CashRates[d.Dimension].Mul(decimal.NewFromInt(n)))
		booked += d.ChargedQuota
	}
	// Compare like with like: exact prices on both sides, then the actual
	// integer cash floor. Rounding must never excuse an unexplained debit.
	charged, debited := decimal.NewFromInt(booked), decimal.NewFromInt(w.CashMicroU)
	return booked == s.ChargedQuota && exact.Round(0).Equal(charged) &&
		cash.Round(0).Equal(debited) &&
		exact.Mul(eleven).GreaterThanOrEqual(cash.Mul(seven)) &&
		charged.Mul(decimal.NewFromInt(18)).GreaterThanOrEqual(debited.Mul(eleven))
}

// Caller holds the credential-specific route lock. Corroborate the only
// debit against the stored sample; no changes to the historical settlement.
func haikuSampleRoundingPass(tx *gorm.DB, w xcloudSampleRequest) bool {
	if w.SourceModel != "claude-haiku-5-5" || w.ChannelID != 4 || w.BillCount != 1 {
		return false
	}
	var s ZTAPIRequestSettlement
	if tx.Select("id", "public_model", "status", "dispatched", "final_attempt", "reserved_quota", "charged_quota", "refunded_quota", "price_snapshot_json", "charge_dimensions_json").Take(&s, w.SettlementID).Error != nil ||
		!haikuExactRoundingPass(s, w) {
		return false
	}
	var bills []xcloudSampleBill
	if tx.Where("settlement_id = ?", w.SettlementID).Limit(2).Find(&bills).Error != nil || len(bills) != 1 {
		return false
	}
	b := bills[0]
	var n int64
	if err := tx.Model(&xcloudSampleRequest{}).Where("wire_id = ?", w.WireID).Count(&n).Error; err != nil || n != 1 {
		return false
	}
	return b.CredentialSHA256 == w.CredentialSHA256 && b.UpstreamRequestID == w.WireID &&
		b.SourceModel == w.SourceModel && b.Group == "claude-max" && b.CashMicroU == w.CashMicroU &&
		b.BillID == ztapiSupplierRefundHash("xcloud/token-debit/v1\x00"+b.CredentialSHA256+"\x00"+b.UpstreamRequestID) &&
		ztapiSupplierSHA256Pattern.MatchString(b.EvidenceSHA256)
}

// Only the exact rounding pause can be cleared, never a real loss or another
// paused sample. Re-read with the route lock held and keep other pauses sticky.
func recoverHaikuRoundingPause(tx *gorm.DB, r *xcloudSampleRoute) (uint, error) {
	if r.SourceModel != "claude-haiku-5-5" || r.ChannelID != 4 || r.PausedSettlementID == 0 {
		return 0, nil
	}
	var w xcloudSampleRequest
	if err := tx.Take(&w, r.PausedSettlementID).Error; err != nil {
		return 0, err
	}
	if w.SourceModel != r.SourceModel || w.ChannelID != r.ChannelID || w.CredentialSHA256 != r.CredentialSHA256 ||
		(w.Status != "below_floor" && w.Status != "pass") || !haikuSampleRoundingPass(tx, w) {
		return 0, nil
	}
	var others int64
	if err := tx.Model(&xcloudSampleRequest{}).Where("source_model = ? AND channel_id = ? AND status = ? AND settlement_id <> ?", r.SourceModel, r.ChannelID, "below_floor", w.SettlementID).Count(&others).Error; err != nil {
		return 0, err
	}
	if others != 0 {
		return 0, nil
	}
	if err := tx.Model(&w).Update("status", "pass").Error; err != nil {
		return 0, err
	}
	r.PausedSettlementID, r.PausedAt = 0, 0
	if err := tx.Save(r).Error; err != nil {
		return 0, err
	}
	return w.SettlementID, nil
}
