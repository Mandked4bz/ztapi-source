package model

import (
	"context"
	"database/sql"
	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type ZTAPIReferralRiskProfile struct {
	Invitees         int64  `json:"invitees"`
	USDTPrincipalU   string `json:"usdt_principal_u"`
	AlipayPrincipalU string `json:"alipay_principal_u"`
	ConsumedU        string `json:"consumed_u"`
	LastPaidAt       int64  `json:"last_paid_at"`
	RefundDisputes   int64  `json:"refund_disputes"`
}

// Aggregate each source separately so a customer with many payments and
// settlements cannot multiply either side of the risk profile through a join.
func ReadZTAPIReferralRiskProfile(ctx context.Context, inviter int) (ZTAPIReferralRiskProfile, error) {
	out := ZTAPIReferralRiskProfile{}
	db, err := referralDB(ctx)
	if err != nil || inviter <= 0 {
		return out, ErrZTAPIReferralInvalid
	}
	err = db.Transaction(func(tx *gorm.DB) error {
		ids := tx.Model(&ZTAPIReferralBinding{}).Select("user_id").Where("inviter_id = ?", inviter)
		if err := tx.Model(&ZTAPIReferralBinding{}).Where("inviter_id = ?", inviter).Count(&out.Invitees).Error; err != nil {
			return err
		}
		var usdt struct{ Principal, Latest int64 }
		if err := tx.Model(&USDTTopUpOrder{}).Select("COALESCE(SUM(credit_units),0) AS principal, COALESCE(MAX(settled_at),0) AS latest").Where("user_id IN (?) AND settled_at IS NOT NULL AND settled_at > 0 AND top_up_id IS NOT NULL", ids).Scan(&usdt).Error; err != nil {
			return err
		}
		var cny struct{ Principal, Latest int64 }
		if err := tx.Model(&CNYTopUpOrder{}).Select("COALESCE(SUM(quota),0) AS principal, COALESCE(MAX(paid_at),0) AS latest").Where("user_id IN (?) AND method = ? AND paid_at > 0 AND provider_trade_no IS NOT NULL AND state IN ?", ids, "alipay", []string{CNYTopUpPaid, CNYTopUpRefundHold, CNYTopUpRefunded}).Scan(&cny).Error; err != nil {
			return err
		}
		var consumed int64
		if err := tx.Model(&ZTAPIRequestSettlement{}).Select("COALESCE(SUM(charged_quota),0)").Where("user_id IN (?) AND status = ?", ids, ZTAPISettlementSettled).Scan(&consumed).Error; err != nil {
			return err
		}
		if err := tx.Model(&CNYTopUpOrder{}).Where("user_id IN (?) AND state IN ?", ids, []string{CNYTopUpRefundHold, CNYTopUpRefunded}).Count(&out.RefundDisputes).Error; err != nil {
			return err
		}
		var usdtDisputes int64
		if err := tx.Model(&ZTAPIReferralCommission{}).Where("user_id = ? AND cny_order_id IS NULL AND refunded_principal_micros > 0", inviter).Count(&usdtDisputes).Error; err != nil {
			return err
		}
		out.RefundDisputes += usdtDisputes
		unit := decimal.NewFromFloat(common.QuotaPerUnit)
		out.USDTPrincipalU = decimal.NewFromInt(usdt.Principal).StringFixed(6)
		out.AlipayPrincipalU = decimal.NewFromInt(cny.Principal).DivRound(unit, 6).StringFixed(6)
		out.ConsumedU = decimal.NewFromInt(consumed).DivRound(unit, 6).StringFixed(6)
		out.LastPaidAt = max(usdt.Latest, cny.Latest)
		return nil
	}, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	return out, err
}
