package model

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func trialTestPolicy(t *testing.T, db *gorm.DB, userID int) ZTAPIClientTrial {
	t.Helper()
	t.Setenv("ZTAPI_CLIENT_TRIAL_ENABLED", "true")
	require.NoError(t, MigrateZTAPIClientTrials(db))
	p := ZTAPIClientTrial{UserID: userID, AllowedModels: ztapiClientTrialModels, WorkbenchClientOnly: true, GrantQuota: 100}
	require.NoError(t, db.Create(&p).Error)
	return p
}

func claimTrialFixture(t *testing.T, db *gorm.DB, userID int) {
	t.Helper()
	require.NoError(t, db.AutoMigrate(&AuthSession{}))
	u, err := GetUserWithSessionVersion(userID, true)
	require.NoError(t, err)
	require.NoError(t, ClaimZTAPIUsername(u, "claimed-fixture", time.Now()))
}

func TestZTAPIClientTrialBatchAtomicReplayAndFreeFunding(t *testing.T) {
	db := setupBalanceLedgerTestDB(t)
	t.Setenv("ZTAPI_CLIENT_TRIAL_ENABLED", "true")
	require.NoError(t, MigrateZTAPIClientTrials(db))
	require.NoError(t, MigrateAdminFunding(db))
	root := createBalanceLedgerTestUser(t, db, "trial-root", 0)
	require.NoError(t, db.Model(&root).Update("role", common.RoleRootUser).Error)
	accounts := trialSeedFixtureAccounts()
	digest := strings.Repeat("a", 64)
	require.NoError(t, db.Exec(`CREATE TRIGGER trial_batch_error BEFORE INSERT ON users WHEN NEW.username LIKE 'zt_trial_080_%' BEGIN SELECT RAISE(ABORT, 'fixture'); END`).Error)
	_, err := SeedZTAPIClientTrialBatch(root.Id, digest, accounts)
	require.Error(t, err)
	var count int64
	require.NoError(t, db.Model(&BalanceLedger{}).Count(&count).Error)
	require.Zero(t, count)
	require.NoError(t, db.Exec("DROP TRIGGER trial_batch_error").Error)
	first, err := SeedZTAPIClientTrialBatch(root.Id, digest, accounts)
	require.NoError(t, err)
	require.Equal(t, 100, first.Created)
	require.EqualValues(t, 10*common.QuotaPerUnit, first.GrantQuota)
	replay, err := SeedZTAPIClientTrialBatch(root.Id, digest, accounts)
	require.NoError(t, err)
	require.Zero(t, replay.Created)
	_, err = SeedZTAPIClientTrialBatch(root.Id, strings.Repeat("b", 64), accounts)
	require.ErrorIs(t, err, errZTAPIClientTrialBatchConflict)
	require.NoError(t, db.Table("ztapi_client_trials p").
		Joins("JOIN users u ON u.id = p.user_id JOIN balance_ledgers l ON l.user_id = u.id JOIN admin_adjustment_fundings f ON f.ledger_id = l.id").
		Where("u.aff_code IS NULL AND u.inviter_id = 0 AND p.activated_at IS NULL AND p.expires_at IS NULL").
		Where("u.quota = l.balance_after AND l.delta = p.grant_quota AND l.source_type = ? AND f.funding_class = ?", BalanceLedgerSourceAdmin, FundingFreeGrant).
		Count(&count).Error)
	require.EqualValues(t, 100, count)
}

func trialSeedFixtureAccounts() []ZTAPIClientTrialSeedAccount {
	accounts := make([]ZTAPIClientTrialSeedAccount, ZTAPIClientTrialBatchSize)
	for i := range accounts {
		accounts[i] = ZTAPIClientTrialSeedAccount{Username: fmt.Sprintf("zt_trial_%03d_abcdef0", i+1),
			PasswordHash: "$argon2id$v=19$m=65536,t=3,p=2$" + strings.Repeat("A", 22) + "$" + strings.Repeat("B", 43)}
	}
	return accounts
}

