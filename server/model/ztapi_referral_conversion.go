package model

import (
	"context"
	"fmt"
	"os"
	"strconv"
)

// Old ledger rows are immutable. The instant-availability rollout releases
// their remaining liabilities prospectively, without rewriting prior reports.
func ZTAPIReferralEffectiveAvailableAt(availableAt, asOf int64) int64 {
	epoch, err := strconv.ParseInt(os.Getenv("ZTAPI_REFERRAL_INSTANT_AT"), 10, 64)
	if err == nil && epoch > 0 && epoch <= asOf && availableAt > epoch {
		return epoch
	}
	return availableAt
}

func syncZTAPIReferralCreditCache(ctx context.Context, w ZTAPIReferralWithdrawal) error {
	if w.Status != "converted" || w.BalanceLedgerID <= 0 {
		return ErrZTAPIReferralConflict
	}
	if err := balanceLedgerCacheSync(w.UserID); err != nil {
		return fmt.Errorf("%w: referral conversion %d committed; retry same idempotency key", ErrBalanceLedgerCacheSync, w.ID)
	}
	db, err := referralDB(ctx)
	if err != nil {
		return err
	}
	return db.Model(&ZTAPIReferralWithdrawal{}).Where("id = ? AND status = ? AND balance_ledger_id = ?", w.ID, "converted", w.BalanceLedgerID).Update("cache_sync_pending", false).Error
}

func RetryZTAPIReferralCreditCache(ctx context.Context, limit int) error {
	if limit <= 0 || limit > 1000 {
		return ErrZTAPIReferralInvalid
	}
	db, err := referralDB(ctx)
	if err != nil {
		return err
	}
	var rows []ZTAPIReferralWithdrawal
	if err := db.Where("status = ? AND cache_sync_pending = ?", "converted", true).Order("id").Limit(limit).Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		if err := syncZTAPIReferralCreditCache(ctx, row); err != nil {
			return err
		}
	}
	return nil
}
