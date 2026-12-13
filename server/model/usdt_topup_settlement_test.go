package model

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestUSDTSettlementCreditsBalanceAndLedgerExactlyOnce(t *testing.T) {
	db, user, order, transfer, settledAt := setupUSDTSettlementTest(t, "usdt-settle-once")

	result, err := SettleUSDTTopUp(transfer, settledAt)

	require.NoError(t, err)
	require.True(t, result.Applied)
	require.Equal(t, order.ID, result.Order.ID)
	require.Equal(t, transfer.TxID, dereferenceString(result.Order.TxID))
	baseQuota := adminTopUpQuota(&TopUp{Amount: order.CreditUnits, PaymentProvider: PaymentProviderUSDTTRC20})
	bonusQuota := baseQuota / 20
	require.Equal(t, baseQuota, result.PaidQuota)
	require.Equal(t, bonusQuota, result.BonusQuota)
	require.Equal(t, baseQuota+bonusQuota, result.QuotaAdded)
	require.NotNil(t, result.BonusLedger)

	assertUSDTSettlementPersisted(t, db, user, order, transfer, result.QuotaAdded)

	replayed, err := SettleUSDTTopUp(transfer, settledAt.Add(time.Second))
	require.NoError(t, err)
	require.False(t, replayed.Applied)
	require.Equal(t, result.Ledger.ID, replayed.Ledger.ID)
	require.Equal(t, result.BonusLedger.ID, replayed.BonusLedger.ID)
	require.Equal(t, result.PaidQuota, replayed.PaidQuota)
	require.Equal(t, result.BonusQuota, replayed.BonusQuota)
	assertUSDTSettlementPersisted(t, db, user, order, transfer, result.QuotaAdded)
}

func TestUSDTSettlementRollsBackEveryMutationWhenLedgerInsertFails(t *testing.T) {
	db, user, order, transfer, settledAt := setupUSDTSettlementTest(t, "usdt-settle-rollback")
	require.NoError(t, db.Exec(`CREATE TRIGGER reject_usdt_ledger BEFORE INSERT ON balance_ledgers BEGIN SELECT RAISE(ABORT, 'forced settlement ledger failure'); END`).Error)

	_, err := SettleUSDTTopUp(transfer, settledAt)

	require.Error(t, err)
	var reloadedUser User
	require.NoError(t, db.First(&reloadedUser, user.Id).Error)
	require.Zero(t, reloadedUser.Quota)
	var reloadedOrder USDTTopUpOrder
	require.NoError(t, db.First(&reloadedOrder, order.ID).Error)
	require.Equal(t, USDTTopUpStatusPending, reloadedOrder.Status)
	require.Nil(t, reloadedOrder.TxID)
	var topUp TopUp
	require.NoError(t, db.First(&topUp, order.TopUpID).Error)
	require.Equal(t, common.TopUpStatusPending, topUp.Status)
	var ledgerCount int64
	require.NoError(t, db.Model(&BalanceLedger{}).Count(&ledgerCount).Error)
	require.Zero(t, ledgerCount)
}

func TestUSDTSettlementRollsBackPaidCreditWhenBonusLedgerInsertFails(t *testing.T) {
	db, user, order, transfer, settledAt := setupUSDTSettlementTest(t, "usdt-bonus-rollback")
	require.NoError(t, db.Exec(`CREATE TRIGGER reject_usdt_bonus BEFORE INSERT ON balance_ledgers WHEN NEW.source_type = 'usdt_topup_bonus' BEGIN SELECT RAISE(ABORT, 'forced bonus ledger failure'); END`).Error)

	_, err := SettleUSDTTopUp(transfer, settledAt)

	require.Error(t, err)
	var reloadedUser User
	require.NoError(t, db.First(&reloadedUser, user.Id).Error)
	require.Zero(t, reloadedUser.Quota)
	var reloadedOrder USDTTopUpOrder
	require.NoError(t, db.First(&reloadedOrder, order.ID).Error)
	require.Equal(t, USDTTopUpStatusPending, reloadedOrder.Status)
	var ledgerCount int64
	require.NoError(t, db.Model(&BalanceLedger{}).Count(&ledgerCount).Error)
	require.Zero(t, ledgerCount)
}

