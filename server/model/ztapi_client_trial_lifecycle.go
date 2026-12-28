package model

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const ztapiClientTrialRecoverySource = "client_trial_expiry"

// Only the confirmed payment transactions call this, after locking and crediting the user.
func promoteZTAPIClientTrialTx(tx *gorm.DB, userID int, now time.Time) error {
	p, err := ztapiTrialPolicy(tx, userID, true)
	if err != nil || p == nil {
		return err
	}
	return tx.Model(p).Updates(map[string]any{
		"workbench_client_only": false, "allowed_models": "", "expires_at": nil, "promoted_at": now.UTC(),
	}).Error
}

func SweepExpiredZTAPIClientTrials(now time.Time, limit int) error {
	if !ztapiTrialEnabled() || !common.IsMasterNode || limit < 1 {
		return nil
	}
	limit = min(limit, 100)
	var ids []int
	// Filter blocked users before the limit so old unresolved holds do not starve later accounts.
	if err := DB.Model(&ZTAPIClientTrial{}).
		Where("promoted_at IS NULL AND recovered_at IS NULL AND expires_at <= ?", now).
		Where("NOT EXISTS (SELECT 1 FROM ztapi_request_settlements s WHERE s.user_id = ztapi_client_trials.user_id AND s.status IN ?)",
			[]string{ZTAPISettlementReserved, ZTAPISettlementPending}).
		Order("expires_at, user_id").Limit(limit).Pluck("user_id", &ids).Error; err != nil {
		return err
	}
	var result error
	for _, id := range ids {
		result = errors.Join(result, recoverZTAPIClientTrial(id, now))
	}
	ids = nil
	if err := DB.Model(&ZTAPIClientTrial{}).Where("cache_sync_pending = ?", true).Order("user_id").Limit(limit).Pluck("user_id", &ids).Error; err != nil {
		return errors.Join(result, err)
	}
	for _, id := range ids {
		if err := balanceLedgerCacheSync(id); err != nil {
			result = errors.Join(result, ErrBalanceLedgerCacheSync)
			continue
		}
		result = errors.Join(result, DB.Model(&ZTAPIClientTrial{}).Where("user_id = ?", id).Update("cache_sync_pending", false).Error)
	}
	return result
}

func recoverZTAPIClientTrial(userID int, now time.Time) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		user, err := lockZTAPIUser(tx, userID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		p, err := ztapiTrialPolicy(tx, userID, true)
		if err != nil || p == nil {
			return err
		}
		if p.RecoveredAt != nil || p.ExpiresAt == nil || now.Before(*p.ExpiresAt) {
			return nil
		}
		// Do not lock request rows while holding the user lock: dispatch and
		// settlement already take those locks in the opposite order.
		var open int64
		if err := tx.Model(&ZTAPIRequestSettlement{}).Where("user_id = ? AND status IN ?", userID,
			[]string{ZTAPISettlementReserved, ZTAPISettlementPending}).Count(&open).Error; err != nil || open != 0 {
			return err
		}
		// Exclude only proven trial grants and normal hold returns.
		credits := tx.Model(&BalanceLedger{}).Where("user_id = ? AND delta > 0 AND source_type NOT IN ? AND idempotency_key <> ?", userID,
			[]string{BalanceLedgerSourceUsageReservation, BalanceLedgerSourceUsageSettlement}, trialGrantKey(p.Batch, p.Slot))
		if p.Batch == ZTAPIClientTrialBatch && p.GrantQuota > trialSeedQuota {
			supplementID, err := verifiedTrialSupplement(tx, p)
			if err != nil {
				return err
			}
			credits = credits.Where("id <> ?", supplementID)
		}
		var protected int64
		if err := credits.Select("COALESCE(SUM(delta), 0)").Scan(&protected).Error; err != nil {
			return err
		}
		recoverQuota := max(int64(0), min(p.GrantQuota, int64(user.Quota)-protected))
		if recoverQuota > 0 {
			if _, err := ztapiSettlementWalletDeltaTx(tx, user, -recoverQuota, "", fmt.Sprintf("client-trial:expire:%d", userID),
				"expired desktop trial credit recovery", ztapiClientTrialRecoverySource, false); err != nil {
				return err
			}
		}
		return tx.Model(p).Updates(map[string]any{"recovered_at": now.UTC(), "cache_sync_pending": recoverQuota > 0}).Error
	}, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
}