func TestZTAPIClientTrialExpiryWaitsForHoldAndRecoversOnce(t *testing.T) {
	db, input := setupZTAPISettlement(t)
	// Simulate the original grant through the protected ledger primitive.
	require.NoError(t, db.Model(&User{}).Where("id = ?", input.UserID).Update("quota", 0).Error)
	now := time.Now().UTC()
	expiry := now.Add(-time.Minute)
	activation := expiry.Add(-ztapiClientTrialLifetime)
	trial := trialTestPolicy(t, db, input.UserID)
	claimTrialFixture(t, db, input.UserID)
	require.NoError(t, db.Model(&trial).Updates(map[string]any{"activated_at": activation, "expires_at": expiry}).Error)
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		user, err := lockZTAPIUser(tx, input.UserID)
		if err != nil {
			return err
		}
		_, err = ztapiSettlementWalletDeltaTx(tx, user, 100, "", trialGrantKey(trial.Batch, trial.Slot), "fixture", BalanceLedgerSourceAdmin, false)
		return err
	}))
	input.Status = ZTAPISettlementPending
	require.NoError(t, db.Create(&input).Error)
	require.NoError(t, recoverZTAPIClientTrial(input.UserID, now))
	require.NoError(t, db.First(&trial, input.UserID).Error)
	require.Nil(t, trial.RecoveredAt)
	require.NoError(t, db.Model(&input).Update("status", ZTAPISettlementReleased).Error)
	for range 2 {
		require.NoError(t, recoverZTAPIClientTrial(input.UserID, now))
	}
	var ledger BalanceLedger
	require.NoError(t, db.Where("user_id = ? AND source_type = ?", input.UserID, ztapiClientTrialRecoverySource).Take(&ledger).Error)
	require.EqualValues(t, -100, ledger.Delta)
	require.Zero(t, ledger.BalanceAfter)
	var user User
	require.NoError(t, db.First(&user, input.UserID).Error)
	require.Zero(t, user.Quota)
}

func TestZTAPIClientTrialConfirmedDualPaymentPromotes(t *testing.T) {
	t.Run("cny", func(t *testing.T) {
		db, user, order, proof, now := cnyTestOrder(t)
		p := trialTestPolicy(t, db, user.Id)
		claimTrialFixture(t, db, user.Id)
		require.NoError(t, db.Model(&user).Update("quota", 12345).Error)
		require.ErrorIs(t, CheckZTAPIClientTrial(user.Id, false, "", false), ErrZTAPIClientTrialWorkbenchOnly)
		invalid := proof
		invalid.PaidFen--
		_, err := SettleCNYTopUp(t.Context(), invalid, now)
		require.ErrorIs(t, err, ErrCNYTopUpEvidence)
		require.ErrorIs(t, CheckZTAPIClientTrial(user.Id, false, "", false), ErrZTAPIClientTrialWorkbenchOnly)
		_, err = SettleCNYTopUp(t.Context(), proof, now)
		require.NoError(t, err)
		require.NoError(t, db.First(&p, user.Id).Error)
		require.Equal(t, now, p.PromotedAt.UTC())
		require.NoError(t, CheckZTAPIClientTrial(user.Id, false, "", false))
		require.NoError(t, db.First(&user, user.Id).Error)
		require.EqualValues(t, 12345+order.Quota+order.BonusQuota, user.Quota)
	})
	t.Run("usdt", func(t *testing.T) {
		db, user, _, transfer, now := setupUSDTSettlementTest(t, "usdt-trial-payer")
		trialTestPolicy(t, db, user.Id)
		claimTrialFixture(t, db, user.Id)
		result, err := SettleUSDTTopUp(transfer, now)
		require.NoError(t, err)
		require.True(t, result.Applied)
		require.NoError(t, CheckZTAPIClientTrial(user.Id, false, "", false))
		replay, err := SettleUSDTTopUp(transfer, now.Add(time.Second))
		require.NoError(t, err)
		require.False(t, replay.Applied)
	})
}