func TestUSDTSettlementReplaysLegacyPaidOnlySettlementWithoutGrantingBonus(t *testing.T) {
	for _, tc := range []struct{ name, raw string }{
		{"synthetic", ""},
		{"canonical", strings.Repeat("ab", 32)},
		{"mixed-case", strings.Repeat("aB", 32)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testUSDTLegacySettlementReplay(t, tc.raw)
		})
	}
}

func testUSDTLegacySettlementReplay(t *testing.T, raw string) {
	t.Helper()
	db, user, order, transfer, settledAt := setupUSDTSettlementTest(t, "usdt-legacy-replay")
	if raw != "" {
		transfer.TxID = raw
	}
	paidQuota := adminTopUpQuota(&TopUp{Amount: order.CreditUnits, PaymentProvider: PaymentProviderUSDTTRC20})
	ledger := BalanceLedger{
		UserID: user.Id, Delta: paidQuota, BalanceBefore: 0, BalanceAfter: paidQuota,
		Reason: "legacy USDT topup", IdempotencyKey: "usdt-trc20:" + transfer.TxID,
		RequestID: order.TradeNo, SourceType: BalanceLedgerSourceUSDTTopUp, CreatedAt: settledAt,
	}
	require.NoError(t, db.Create(&ledger).Error)
	require.NoError(t, db.Model(&User{}).Where("id = ?", user.Id).Update("quota", paidQuota).Error)
	require.NoError(t, db.Model(&TopUp{}).Where("id = ?", order.TopUpID).Updates(map[string]any{
		"status": common.TopUpStatusSuccess, "complete_time": settledAt.Unix(),
	}).Error)
	require.NoError(t, db.Model(&USDTTopUpOrder{}).Where("id = ?", order.ID).Updates(map[string]any{
		"status": USDTTopUpStatusSettled, "tx_id": transfer.TxID, "tx_from": transfer.From,
		"block_timestamp_ms": transfer.BlockTimestampMS, "settled_at": settledAt.Unix(),
	}).Error)

	historicalReference := transfer.TxID
	transfer.TxID = strings.ToLower(transfer.TxID)
	result, err := SettleUSDTTopUp(transfer, settledAt.Add(time.Second))

	require.NoError(t, err)
	require.False(t, result.Applied)
	require.Equal(t, historicalReference, *result.Order.TxID)
	require.Nil(t, result.BonusLedger)
	require.Equal(t, paidQuota, result.PaidQuota)
	require.Zero(t, result.BonusQuota)
	require.Equal(t, paidQuota, result.QuotaAdded)
	var ledgers []BalanceLedger
	require.NoError(t, db.Find(&ledgers).Error)
	require.Len(t, ledgers, 1)
	if raw != "" && raw == strings.ToLower(raw) {
		otherUser := createBalanceLedgerTestUser(t, db, "legacy-sibling", 0)
		otherOrder, err := CreateUSDTTopUpOrder(otherUser.Id, 11, time.Unix(order.CreatedAt, 0), testUSDTTopUpConfig())
		require.NoError(t, err)
		sibling := transfer
		sibling.AmountMicros = otherOrder.PayAmountMicros
		credited, err := SettleUSDTTopUp(sibling, settledAt)
		require.NoError(t, err)
		require.True(t, credited.Applied)
		require.Equal(t, usdtSettlementReference(transfer.TxID, sibling.AmountMicros), *credited.Order.TxID)
		replay, err := SettleUSDTTopUp(transfer, settledAt.Add(2*time.Second))
		require.NoError(t, err)
		require.False(t, replay.Applied)
		require.Equal(t, ledger.ID, replay.Ledger.ID)
	}
}

