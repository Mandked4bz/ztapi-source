package model

import (
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func trialRegrantFixture(t *testing.T, db *gorm.DB, seats int) trialRegrantPlan {
	t.Helper()
	t.Setenv("ZTAPI_CLIENT_TRIAL_ENABLED", "true")
	master := common.IsMasterNode
	common.IsMasterNode = true
	t.Cleanup(func() { common.IsMasterNode = master })
	db.Logger = logger.Default.LogMode(logger.Silent)
	require.NoError(t, MigrateZTAPIClientTrials(db))
	require.NoError(t, MigrateAdminFunding(db))
	require.NoError(t, db.AutoMigrate(&AuthSession{}, &Token{}, &ZTAPIRequestSettlement{}, &BillingRefundPending{},
		&ZTAPIWorkbenchRecoveryOwner{}, &ZTAPIMediaTask{}, &Task{}, &USDTTopUpOrder{}, &CNYTopUpOrder{},
		&TopUp{}, &SubscriptionOrder{}, &ZTAPIReferralLedgerEntry{}, &ZTAPIReferralWithdrawal{},
		&ZTAPIReferralAllocation{}, &UserOAuthBinding{}, &PasskeyCredential{}, &ZTAPIReferralBinding{}, &ZTAPIReferralCommission{}))
	// The paired Workbench service owns these tables. Main only reads owner IDs.
	type ownerProjection struct {
		UserID int `gorm:"index"`
	}
	for _, table := range []string{"ztapi_workbench_parent_budgets", "zt_api_workbench_tasks", "ztapi_workbench_parent_task_links", "ztapi_workbench_zk_sync_slots"} {
		require.NoError(t, db.Table(table).AutoMigrate(&ownerProjection{}))
	}
	var users int64
	require.NoError(t, db.Unscoped().Model(&User{}).Count(&users).Error)
	require.Zero(t, users, "requires a fresh isolated database")
	root := createBalanceLedgerTestUser(t, db, "regrant-root", 0)
	require.NoError(t, db.Model(&root).Update("role", common.RoleRootUser).Error)
	// Synthetic non-batch control and two R1 protected users with prior sessions.
	require.NoError(t, db.Omit("AffCode").Create(&User{Id: 303, Username: "out-of-batch"}).Error)
	a := trialRegrantPlan{OperatorID: root.Id, Seats: seats, BatchSHA256: strings.Repeat("a", 64), ApprovalSHA256: strings.Repeat("c", 64)}
	if seats == 9 {
		a.CapQuota = 500_000_000
	} else {
		a.CapQuota = 510_000_000
	}
	created, err := SeedZTAPIClientTrialBatch(root.Id, a.BatchSHA256, trialSeedFixtureAccounts())
	require.NoError(t, err)
	require.Equal(t, 100, created.Created)
	for i := range a.OwnerBySlot {
		a.OwnerBySlot[i] = 304 + i
	}
	for _, id := range a.OwnerBySlot[98:] {
		require.NoError(t, db.Model(&User{}).Where("id = ?", id).Update("last_login_at", 1).Error)
		require.NoError(t, db.Create(&AuthSession{UserID: id, FamilyID: "fixture", TokenHash: fmt.Sprintf("%064d", id), ExpiresAt: time.Now().Add(time.Hour)}).Error)
	}
	require.NoError(t, db.Model(&User{}).Where("id = ?", 402).Update("aff_code", "fixture").Error)
	require.NoError(t, SweepExpiredZTAPIClientTrials(time.Now(), 100))
	return a
}

type untouchedTrialRows struct {
	Users    []User
	Trials   []ZTAPIClientTrial
	Sessions []AuthSession
	Entries  []BalanceLedger
}

func readUntouchedRows(t *testing.T, db *gorm.DB, a trialRegrantPlan) untouchedTrialRows {
	t.Helper()
	ids := []int{303, 402, 403}
	if a.Seats == 9 {
		ids = append(ids, a.OwnerBySlot[9])
	}
	var r untouchedTrialRows
	require.NoError(t, db.Where("id IN ?", ids).Order("id").Find(&r.Users).Error)
	for _, rows := range []any{&r.Trials, &r.Sessions, &r.Entries} {
		require.NoError(t, db.Where("user_id IN ?", ids).Order("user_id").Find(rows).Error)
	}
	require.Len(t, r.Sessions, 2)
	return r
}

func checkTrialWallets(t *testing.T, db *gorm.DB, n int, quota int64) {
	t.Helper()
	var rows []BalanceLedger
	require.NoError(t, db.Order("id").Find(&rows).Error)
	require.Len(t, rows, n)
	var running int64
	balances := map[int]int64{}
	for i, l := range rows {
		require.Equal(t, balances[l.UserID], l.BalanceBefore)
		require.Equal(t, l.BalanceBefore+l.Delta, l.BalanceAfter)
		balances[l.UserID] = l.BalanceAfter
		require.Equal(t, BalanceLedgerSourceAdmin, l.SourceType)
		if i >= 100 && i < 188 {
			require.Equal(t, -trialSeedQuota, l.Delta)
		}
		if i >= 188 {
			require.Equal(t, trialExpandedQuota-trialSeedQuota, l.Delta)
		}
		running += l.Delta
		require.LessOrEqual(t, running, max(quota, int64(500_000_000)))
	}
	require.Equal(t, quota, running)
	var users []User
	require.NoError(t, db.Select("id", "quota").Find(&users).Error)
	for _, u := range users {
		require.EqualValues(t, balances[u.Id], u.Quota)
	}
	var count int64
	require.NoError(t, db.Table("balance_ledgers l").Joins("JOIN admin_adjustment_fundings f ON l.id = f.ledger_id").
		Where("f.funding_class = ? AND f.requested_funding_class = ?", FundingFreeGrant, FundingFreeGrant).Count(&count).Error)
	require.EqualValues(t, n, count)
	for _, table := range []string{"ztapi_referral_bindings", "ztapi_referral_commissions", "ztapi_referral_ledger_entries", "cny_top_up_orders", "usdt_top_up_orders", "top_ups", "ztapi_request_settlements"} {
		require.NoError(t, db.Table(table).Count(&count).Error)
		require.Zero(t, count)
	}
}

func exerciseTrialRegrant(t *testing.T, db *gorm.DB, a trialRegrantPlan) {
	t.Helper()
	before := readUntouchedRows(t, db, a)
	// Inject a fault on the LAST supplement after all 88 reversal entries.
	seen := 0
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("trial:abort", func(tx *gorm.DB) {
		if e, ok := tx.Statement.Dest.(*BalanceLedger); ok {
			seen++
			if e.IdempotencyKey == trialRegrantKey(a.Seats, false) {
				tx.AddError(errZTAPIClientTrialBatchConflict)
			}
		}
	}))
	r, err := regrantZTAPIClientTrialBatch(a)
	require.ErrorIs(t, err, errZTAPIClientTrialBatchConflict)
	require.Zero(t, r)
	require.Equal(t, 88+a.Seats, seen)
	require.NoError(t, db.Callback().Create().Remove("trial:abort"))
	checkTrialWallets(t, db, 100, 500_000_000)
	var count int64
	require.NoError(t, db.Model(&ZTAPIClientTrial{}).Where("cache_sync_pending = ? OR recovered_at IS NOT NULL OR grant_quota <> ?", true, trialSeedQuota).Count(&count).Error)
	require.Zero(t, count)

	const workers = 4
	var results [workers]trialRegrantReceipt
	var errs [workers]error
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range workers {
		wg.Add(1)
		go func() { defer wg.Done(); <-start; results[i], errs[i] = regrantZTAPIClientTrialBatch(a) }()
	}
	close(start)
	wg.Wait()
	applied := 0
	net := int64(465_000_000)
	if a.Seats == 10 {
		net = 510_000_000
	}
	for i, result := range results {
		require.NoError(t, errs[i])
		require.Equal(t, 88, result.Retired)
		require.Equal(t, a.Seats, result.Expanded)
		require.Equal(t, net, result.NetQuota)
		if result.Applied {
			applied++
		}
	}
	require.Equal(t, 1, applied)
	replay, err := SeedZTAPIClientTrialBatch(a.OperatorID, a.BatchSHA256, trialSeedFixtureAccounts())
	require.NoError(t, err)
	require.Zero(t, replay.Created)
	other := a
	if a.Seats == 9 {
		other.Seats, other.CapQuota = 10, 510_000_000
	} else {
		other.Seats, other.CapQuota = 9, 500_000_000
	}
	_, err = regrantZTAPIClientTrialBatch(other)
	require.ErrorIs(t, err, errZTAPIClientTrialBatchConflict)
	other = a
	other.ApprovalSHA256 = strings.Repeat("d", 64)
	_, err = regrantZTAPIClientTrialBatch(other)
	require.ErrorIs(t, err, errZTAPIClientTrialBatchConflict)
	checkTrialWallets(t, db, 188+a.Seats, net)
	require.NoError(t, db.Model(&ZTAPIClientTrial{}).Where("cache_sync_pending = ?", true).Count(&count).Error)
	require.EqualValues(t, 88+a.Seats, count)
	require.NoError(t, db.Model(&ZTAPIClientTrial{}).Where("expires_at IS NOT NULL OR activated_at IS NOT NULL OR promoted_at IS NOT NULL").Count(&count).Error)
	require.Zero(t, count)
	require.True(t, reflect.DeepEqual(before, readUntouchedRows(t, db, a)), "protected rows drifted")
	t.Logf("seats=%d net_quota=%d retired=88 concurrent=4 applied=1 rollback=verified protected_unchanged=true", a.Seats, net)
}

