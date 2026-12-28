package model

import (
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The approval digest is an audit reference, NOT authentication or authorization.
type trialRegrantPlan struct {
	OperatorID                  int
	BatchSHA256, ApprovalSHA256 string
	OwnerBySlot                 [ZTAPIClientTrialBatchSize]int
	Seats                       int
	CapQuota                    int64
}

type trialRegrantReceipt struct {
	Retired, Expanded int
	NetQuota          int64
	Applied           bool
}

func (a trialRegrantPlan) validate() error {
	if !ztapiTrialEnabled() || common.QuotaPerUnit != 500_000 || a.OperatorID <= 0 ||
		!trialBatchDigestPattern.MatchString(a.BatchSHA256) || !trialBatchDigestPattern.MatchString(a.ApprovalSHA256) ||
		a.ApprovalSHA256 == a.BatchSHA256 ||
		!(a.Seats == 9 && a.CapQuota == 500_000_000 || a.Seats == 10 && a.CapQuota == 510_000_000) {
		return errZTAPIClientTrialInvalidBatch
	}
	seen := map[int]bool{a.OperatorID: true}
	for i, id := range a.OwnerBySlot {
		if id <= 0 || seen[id] || id == 107 || (i < 98 && (id == 402 || id == 403)) {
			return errZTAPIClientTrialInvalidBatch
		}
		seen[id] = true
	}
	return nil
}

func (a trialRegrantPlan) adjustment(p ZTAPIClientTrial) (BalanceAdjustment, bool) {
	b := BalanceAdjustment{
		UserID: p.UserID, OperatorID: a.OperatorID, adminOperatorRole: common.RoleRootUser,
		RequestID:  fmt.Sprintf("s813:%d:%s", a.Seats, a.ApprovalSHA256),
		SourceType: BalanceLedgerSourceAdmin, FundingClass: FundingFreeGrant,
	}
	switch {
	case p.Slot >= 11 && p.Slot <= 98:
		b.Delta, b.Reason = -trialSeedQuota, trialRetireReason
	case p.Slot >= 1 && p.Slot <= a.Seats:
		b.Delta, b.Reason = trialExpandedQuota-trialSeedQuota, trialTopUpReason
	default:
		return BalanceAdjustment{}, false
	}
	b.IdempotencyKey = trialRegrantKey(p.Slot, b.Delta < 0)
	return b, true
}

// Take the user locks before the first consistent read. A waiting concurrent
// run must see the winner's ledgers, even under InnoDB REPEATABLE READ.
func (a trialRegrantPlan) lockBatch(tx *gorm.DB) ([]ZTAPIClientTrial, error) {
	var root User
	lock := clause.Locking{Strength: "UPDATE"}
	if err := tx.Clauses(lock).Select("id", "role", "status").First(&root, a.OperatorID).Error; err != nil {
		return nil, err
	}
	if root.Role != common.RoleRootUser || root.Status != common.UserStatusEnabled {
		return nil, ErrAdminUserForbidden
	}
	var owners []User
	if err := tx.Clauses(lock).Select("id").Where("id IN ?", a.OwnerBySlot[:]).Order("id").Find(&owners).Error; err != nil {
		return nil, err
	}
	var policies []ZTAPIClientTrial
	if err := tx.Clauses(lock).Where("batch = ?", ZTAPIClientTrialBatch).Order("slot").Find(&policies).Error; err != nil {
		return nil, err
	}
	if len(owners) != len(a.OwnerBySlot) || len(policies) != len(a.OwnerBySlot) {
		return nil, errZTAPIClientTrialBatchConflict
	}
	for i, p := range policies {
		if p.Slot != i+1 || p.Batch != ZTAPIClientTrialBatch || p.BatchSHA256 != a.BatchSHA256 || p.UserID != a.OwnerBySlot[i] {
			return nil, errZTAPIClientTrialBatchConflict
		}
	}
	return policies, nil
}

// Check the two complete key sets, including the seats that MUST be absent.
// Never turn a partial replay or an earlier nine-seat decision into a new grant.
func (a trialRegrantPlan) verifyEntries(tx *gorm.DB, policies []ZTAPIClientTrial) (trialRegrantReceipt, error) {
	var r trialRegrantReceipt
	var keys []string
	for _, p := range policies {
		keys = append(keys, trialRegrantKey(p.Slot, false), trialRegrantKey(p.Slot, true))
	}
	var count int64
	if err := tx.Model(&BalanceLedger{}).Where("idempotency_key IN ?", keys).Count(&count).Error; err != nil {
		return r, err
	}
	if count != 0 && count != int64(88+a.Seats) {
		return r, errZTAPIClientTrialBatchConflict
	}
	for _, p := range policies {
		seed, err := verifiedTrialGrantEntry(tx, &p, trialGrantKey(p.Batch, p.Slot), 0, trialSeedQuota)
		if err != nil {
			return r, err
		}
		r.NetQuota += seed.Delta
		b, change := a.adjustment(p)
		if count == 0 || !change {
			if p.GrantQuota != trialSeedQuota {
				return r, errZTAPIClientTrialBatchConflict
			}
			continue
		}
		entry, err := verifiedTrialGrantEntry(tx, &p, b.IdempotencyKey, trialSeedQuota, trialSeedQuota+b.Delta)
		if err != nil {
			return r, err
		}
		if entry.ID <= seed.ID || entry.OperatorID != b.OperatorID || entry.RequestID != b.RequestID || entry.Reason != b.Reason {
			return r, errZTAPIClientTrialBatchConflict
		}
		if b.Delta < 0 {
			if p.GrantQuota != trialSeedQuota || p.RecoveredAt == nil {
				return r, errZTAPIClientTrialBatchConflict
			}
			r.Retired++
		} else {
			if p.GrantQuota != trialExpandedQuota {
				return r, errZTAPIClientTrialBatchConflict
			}
			r.Expanded++
		}
		r.NetQuota += entry.Delta
	}
	if count != 0 && (r.Retired != 88 || r.Expanded != a.Seats || r.NetQuota != a.expectedQuota() || r.NetQuota > a.CapQuota) {
		return r, errZTAPIClientTrialBatchConflict
	}
	return r, nil
}

func (a trialRegrantPlan) expectedQuota() int64 {
	return int64(a.Seats)*trialExpandedQuota + int64(12-a.Seats)*trialSeedQuota
}

// Read the phase-zero exclusions as raw tables: even revoked sessions,
// soft-deleted tokens and historical orders disqualify a target. Missing
// relations fail closed. The two protected slots may have R1 login history.
func (a trialRegrantPlan) checkActivity(tx *gorm.DB) error {
	all := a.OwnerBySlot[:]
	for _, table := range []string{
		"auth_sessions", "tokens", "ztapi_request_settlements", "billing_refund_pendings",
		"ztapi_workbench_parent_budgets", "zt_api_workbench_tasks", "ztapi_workbench_parent_task_links",
		"ztapi_workbench_recovery_owners", "ztapi_media_tasks", "tasks", "usdt_top_up_orders",
		"cny_top_up_orders", "top_ups", "subscription_orders", "ztapi_referral_ledger_entries",
		"ztapi_referral_withdrawals", "ztapi_referral_allocations", "user_oauth_bindings",
		"passkey_credentials", "ztapi_workbench_zk_sync_slots", "admin_funding_tags",
		"ztapi_referral_bindings", "ztapi_referral_commissions",
	} {
		ids := all
		if table == "auth_sessions" {
			ids = all[:98]
		}
		q := tx.Table(table).Select("user_id").Where("user_id IN ?", ids)
		switch table {
		case "ztapi_referral_bindings":
			q = q.Or("inviter_id IN ?", all)
		case "ztapi_referral_commissions":
			q = q.Or("invitee_id IN ?", all)
		case "auth_sessions", "tokens":
			q = q.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		var hit []int
		if err := q.Limit(1).Find(&hit).Error; err != nil {
			return err
		}
		if len(hit) != 0 {
			return errZTAPIClientTrialBatchConflict
		}
	}
	return nil
}

func (a trialRegrantPlan) checkDormant(tx *gorm.DB, policies []ZTAPIClientTrial, final bool) error {
	var users []User
	// Test for identity bindings without reading passwords, tokens or contact details.
	q := tx.Model(&User{}).Select("id", "username", "role", "status", "group", "quota", "used_quota", "request_count",
		"last_login_at", "username_changed_at", "previous_username", "aff_code", "aff_count", "aff_quota", "aff_history", "inviter_id", "debt_suspended").
		Where("id IN ?", a.OwnerBySlot[:])
	for _, column := range []string{"access_token", "github_id", "discord_id", "telegram_id", "email", "wechat_id", "oidc_id", "linux_do_id", "stripe_customer"} {
		q = q.Where("COALESCE(" + column + ", '') = ''")
	}
	if err := q.Find(&users).Error; err != nil {
		return err
	}
	owners := make(map[int]User, len(users))
	for _, u := range users {
		owners[u.Id] = u
	}
	wantEntries := int64(len(policies))
	for _, p := range policies {
		u := owners[p.UserID]
		b, change := a.adjustment(p)
		wallet := trialSeedQuota
		if final && change {
			wallet += b.Delta
			wantEntries++
		}
		prefix := fmt.Sprintf("zt_trial_%03d_", p.Slot)
		if u.Id != p.UserID || !strings.HasPrefix(u.Username, prefix) || !trialUsernameSuffixPattern.MatchString(u.Username[len(prefix):]) ||
			u.Role != common.RoleCommonUser || u.Status != common.UserStatusEnabled || u.Group != "default" || u.DebtSuspended ||
			u.UsedQuota != 0 || u.RequestCount != 0 || int64(u.Quota) != wallet || u.InviterId != 0 ||
			u.AffCount != 0 || u.AffQuota != 0 || u.AffHistoryQuota != 0 || u.UsernameChangedAt != 0 || u.PreviousUsername != "" ||
			(p.Slot <= 98 && (u.LastLoginAt != 0 || u.AffCode != "")) ||
			p.ActivatedAt != nil || p.ExpiresAt != nil || p.PromotedAt != nil || !p.WorkbenchClientOnly ||
			p.AllowedModels != ztapiClientTrialModels || p.CacheSyncPending != (final && change) ||
			(p.RecoveredAt != nil) != (final && b.Delta < 0) {
			return errZTAPIClientTrialBatchConflict
		}
	}
	var n int64
	if err := tx.Model(&BalanceLedger{}).Where("user_id IN ?", a.OwnerBySlot[:]).Count(&n).Error; err != nil {
		return err
	}
	if n != wantEntries {
		return errZTAPIClientTrialBatchConflict
	}
	return a.checkActivity(tx)
}

func regrantZTAPIClientTrialBatch(a trialRegrantPlan) (trialRegrantReceipt, error) {
	var result trialRegrantReceipt
	if err := a.validate(); err != nil {
		return result, err
	}
	err := ztapiSettlementTransaction(func(tx *gorm.DB) error {
		policies, err := a.lockBatch(tx)
		if err != nil {
			return err
		}
		result, err = a.verifyEntries(tx, policies)
		if err != nil || result.Expanded != 0 {
			return err
		}
		if err := a.checkDormant(tx, policies, false); err != nil {
			return err
		}
		net := result.NetQuota
		now := time.Now().UTC()
		for _, retire := range []bool{true, false} {
			for _, p := range policies {
				b, change := a.adjustment(p)
				if !change || (b.Delta < 0) != retire {
					continue
				}
				net += b.Delta
				if net < 0 || net > a.CapQuota {
					return errZTAPIClientTrialBatchConflict
				}
				var entry BalanceLedger
				applied, err := applyBalanceAdjustmentTx(tx, b, false, &entry)
				if err != nil {
					return err
				}
				if !applied || entry.BalanceBefore != trialSeedQuota || entry.FundingClass != FundingFreeGrant {
					return errZTAPIClientTrialBatchConflict
				}
				updates := map[string]any{"cache_sync_pending": true}
				if retire {
					updates["recovered_at"] = now
				} else {
					updates["grant_quota"] = trialExpandedQuota
				}
				res := tx.Model(&p).Where("batch = ? AND slot = ? AND grant_quota = ? AND recovered_at IS NULL AND activated_at IS NULL AND promoted_at IS NULL",
					p.Batch, p.Slot, trialSeedQuota).Updates(updates)
				if res.Error != nil {
					return res.Error
				}
				if res.RowsAffected != 1 {
					return errZTAPIClientTrialBatchConflict
				}
			}
		}
		policies, err = a.lockBatch(tx)
		if err != nil {
			return err
		}
		result, err = a.verifyEntries(tx, policies)
		if err != nil {
			return err
		}
		if net != a.expectedQuota() || result.NetQuota != net {
			return errZTAPIClientTrialBatchConflict
		}
		if err := a.checkDormant(tx, policies, true); err != nil {
			return err
		}
		// The existing master sweep retries invalidation only after commit.
		result.Applied = true
		return nil
	})
	if err != nil {
		return trialRegrantReceipt{}, err
	}
	return result, nil
}