func TestUSDTSettlementConcurrentEventsKeepRollbackVisibleRawAnchor(t *testing.T) {
	db, _, first, firstTransfer, at := setupUSDTSettlementTest(t, "raw-anchor-first")
	user := createBalanceLedgerTestUser(t, db, "raw-anchor-second", 0)
	second, err := CreateUSDTTopUpOrder(user.Id, 11, time.Unix(first.CreatedAt, 0), testUSDTTopUpConfig())
	require.NoError(t, err)
	raw := strings.Repeat("17", 32)
	firstTransfer.TxID = raw
	secondTransfer := firstTransfer
	secondTransfer.AmountMicros = second.PayAmountMicros
	require.Negative(t, usdtRawHashLockKey(raw))

	type outcome struct {
		result *USDTSettlementResult
		err    error
	}
	results := make(chan outcome, 2)
	for _, transfer := range []TRC20Transfer{firstTransfer, secondTransfer} {
		go func() {
			res, err := SettleUSDTTopUp(transfer, at)
			results <- outcome{res, err}
		}()
	}
	for range 2 {
		got := <-results
		require.NoError(t, got.err)
		require.True(t, got.result.Applied)
	}

	// Read using the old worker's exact tx_id and ledger key lookups.
	var anchor USDTTopUpOrder
	require.NoError(t, db.Where("tx_id = ?", raw).First(&anchor).Error)
	legacyRead, err := loadUSDTSettlementByOrder(db, anchor)
	require.NoError(t, err)
	require.Equal(t, "usdt-trc20:"+raw, legacyRead.Ledger.IdempotencyKey)
	for _, transfer := range []TRC20Transfer{firstTransfer, secondTransfer} {
		replay, err := SettleUSDTTopUp(transfer, at.Add(time.Second))
		require.NoError(t, err)
		require.False(t, replay.Applied)
		if transfer.AmountMicros == anchor.PayAmountMicros {
			require.True(t, settlementEvidenceMatches(&anchor, transfer))
			require.Equal(t, raw, *replay.Order.TxID)
		} else {
			require.False(t, settlementEvidenceMatches(&anchor, transfer), "old worker rejects the other amount at its raw lookup")
			require.Equal(t, usdtSettlementReference(raw, transfer.AmountMicros), *replay.Order.TxID)
		}
	}
	var paidLedgers int64
	require.NoError(t, db.Model(&BalanceLedger{}).Where("source_type = ?", BalanceLedgerSourceUSDTTopUp).Count(&paidLedgers).Error)
	require.Equal(t, int64(2), paidLedgers)
}

func TestUSDTSettlementRejectsHistoryWithoutRawAnchor(t *testing.T) {
	db, user, first, transfer, at := setupUSDTSettlementTest(t, "orphan-scope")
	second, err := CreateUSDTTopUpOrder(user.Id, 11, time.Unix(first.CreatedAt, 0), testUSDTTopUpConfig())
	require.NoError(t, err)
	raw := strings.Repeat("37", 32)
	require.NoError(t, db.Model(first).Updates(map[string]any{
		"tx_id": usdtSettlementReference(raw, first.PayAmountMicros), "status": USDTTopUpStatusSettled,
	}).Error)
	transfer.TxID = raw
	transfer.AmountMicros = second.PayAmountMicros
	_, err = SettleUSDTTopUp(transfer, at)
	require.ErrorIs(t, err, ErrUSDTTopUpStateConflict)
	require.NoError(t, db.First(second, second.ID).Error)
	require.Nil(t, second.TxID)
	require.Equal(t, USDTTopUpStatusPending, second.Status)
}