func TestZTAPIClientTrialRegrantAtomic(t *testing.T) {
	for _, seats := range []int{9, 10} {
		t.Run(fmt.Sprint(seats), func(t *testing.T) {
			db := setupBalanceLedgerTestDB(t)
			exerciseTrialRegrant(t, db, trialRegrantFixture(t, db, seats))
		})
	}
}

func exerciseTrialRegrantLifecycle(t *testing.T, db *gorm.DB, a trialRegrantPlan) {
	t.Helper()
	protected := readUntouchedRows(t, db, a)
	id := a.OwnerBySlot[0]
	var p ZTAPIClientTrial
	require.NoError(t, db.First(&p, id).Error)
	require.Nil(t, p.ActivatedAt)
	for _, name := range []string{"zt-gpt-6.2-sol", "zt-gpt-6.2-astra", "zt-gpt-6.3-astra"} {
		require.ErrorIs(t, CheckZTAPIClientTrial(id, false, name, true), ErrZTAPIClientTrialWorkbenchOnly)
		require.NoError(t, CheckZTAPIClientTrial(id, true, name, true))
		require.ErrorIs(t, CheckZTAPIClientTrial(a.OwnerBySlot[10], true, name, true), ErrZTAPIClientTrialExpired)
		for _, route := range []string{"13", "14", "2", "13,2"} {
			row := ZTAPIRequestSettlement{PublicModel: name, PriceSnapshotJSON: fmt.Sprintf(`{"PublicName":%q,"Modality":"text","AllowedChannelIDs":[%s]}`, name, route)}
			err := p.checkFrozen(&row, true, true, time.Now())
			if route == "13" {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, ErrZTAPIClientTrialModel)
			}
		}
	}
	for _, name := range []string{"zt-claude-opus-5.5", "zt-gpt-image-2.5-flare", "zt-gpt-6.2-sol,zt-gpt-6.2-astra"} {
		require.ErrorIs(t, CheckZTAPIClientTrial(id, true, name, true), ErrZTAPIClientTrialModel)
	}
	now := time.Now().UTC().Truncate(time.Second)
	require.NoError(t, db.Model(&ZTAPIClientTrial{}).Where("user_id IN ?", a.OwnerBySlot[:5]).
		Updates(map[string]any{"activated_at": now, "expires_at": now.Add(14 * 24 * time.Hour)}).Error)
	// An ordinary, independently funded credit is protected even if its key
	// resembles the supplemental grant. Promotion is the paid-settlement hook.
	_, ok, err := AdjustAdminUserBalance(BalanceAdjustment{UserID: a.OwnerBySlot[1], OperatorID: a.OperatorID,
		Delta: 1234567, IdempotencyKey: trialRegrantKey(2, false) + ":other", Reason: "unrelated credit", FundingClass: FundingOfflinePaid}, common.RoleRootUser)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		if _, err := lockZTAPIUser(tx, a.OwnerBySlot[2]); err != nil {
			return err
		}
		return promoteZTAPIClientTrialTx(tx, a.OwnerBySlot[2], now)
	}))
	require.NoError(t, CheckZTAPIClientTrial(a.OwnerBySlot[2], false, "", true))
	hold := ZTAPIRequestSettlement{UserID: a.OwnerBySlot[3], OperationID: "held", RequestID: "held", Status: ZTAPISettlementPending}
	require.NoError(t, db.Create(&hold).Error)
	_, applied, err := SettleUserBalanceDebit(a.OwnerBySlot[4], 2000000, "fixture:partial", "partial")
	require.NoError(t, err)
	require.True(t, applied)
	quota := func(i int, want int64) {
		t.Helper()
		var u User
		require.NoError(t, db.Select("id", "quota").First(&u, a.OwnerBySlot[i]).Error)
		require.EqualValues(t, want, u.Quota)
		var total int64
		require.NoError(t, db.Model(&BalanceLedger{}).Select("SUM(delta)").Where("user_id = ?", u.Id).Scan(&total).Error)
		require.Equal(t, want, total)
	}
	at := now.Add(14 * 24 * time.Hour)
	require.NoError(t, SweepExpiredZTAPIClientTrials(at.Add(-time.Second), 100))
	quota(0, trialExpandedQuota)
	quota(4, trialExpandedQuota-2000000)
	for range 2 {
		require.NoError(t, SweepExpiredZTAPIClientTrials(at, 100))
	}
	quota(0, 0)
	quota(1, 1234567)
	quota(2, trialExpandedQuota)
	quota(3, trialExpandedQuota)
	quota(4, 0)
	var recovered BalanceLedger
	require.NoError(t, db.Where("user_id = ? AND source_type = ?", a.OwnerBySlot[4], ztapiClientTrialRecoverySource).Take(&recovered).Error)
	require.EqualValues(t, -48_000_000, recovered.Delta)
	quota(5, trialExpandedQuota)
	require.NoError(t, db.Model(&hold).Update("status", ZTAPISettlementReserved).Error)
	require.NoError(t, SweepExpiredZTAPIClientTrials(at, 100))
	quota(3, trialExpandedQuota)
	require.NoError(t, db.Model(&hold).Update("status", ZTAPISettlementReleased).Error)
	require.NoError(t, SweepExpiredZTAPIClientTrials(at, 100))
	quota(3, 0)
	var n int64
	require.NoError(t, db.Model(&BalanceLedger{}).Where("source_type = ?", ztapiClientTrialRecoverySource).Count(&n).Error)
	require.EqualValues(t, 4, n)
	replay, err := regrantZTAPIClientTrialBatch(a)
	require.NoError(t, err)
	require.False(t, replay.Applied)
	require.True(t, reflect.DeepEqual(protected, readUntouchedRows(t, db, a)))
	quota(0, 0)
	quota(1, 1234567)
	t.Log("expiry=50000000 unrelated_credit=1234567 partial=48000000 promotion_preserved=true holds_deferred=true")
}

