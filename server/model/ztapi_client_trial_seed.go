package model

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

const (
	ZTAPIClientTrialBatch     = "desktop-trial-20261216"
	ZTAPIClientTrialBatchSize = 100
	ZTAPIClientTrialFaceValue = 10
	ZTAPIClientTrialModelList = ztapiClientTrialModels
)

var (
	trialBatchDigestPattern          = regexp.MustCompile(`^[a-f0-9]{64}$`)
	trialPasswordHashPattern         = regexp.MustCompile(`^\$argon2id\$v=19\$m=65536,t=3,p=2\$[A-Za-z0-9+/]{22}\$[A-Za-z0-9+/]{43}$`)
	trialUsernameSuffixPattern       = regexp.MustCompile(`^[a-f0-9]{7}$`)
	errZTAPIClientTrialInvalidBatch  = errors.New("invalid desktop trial batch")
	errZTAPIClientTrialBatchConflict = errors.New("desktop trial batch differs from the recorded batch")
)

type ZTAPIClientTrialSeedAccount struct {
	Username     string `json:"username"`
	PasswordHash string `json:"password_hash"`
}

type ZTAPIClientTrialSeedReceipt struct {
	Accounts    int    `json:"accounts"`
	Created     int    `json:"created"`
	GrantQuota  int64  `json:"grant_quota_per_account"`
	BatchSHA256 string `json:"batch_sha256"`
}

func trialGrantKey(batch string, slot int) string {
	return fmt.Sprintf("client-trial:%s:%d:grant", batch, slot)
}

func SeedZTAPIClientTrialBatch(operatorID int, digest string, accounts []ZTAPIClientTrialSeedAccount) (ZTAPIClientTrialSeedReceipt, error) {
	var receipt ZTAPIClientTrialSeedReceipt
	value := float64(ZTAPIClientTrialFaceValue) * common.QuotaPerUnit
	if !ztapiTrialEnabled() || operatorID < 1 || len(accounts) != ZTAPIClientTrialBatchSize ||
		!trialBatchDigestPattern.MatchString(digest) || !(value > 0 && value <= float64(maxBalanceLedgerQuota)) || math.Trunc(value) != value {
		return receipt, errZTAPIClientTrialInvalidBatch
	}
	for i, account := range accounts {
		prefix := fmt.Sprintf("zt_trial_%03d_", i+1)
		if len(account.Username) != len(prefix)+7 || account.Username[:len(prefix)] != prefix ||
			!trialUsernameSuffixPattern.MatchString(account.Username[len(prefix):]) ||
			!trialPasswordHashPattern.MatchString(account.PasswordHash) {
			return receipt, errZTAPIClientTrialInvalidBatch
		}
	}
	quota := int64(value)
	var added int
	err := ztapiSettlementTransaction(func(tx *gorm.DB) error {
		operator, err := lockZTAPIUser(tx, operatorID)
		if err != nil {
			return err
		}
		if operator.Role != common.RoleRootUser || operator.Status != common.UserStatusEnabled {
			return ErrAdminUserForbidden
		}
		var existing []ZTAPIClientTrial
		if err := tx.Where("batch = ?", ZTAPIClientTrialBatch).Order("slot").Find(&existing).Error; err != nil {
			return err
		}
		if len(existing) > 0 {
			if len(existing) != len(accounts) {
				return errZTAPIClientTrialBatchConflict
			}
			for i, trial := range existing {
				var owner User
				if trial.BatchSHA256 != digest || trial.Slot != i+1 ||
					tx.Unscoped().Select("id", "username").First(&owner, trial.UserID).Error != nil || owner.Username != accounts[i].Username {
					return errZTAPIClientTrialBatchConflict
				}
				if trial.GrantQuota != quota {
					if _, err := verifiedTrialSupplement(tx, &trial); err != nil || quota != trialSeedQuota {
						return errZTAPIClientTrialBatchConflict
					}
					continue
				}
				var ledger BalanceLedger
				if err := tx.Where("idempotency_key = ? AND user_id = ? AND delta = ? AND source_type = ?",
					trialGrantKey(trial.Batch, trial.Slot), owner.Id, quota, BalanceLedgerSourceAdmin).Take(&ledger).Error; err != nil {
					return errZTAPIClientTrialBatchConflict
				}
				if funding, err := getAdjustmentFunding(tx, ledger.ID); err != nil || funding.FundingClass != FundingFreeGrant {
					return errZTAPIClientTrialBatchConflict
				}
			}
			return nil
		}
		for i, account := range accounts {
			user := User{Username: account.Username, DisplayName: account.Username, Password: account.PasswordHash,
				Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default"}
			// NULL, not an empty string, permits multiple accounts with no invitation code.
			if err := tx.Omit("AffCode").Create(&user).Error; err != nil {
				return errZTAPIClientTrialBatchConflict
			}
			policy := ZTAPIClientTrial{UserID: user.Id, Batch: ZTAPIClientTrialBatch, BatchSHA256: digest, Slot: i + 1,
				AllowedModels: ztapiClientTrialModels, WorkbenchClientOnly: true, GrantQuota: quota, CacheSyncPending: true}
			if err := tx.Create(&policy).Error; err != nil {
				return err
			}
			entry := BalanceLedger{UserID: user.Id, OperatorID: operator.Id, Delta: quota, BalanceBefore: 0, BalanceAfter: quota,
				Reason: "desktop client trial grant", IdempotencyKey: trialGrantKey(policy.Batch, policy.Slot),
				SourceType: BalanceLedgerSourceAdmin, CreatedAt: time.Now().UTC()}
			if err := tx.Create(&entry).Error; err != nil {
				return err
			}
			if err := tx.Create(&AdminAdjustmentFunding{LedgerID: entry.ID, FundingClass: FundingFreeGrant, RequestedFundingClass: FundingFreeGrant}).Error; err != nil {
				return err
			}
			res := tx.Model(&user).Where("quota = 0").Updates(balanceLedgerUserUpdates(user, entry.BalanceAfter, false))
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return errZTAPIClientTrialBatchConflict
			}
			added++
		}
		return nil
	})
	if err != nil {
		return receipt, err
	}
	return ZTAPIClientTrialSeedReceipt{Accounts: len(accounts), Created: added, GrantQuota: quota, BatchSHA256: digest}, nil
}