func TestUSDTSettlementHoldsEarlyPaymentForReusedAmount(t *testing.T) {
	db, user, previous, transfer, at := setupUSDTSettlementTest(t, "usdt-reused-amount")
	_, err := ExpireUSDTTopUpOrders(at.Add(time.Hour))
	require.NoError(t, err)
	createdAt := at.Add(25 * time.Hour)
	current, err := CreateUSDTTopUpOrder(user.Id, previous.CreditUnits, createdAt, testUSDTTopUpConfig())
	require.NoError(t, err)
	// Deterministically exercise the allowed reassignment of a suffix after cooldown.
	require.NoError(t, db.Model(current).Updates(map[string]any{
		"pay_amount_micros": previous.PayAmountMicros, "suffix_cents": previous.SuffixCents,
	}).Error)
	transfer.TxID = strings.Repeat("c", 64)
	transfer.BlockTimestampMS = createdAt.Add(-15 * time.Second).UnixMilli()
	_, err = SettleUSDTTopUp(transfer, createdAt.Add(time.Second))
	require.ErrorIs(t, err, ErrUSDTTopUpTransferAmbiguous)
	var ledgers int64
	require.NoError(t, db.Model(&BalanceLedger{}).Count(&ledgers).Error)
	require.Zero(t, ledgers)
	require.NoError(t, db.First(current, current.ID).Error)
	require.Equal(t, USDTTopUpStatusPending, current.Status)
}

func TestUSDTSettlementRejectsTransferOutsideOrderEvidence(t *testing.T) {
	db, user, order, transfer, settledAt := setupUSDTSettlementTest(t, "usdt-settle-invalid")
	transfer.AmountMicros++

	_, err := SettleUSDTTopUp(transfer, settledAt)

	require.ErrorIs(t, err, ErrUSDTTopUpTransferMismatch)
	var reloadedUser User
	require.NoError(t, db.First(&reloadedUser, user.Id).Error)
	require.Zero(t, reloadedUser.Quota)
	var reloadedOrder USDTTopUpOrder
	require.NoError(t, db.First(&reloadedOrder, order.ID).Error)
	require.Equal(t, USDTTopUpStatusPending, reloadedOrder.Status)
}

func TestUSDTSettlementFutureBlockClockBoundary(t *testing.T) {
	for _, tc := range []struct {
		name                             string
		lead                             time.Duration
		nearDeadline, synthetic, applied bool
	}{
		{name: "exactly 30 seconds", lead: 30 * time.Second, applied: true},
		{name: "past clock limit", lead: 30*time.Second + time.Millisecond},
		{name: "past payment deadline", lead: time.Second, nearDeadline: true},
		{name: "synthetic gets no drift", lead: time.Millisecond, synthetic: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, _, order, transfer, at := setupUSDTSettlementTest(t, "future-block")
			at = at.Add(123 * time.Millisecond)
			if tc.nearDeadline {
				at = time.Unix(order.ExpiresAt, 0)
			}
			if !tc.synthetic {
				transfer.TxID = strings.Repeat("d", 64)
			}
			transfer.BlockTimestampMS = at.Add(tc.lead).UnixMilli()
			result, err := SettleUSDTTopUp(transfer, at)
			if tc.applied {
				require.NoError(t, err)
				require.True(t, result.Applied)
				require.Equal(t, transfer.BlockTimestampMS, *result.Order.BlockTimestampMS)
			} else {
				require.ErrorIs(t, err, ErrUSDTTopUpTransferMismatch)
				var count int64
				require.NoError(t, db.Model(&BalanceLedger{}).Count(&count).Error)
				require.Zero(t, count)
			}
		})
	}
}

func TestUSDTSettlementCacheFailureIsPostCommitAndRetrySafe(t *testing.T) {
	db, user, order, transfer, settledAt := setupUSDTSettlementTest(t, "usdt-settle-cache")
	originalSync := balanceLedgerCacheSync
	balanceLedgerCacheSync = func(int) error { return errors.New("synthetic cache outage") }
	t.Cleanup(func() { balanceLedgerCacheSync = originalSync })

	result, err := SettleUSDTTopUp(transfer, settledAt)

	require.ErrorIs(t, err, ErrUSDTTopUpCacheSync)
	require.NotNil(t, result)
	require.True(t, result.Applied)
	assertUSDTSettlementPersisted(t, db, user, order, transfer, result.QuotaAdded)

	balanceLedgerCacheSync = func(int) error { return nil }
	replayed, err := SettleUSDTTopUp(transfer, settledAt.Add(time.Second))
	require.NoError(t, err)
	require.False(t, replayed.Applied)
	assertUSDTSettlementPersisted(t, db, user, order, transfer, result.QuotaAdded)
}