func TestZTAPIClientTrialRegrantLifecycle(t *testing.T) {
	db := setupBalanceLedgerTestDB(t)
	a := trialRegrantFixture(t, db, 9)
	_, err := regrantZTAPIClientTrialBatch(a)
	require.NoError(t, err)
	exerciseTrialRegrantLifecycle(t, db, a)
}

func TestZTAPIClientTrialRegrantRefusesDrift(t *testing.T) {
	db := setupBalanceLedgerTestDB(t)
	a := trialRegrantFixture(t, db, 9)
	for _, edit := range []func(*trialRegrantPlan){
		func(b *trialRegrantPlan) { b.Seats = 10 }, // 1,000 U cannot fund ten protected seats
		func(b *trialRegrantPlan) { b.Seats = 11; b.CapQuota = 600_000_000 },
		func(b *trialRegrantPlan) { b.CapQuota = 0 },
		func(b *trialRegrantPlan) { b.ApprovalSHA256 = "" },
		func(b *trialRegrantPlan) { b.OperatorID = 303 },
		func(b *trialRegrantPlan) { b.OwnerBySlot[0], b.OwnerBySlot[98] = b.OwnerBySlot[98], b.OwnerBySlot[0] },
		func(b *trialRegrantPlan) { b.OwnerBySlot[1] = 107 },
		func(b *trialRegrantPlan) { b.OwnerBySlot[1] = 303 },
		func(b *trialRegrantPlan) { b.BatchSHA256 = strings.Repeat("b", 64) },
	} {
		b := a
		edit(&b)
		r, err := regrantZTAPIClientTrialBatch(b)
		require.Error(t, err)
		require.Zero(t, r)
	}
	id := a.OwnerBySlot[97]
	// Simulate a single revoked login and an unrelated ledger entry separately.
	revoked := time.Now()
	session := AuthSession{UserID: id, FamilyID: "old", TokenHash: strings.Repeat("d", 64), RevokedAt: &revoked, ExpiresAt: revoked}
	require.NoError(t, db.Create(&session).Error)
	_, err := regrantZTAPIClientTrialBatch(a)
	require.ErrorIs(t, err, errZTAPIClientTrialBatchConflict)
	checkTrialWallets(t, db, 100, 500_000_000)
	require.NoError(t, db.Delete(&session).Error)
	for _, table := range []string{"zt_api_workbench_tasks", "ztapi_workbench_parent_budgets", "ztapi_workbench_zk_sync_slots"} {
		require.NoError(t, db.Table(table).Create(map[string]any{"user_id": id}).Error)
		_, err = regrantZTAPIClientTrialBatch(a)
		require.ErrorIs(t, err, errZTAPIClientTrialBatchConflict)
		require.NoError(t, db.Exec("DELETE FROM "+table+" WHERE user_id = ?", id).Error)
	}
	_, ok, err := AdjustAdminUserBalance(BalanceAdjustment{UserID: id, OperatorID: a.OperatorID, Delta: 50, IdempotencyKey: "paid", Reason: "unrelated", FundingClass: FundingOfflinePaid}, common.RoleRootUser)
	require.NoError(t, err)
	require.True(t, ok)
	_, err = regrantZTAPIClientTrialBatch(a)
	require.ErrorIs(t, err, errZTAPIClientTrialBatchConflict)
	var count int64
	require.NoError(t, db.Model(&BalanceLedger{}).Count(&count).Error)
	require.EqualValues(t, 101, count)
}

