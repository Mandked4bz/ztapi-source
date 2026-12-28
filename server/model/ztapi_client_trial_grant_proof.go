package model

import (
	"fmt"
	"strings"

	"gorm.io/gorm"
)

const (
	trialSeedQuota     int64 = 5_000_000
	trialExpandedQuota int64 = 50_000_000
	trialTopUpReason         = "S-81.3 desktop trial supplemental free grant"
	trialRetireReason        = "S-81.3 unused desktop trial free grant reversal"
)

func trialRegrantKey(slot int, retire bool) string {
	action := "grant-topup"
	if retire {
		action = "retire"
	}
	return fmt.Sprintf("client-trial:%s:%d:%s-20261228", ZTAPIClientTrialBatch, slot, action)
}

func verifiedTrialGrantEntry(tx *gorm.DB, p *ZTAPIClientTrial, key string, before, after int64) (BalanceLedger, error) {
	var entry BalanceLedger
	if err := tx.Where("idempotency_key = ?", key).Take(&entry).Error; err != nil {
		return entry, err
	}
	if entry.UserID != p.UserID || entry.OperatorID <= 0 || entry.IdempotencyKey != key ||
		entry.SourceType != BalanceLedgerSourceAdmin || entry.Delta != after-before ||
		entry.BalanceBefore != before || entry.BalanceAfter != after {
		return entry, errZTAPIClientTrialBatchConflict
	}
	funding, err := getAdjustmentFunding(tx, entry.ID)
	if err != nil {
		return entry, err
	}
	if funding.FundingClass != FundingFreeGrant || funding.RequestedFundingClass != FundingFreeGrant {
		return entry, errZTAPIClientTrialBatchConflict
	}
	return entry, nil
}

// A larger policy value or a similarly named adjustment alone is not authority
// to recover a user's other credits. Require both original and supplemental proof.
func verifiedTrialSupplement(tx *gorm.DB, p *ZTAPIClientTrial) (int, error) {
	if p.Batch != ZTAPIClientTrialBatch || !trialBatchDigestPattern.MatchString(p.BatchSHA256) ||
		p.Slot < 1 || p.Slot > 10 || p.GrantQuota != trialExpandedQuota {
		return 0, errZTAPIClientTrialBatchConflict
	}
	base, err := verifiedTrialGrantEntry(tx, p, trialGrantKey(p.Batch, p.Slot), 0, trialSeedQuota)
	if err != nil {
		return 0, err
	}
	added, err := verifiedTrialGrantEntry(tx, p, trialRegrantKey(p.Slot, false), trialSeedQuota, trialExpandedQuota)
	if err != nil {
		return 0, err
	}
	if added.ID <= base.ID || added.Reason != trialTopUpReason {
		return 0, errZTAPIClientTrialBatchConflict
	}
	for _, n := range []int{9, 10} {
		prefix := fmt.Sprintf("s813:%d:", n)
		if digest, ok := strings.CutPrefix(added.RequestID, prefix); ok && p.Slot <= n && trialBatchDigestPattern.MatchString(digest) {
			return added.ID, nil
		}
	}
	return 0, errZTAPIClientTrialBatchConflict
}
