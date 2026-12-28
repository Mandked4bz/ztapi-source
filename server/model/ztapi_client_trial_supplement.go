package model

import (
	"fmt"
	"strings"

	"gorm.io/gorm"
)

const (
	ZTAPIClientTrialBatch       = "desktop-trial-20261216"
	trialExpandedQuota    int64 = 50_000_000
)

// Read the two immutable grants provisioned by Main. No WB provisioning path.
func verifiedTrialSupplement(tx *gorm.DB, p *ZTAPIClientTrial) (int, error) {
	if !p.awaitsPaidResult() || !workbenchHashPattern.MatchString(p.BatchSHA256) {
		return 0, ErrZTAPISettlementConflict
	}
	prefix := fmt.Sprintf("client-trial:%s:%d:", p.Batch, p.Slot)
	keys := []string{prefix + "grant", prefix + "grant-topup-20261228"}
	var entries []BalanceLedger
	err := tx.Model(&BalanceLedger{}).Select("balance_ledgers.*").
		Joins("JOIN admin_adjustment_fundings f ON f.ledger_id = balance_ledgers.id").
		Where("user_id = ? AND idempotency_key IN ? AND source_type = ? AND operator_id > 0", p.UserID, keys, BalanceLedgerSourceAdmin).
		Where("f.funding_class = ? AND f.requested_funding_class = ?", "free_grant", "free_grant").
		Order("balance_ledgers.id").Find(&entries).Error
	if err != nil {
		return 0, err
	}
	if len(entries) != 2 {
		return 0, ErrZTAPISettlementConflict
	}
	base, added := entries[0], entries[1]
	const seed = 5_000_000
	if base.IdempotencyKey != keys[0] || base.BalanceBefore != 0 || base.Delta != seed || base.BalanceAfter != seed ||
		added.IdempotencyKey != keys[1] || added.BalanceBefore != seed || added.Delta != trialExpandedQuota-seed ||
		added.BalanceAfter != trialExpandedQuota || added.Reason != "S-81.3 desktop trial supplemental free grant" {
		return 0, ErrZTAPISettlementConflict
	}
	for _, n := range []int{9, 10} {
		if digest, ok := strings.CutPrefix(added.RequestID, fmt.Sprintf("s813:%d:", n)); ok && p.Slot <= n && workbenchHashPattern.MatchString(digest) {
			return added.ID, nil
		}
	}
	return 0, ErrZTAPISettlementConflict
}