func TestZTAPIClientTrialRegrantFailsClosedOnImitation(t *testing.T) {
	db := setupBalanceLedgerTestDB(t)
	a := trialRegrantFixture(t, db, 9)
	p := ZTAPIClientTrial{UserID: a.OwnerBySlot[0]}
	require.NoError(t, db.First(&p).Error)
	b, _ := a.adjustment(p)
	b.FundingClass = FundingOfflinePaid
	_, ok, err := AdjustAdminUserBalance(b, common.RoleRootUser)
	require.NoError(t, err)
	require.True(t, ok)
	_, err = regrantZTAPIClientTrialBatch(a)
	require.ErrorIs(t, err, errZTAPIClientTrialBatchConflict)
	now := time.Now().UTC()
	require.NoError(t, db.Model(&p).Updates(map[string]any{"grant_quota": trialExpandedQuota, "expires_at": now.Add(-time.Hour)}).Error)
	require.ErrorIs(t, recoverZTAPIClientTrial(p.UserID, now), errZTAPIClientTrialBatchConflict)
	_, err = SeedZTAPIClientTrialBatch(a.OperatorID, a.BatchSHA256, trialSeedFixtureAccounts())
	require.ErrorIs(t, err, errZTAPIClientTrialBatchConflict)
	var u User
	require.NoError(t, db.First(&u, p.UserID).Error)
	require.EqualValues(t, trialExpandedQuota, u.Quota)
}

func TestZTAPIClientTrialRegrantCompetingPlans(t *testing.T) {
	db := setupBalanceLedgerTestDB(t)
	a := trialRegrantFixture(t, db, 9)
	b := a
	b.Seats, b.CapQuota, b.ApprovalSHA256 = 10, 510_000_000, strings.Repeat("e", 64)
	wins := make(chan int, 2)
	for _, plan := range []trialRegrantPlan{a, b} {
		go func() {
			r, err := regrantZTAPIClientTrialBatch(plan)
			if err == errZTAPIClientTrialBatchConflict {
				wins <- 0
				return
			}
			if err != nil || !r.Applied {
				wins <- -1
				return
			}
			wins <- r.Expanded
		}()
	}
	x, y := <-wins, <-wins
	require.Equal(t, 0, min(x, y))
	require.Contains(t, []int{9, 10}, max(x, y))
	quota := int64(465_000_000)
	if x+y == 10 {
		quota = 510_000_000
	}
	checkTrialWallets(t, db, 188+x+y, quota)
}