func TestUSDTSettlementAcceptsInWindowTransferWhileOrderIsConfirming(t *testing.T) {
	db, user, order, transfer, settledAt := setupUSDTSettlementTest(t, "usdt-settle-confirming")
	require.NoError(t, db.Model(&USDTTopUpOrder{}).Where("id = ?", order.ID).Update("status", USDTTopUpStatusConfirming).Error)

	result, err := SettleUSDTTopUp(transfer, settledAt.Add(11*time.Minute))

	require.NoError(t, err)
	require.True(t, result.Applied)
	assertUSDTSettlementPersisted(t, db, user, order, transfer, result.QuotaAdded)
}

func setupUSDTSettlementTest(t *testing.T, username string) (*gorm.DB, User, *USDTTopUpOrder, TRC20Transfer, time.Time) {
	t.Helper()
	db := setupBalanceLedgerTestDB(t)
	require.NoError(t, db.AutoMigrate(&TopUp{}, &USDTTopUpOrder{}, &USDTTopUpAmountLock{}))
	user := createBalanceLedgerTestUser(t, db, username, 0)
	createdAt := time.Date(2026, time.August, 26, 9, 0, 0, 0, time.UTC)
	order, err := CreateUSDTTopUpOrder(user.Id, 10, createdAt, testUSDTTopUpConfig())
	require.NoError(t, err)
	transfer := TRC20Transfer{
		TxID:             fmt.Sprintf("tx-%s", username),
		From:             "TSender1111111111111111111111111111",
		To:               order.ReceivingAddress,
		ContractAddress:  order.ContractAddress,
		AmountMicros:     order.PayAmountMicros,
		BlockTimestampMS: createdAt.Add(time.Second).UnixMilli(),
	}
	return db, user, order, transfer, createdAt.Add(2 * time.Second)
}

func assertUSDTSettlementPersisted(t *testing.T, db *gorm.DB, user User, order *USDTTopUpOrder, transfer TRC20Transfer, quotaAdded int64) {
	t.Helper()
	var reloadedUser User
	require.NoError(t, db.First(&reloadedUser, user.Id).Error)
	require.Equal(t, int(quotaAdded), reloadedUser.Quota)
	var reloadedOrder USDTTopUpOrder
	require.NoError(t, db.First(&reloadedOrder, order.ID).Error)
	require.Equal(t, USDTTopUpStatusSettled, reloadedOrder.Status)
	require.Equal(t, transfer.TxID, dereferenceString(reloadedOrder.TxID))
	var topUp TopUp
	require.NoError(t, db.First(&topUp, order.TopUpID).Error)
	require.Equal(t, common.TopUpStatusSuccess, topUp.Status)
	var ledgers []BalanceLedger
	require.NoError(t, db.Find(&ledgers).Error)
	require.Len(t, ledgers, 2)
	require.Equal(t, "usdt-trc20:"+transfer.TxID, ledgers[0].IdempotencyKey)
	require.Equal(t, quotaAdded*20/21, ledgers[0].Delta)
	require.Equal(t, BalanceLedgerSourceUSDTTopUp, ledgers[0].SourceType)
	require.Equal(t, fmt.Sprintf("usdt-trc20-bonus:%d", order.ID), ledgers[1].IdempotencyKey)
	require.Equal(t, quotaAdded/21, ledgers[1].Delta)
	require.Equal(t, BalanceLedgerSourceUSDTTopUpBonus, ledgers[1].SourceType)
	require.Equal(t, ledgers[0].BalanceAfter, ledgers[1].BalanceBefore)
	require.Equal(t, int64(reloadedUser.Quota), ledgers[1].BalanceAfter)
}

func dereferenceString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
