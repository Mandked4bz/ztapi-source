package model

import (
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	BalanceLedgerSourceUSDTTopUp      = "usdt_topup_settlement"
	BalanceLedgerSourceUSDTTopUpBonus = "usdt_topup_bonus"
	usdtTopUpBonusDivisor             = int64(20) // 5%
)

var (
	ErrUSDTTopUpTransferMismatch  = errors.New("TRC-20 transfer does not match an open USDT topup")
	ErrUSDTTopUpTransferAmbiguous = errors.New("TRC-20 transfer matches multiple USDT topups")
	ErrUSDTTopUpCacheSync         = errors.New("USDT topup committed but user cache synchronization failed")
)

type TRC20Transfer struct {
	TxID             string
	From             string
	To               string
	ContractAddress  string
	AmountMicros     int64
	BlockTimestampMS int64
}

type USDTSettlementResult struct {
	Order       *USDTTopUpOrder
	TopUp       *TopUp
	Ledger      *BalanceLedger
	BonusLedger *BalanceLedger
	PaidQuota   int64
	BonusQuota  int64
	QuotaAdded  int64
	Applied     bool
}

func SettleUSDTTopUp(transfer TRC20Transfer, settledAt time.Time) (*USDTSettlementResult, error) {
	return settleUSDTTopUp(transfer, settledAt, 0)
}

// SettleScannedUSDTTopUp must not credit an order that appeared after the
// watcher's scan started, even if it now matches the same amount.
func SettleScannedUSDTTopUp(transfer TRC20Transfer, settledAt time.Time, orderID int64) (*USDTSettlementResult, error) {
	if orderID <= 0 {
		return nil, ErrUSDTTopUpTransferMismatch
	}
	return settleUSDTTopUp(transfer, settledAt, orderID)
}

func settleUSDTTopUp(transfer TRC20Transfer, settledAt time.Time, expectedOrderID int64) (*USDTSettlementResult, error) {
	if err := validateUSDTSettlementTransfer(transfer); err != nil {
		return nil, err
	}
	raw, realHash := CanonicalTRONTransactionID(transfer.TxID)
	scopedReference := ""
	driftMS := int64(0)
	if realHash {
		transfer.TxID = raw
		scopedReference = usdtSettlementReference(raw, transfer.AmountMicros)
		driftMS = USDTTopUpClockDrift.Milliseconds()
		if transfer.ContractAddress != USDTTopUpContractAddress || transfer.AmountMicros < 1_000_000 {
			return nil, ErrUSDTTopUpTransferMismatch
		}
	}
	if !USDTTopUpBlockFitsSettlementClock(transfer.TxID, transfer.BlockTimestampMS, settledAt) {
		return nil, ErrUSDTTopUpTransferMismatch
	}
	if DB == nil {
		return nil, errors.New("database is not initialized")
	}
	if DB.Dialector.Name() == "sqlite" {
		usdtTopUpSQLiteMu.Lock()
		balanceLedgerSQLiteMu.Lock()
		defer balanceLedgerSQLiteMu.Unlock()
		defer usdtTopUpSQLiteMu.Unlock()
	}

	settledAt = settledAt.UTC()
	var result *USDTSettlementResult
	// A replay or a transfer without a matching order must not write even
	// bookkeeping rows. Recheck the match under lock only on the write path.
	err := DB.Transaction(func(tx *gorm.DB) error {
		_, existing, err := findUSDTSettlementReplay(tx, transfer, scopedReference)
		if err != nil {
			return err
		}
		if existing != nil {
			result = existing
			return nil
		}
		orderID, err := findUSDTSettlementOrderID(tx, transfer, driftMS)
		if err != nil {
			return err
		}
		if expectedOrderID != 0 && orderID != expectedOrderID {
			return ErrUSDTTopUpTransferAmbiguous
		}
		return nil
	}, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	if result != nil {
		return syncUSDTSettlementResult(result)
	}
	err = DB.Transaction(func(tx *gorm.DB) error {
		rowLock := tx.Dialector.Name() != "sqlite"
		if rowLock {
			// Serialize replays before the first consistent read, rather than
			// locking gaps in the unique transaction-reference index.
			if err := lockUSDTTopUpAmount(tx, usdtRawHashLockKey(transfer.TxID), settledAt.Unix()); err != nil {
				return err
			}
		}
		if realHash {
			if err := lockUSDTTopUpAmount(tx, transfer.AmountMicros/1_000_000, settledAt.Unix()); err != nil {
				return err
			}
		}
		anchor, existing, err := findUSDTSettlementReplay(tx, transfer, scopedReference)
		if err != nil {
			return err
		}
		if existing != nil {
			result = existing
			return nil
		}
		reference := transfer.TxID
		if realHash && anchor != nil {
			if anchor.BlockTimestampMS == nil || *anchor.BlockTimestampMS != transfer.BlockTimestampMS ||
				anchor.ContractAddress != transfer.ContractAddress || anchor.PayAmountMicros == transfer.AmountMicros {
				return ErrUSDTTopUpTransferMismatch
			}
			if _, err := loadUSDTSettlementByOrder(tx, *anchor); err != nil {
				return fmt.Errorf("%w: invalid raw settlement anchor: %v", ErrUSDTTopUpStateConflict, err)
			}
			reference = scopedReference
		} else if realHash {
			// A scoped-only history has no rollback-safe interpretation.
			// Do not create or repair an anchor by crediting another order.
			var orphan USDTTopUpOrder
			err := tx.Select("id").Where("tx_id LIKE ?", raw+":%").Take(&orphan).Error
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				if err != nil {
					return err
				}
				return ErrUSDTTopUpStateConflict
			}
		}
		orderID, err := findUSDTSettlementOrderID(tx, transfer, driftMS)
		if err != nil {
			return err
		}
		if expectedOrderID != 0 && orderID != expectedOrderID {
			return ErrUSDTTopUpTransferAmbiguous
		}
		var order USDTTopUpOrder
		orderQuery := tx.Where("id = ?", orderID)
		if rowLock {
			orderQuery = orderQuery.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := orderQuery.Take(&order).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrUSDTTopUpTransferMismatch
			}
			return err
		}
		if (order.Status != USDTTopUpStatusPending && order.Status != USDTTopUpStatusConfirming) ||
			order.PayAmountMicros != transfer.AmountMicros || order.ReceivingAddress != transfer.To ||
			order.ContractAddress != transfer.ContractAddress || order.CreatedAt*1000 > transfer.BlockTimestampMS+driftMS ||
			order.ExpiresAt*1000 < transfer.BlockTimestampMS {
			return ErrUSDTTopUpTransferMismatch
		}
		if realHash {
			if order.Network != USDTTopUpNetworkTronMainnet || order.Asset != USDTTopUpAssetUSDT ||
				order.PayAmountMicros != order.ExactPayAmountMicros() {
				return ErrUSDTTopUpStateConflict
			}
			valid, err := usdtTopUpPaymentWindowMatches(tx, order, transfer.BlockTimestampMS, driftMS)
			if err != nil {
				return err
			}
			if !valid {
				return ErrUSDTTopUpTransferAmbiguous
			}
		}

		var topUp TopUp
		topUpQuery := tx.Where("id = ?", order.TopUpID)
		if tx.Dialector.Name() != "sqlite" {
			topUpQuery = topUpQuery.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := topUpQuery.First(&topUp).Error; err != nil {
			return err
		}
		if topUp.Status != common.TopUpStatusPending || topUp.PaymentProvider != PaymentProviderUSDTTRC20 || topUp.UserId != order.UserID {
			return ErrUSDTTopUpStateConflict
		}

		var user User
		userQuery := tx.Unscoped().Where("id = ?", order.UserID)
		if tx.Dialector.Name() != "sqlite" {
			userQuery = userQuery.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := userQuery.First(&user).Error; err != nil {
			return err
		}
		paidQuota := adminTopUpQuota(&topUp)
		if paidQuota <= 0 {
			return ErrUSDTTopUpInvalidAmount
		}
		bonusQuota := paidQuota / usdtTopUpBonusDivisor
		if bonusQuota <= 0 {
			return ErrUSDTTopUpInvalidAmount
		}
		paidBalance, err := checkedBalanceLedgerSum(int64(user.Quota), paidQuota)
		if err != nil {
			return err
		}
		nextBalance, err := checkedBalanceLedgerSum(paidBalance, bonusQuota)
		if err != nil {
			return err
		}
		ledger := BalanceLedger{
			UserID:         user.Id,
			Delta:          paidQuota,
			BalanceBefore:  int64(user.Quota),
			BalanceAfter:   paidBalance,
			Reason:         "confirmed USDT TRC-20 service-credit topup",
			IdempotencyKey: "usdt-trc20:" + reference,
			RequestID:      order.TradeNo,
			SourceType:     BalanceLedgerSourceUSDTTopUp,
			CreatedAt:      settledAt,
		}
		if len(ledger.IdempotencyKey) > BalanceLedgerIdempotencyKeyMaxLength {
			return ErrBalanceLedgerIdempotencyKeyTooLong
		}
		if err := tx.Create(&ledger).Error; err != nil {
			return err
		}
		bonusLedger := BalanceLedger{
			UserID:         user.Id,
			Delta:          bonusQuota,
			BalanceBefore:  paidBalance,
			BalanceAfter:   nextBalance,
			Reason:         "5% USDT topup promotional bonus",
			IdempotencyKey: fmt.Sprintf("usdt-trc20-bonus:%d", order.ID),
			RequestID:      order.TradeNo,
			SourceType:     BalanceLedgerSourceUSDTTopUpBonus,
			CreatedAt:      settledAt,
		}
		if err := tx.Create(&bonusLedger).Error; err != nil {
			return err
		}
		if err := tx.Unscoped().Model(&User{}).Where("id = ?", user.Id).Updates(balanceLedgerUserUpdates(user, nextBalance, false)).Error; err != nil {
			return err
		}

		completeTime := settledAt.Unix()
		topUpUpdate := tx.Model(&TopUp{}).Where("id = ? AND status = ?", topUp.Id, common.TopUpStatusPending).Updates(map[string]interface{}{
			"status": common.TopUpStatusSuccess, "complete_time": completeTime,
		})
		if topUpUpdate.Error != nil {
			return topUpUpdate.Error
		}
		if topUpUpdate.RowsAffected != 1 {
			return ErrUSDTTopUpStateConflict
		}

		txID := reference
		txFrom := transfer.From
		blockTimestamp := transfer.BlockTimestampMS
		orderUpdate := tx.Model(&USDTTopUpOrder{}).Where(
			"id = ? AND status IN ?",
			order.ID,
			[]string{USDTTopUpStatusPending, USDTTopUpStatusConfirming},
		).Updates(map[string]interface{}{
			"status":             USDTTopUpStatusSettled,
			"tx_id":              txID,
			"tx_from":            txFrom,
			"block_timestamp_ms": blockTimestamp,
			"settled_at":         completeTime,
			"updated_at":         completeTime,
		})
		if orderUpdate.Error != nil {
			return orderUpdate.Error
		}
		if orderUpdate.RowsAffected != 1 {
			return ErrUSDTTopUpStateConflict
		}
		if err := promoteZTAPIClientTrialTx(tx, user.Id, settledAt); err != nil {
			return err
		}

		order.Status = USDTTopUpStatusSettled
		order.TxID = &txID
		order.TxFrom = &txFrom
		order.BlockTimestampMS = &blockTimestamp
		order.SettledAt = &completeTime
		order.UpdatedAt = completeTime
		topUp.Status = common.TopUpStatusSuccess
		topUp.CompleteTime = completeTime
		result = &USDTSettlementResult{
			Order: &order, TopUp: &topUp, Ledger: &ledger, BonusLedger: &bonusLedger,
			PaidQuota: paidQuota, BonusQuota: bonusQuota, QuotaAdded: paidQuota + bonusQuota, Applied: true,
		}
		return nil
	})
	if err != nil {
		if _, recovered, recoverErr := findUSDTSettlementReplay(DB, transfer, scopedReference); recoverErr == nil && recovered != nil {
			result = recovered
		} else {
			return nil, err
		}
	}
	return syncUSDTSettlementResult(result)
}

func syncUSDTSettlementResult(result *USDTSettlementResult) (*USDTSettlementResult, error) {
	if result == nil || result.Ledger == nil {
		return nil, ErrUSDTTopUpStateConflict
	}
	if syncErr := balanceLedgerCacheSync(result.Order.UserID); syncErr != nil {
		return result, fmt.Errorf("%w: ledger %d is committed", ErrUSDTTopUpCacheSync, result.Ledger.ID)
	}
	return result, nil
}

func findUSDTSettlementOrderID(tx *gorm.DB, transfer TRC20Transfer, driftMS int64) (int64, error) {
	var candidates []USDTTopUpOrder
	err := tx.Select("id").Where(
		"status IN ? AND pay_amount_micros = ? AND receiving_address = ? AND contract_address = ? AND created_at * 1000 <= ? AND expires_at * 1000 >= ?",
		[]string{USDTTopUpStatusPending, USDTTopUpStatusConfirming}, transfer.AmountMicros, transfer.To,
		transfer.ContractAddress, transfer.BlockTimestampMS+driftMS, transfer.BlockTimestampMS,
	).Limit(2).Find(&candidates).Error
	if err != nil {
		return 0, err
	}
	switch len(candidates) {
	case 0:
		return 0, ErrUSDTTopUpTransferMismatch
	case 1:
		return candidates[0].ID, nil
	default:
		return 0, ErrUSDTTopUpTransferAmbiguous
	}
}

// USDTTopUpBlockFitsSettlementClock compares chain time to the local clock, not
// to the order's payment deadline. Only confirmed-chain hash inputs use drift.
func USDTTopUpBlockFitsSettlementClock(txID string, blockMS int64, settledAt time.Time) bool {
	if _, realHash := CanonicalTRONTransactionID(txID); realHash {
		settledAt = settledAt.Add(USDTTopUpClockDrift)
	}
	return blockMS > 0 && blockMS <= settledAt.UnixMilli()
}

func usdtRawHashLockKey(canonical string) int64 {
	digest := sha256.Sum256([]byte(canonical))
	return ^int64(binary.BigEndian.Uint64(digest[:8]) & math.MaxInt64)
}

func findUSDTSettlementReplay(db *gorm.DB, transfer TRC20Transfer, scopedReference string) (*USDTTopUpOrder, *USDTSettlementResult, error) {
	var anchor *USDTTopUpOrder
	var rawOrder USDTTopUpOrder
	err := db.Where("tx_id = ?", transfer.TxID).Take(&rawOrder).Error
	if err == nil {
		anchor = &rawOrder
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, err
	}
	var orders []USDTTopUpOrder
	if scopedReference != "" {
		if err := db.Where("tx_id = ?", scopedReference).Limit(2).Find(&orders).Error; err != nil {
			return nil, nil, err
		}
		if len(orders) > 0 {
			if anchor == nil || anchor.Status != USDTTopUpStatusSettled ||
				anchor.BlockTimestampMS == nil || *anchor.BlockTimestampMS != transfer.BlockTimestampMS ||
				anchor.ContractAddress != transfer.ContractAddress {
				return nil, nil, ErrUSDTTopUpStateConflict
			}
		}
		var legacy []USDTTopUpOrder
		// Amount restricts the historic lookup to its indexed cohort. LOWER
		// recognizes any case previously persisted for the naked chain hash.
		if err := db.Where("pay_amount_micros = ? AND LOWER(tx_id) = ?", transfer.AmountMicros, transfer.TxID).
			Limit(2).Find(&legacy).Error; err != nil {
			return nil, nil, err
		}
		orders = append(orders, legacy...)
	} else if anchor != nil {
		orders = append(orders, rawOrder)
	}
	if len(orders) == 0 {
		return anchor, nil, nil
	}
	if len(orders) != 1 || !settlementEvidenceMatches(&orders[0], transfer) {
		return nil, nil, ErrUSDTTopUpTransferMismatch
	}
	result, err := loadUSDTSettlementByOrder(db, orders[0])
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, ErrUSDTTopUpStateConflict
	}
	return anchor, result, err
}

func loadUSDTSettlementByOrder(db *gorm.DB, order USDTTopUpOrder) (*USDTSettlementResult, error) {
	var topUp TopUp
	if err := db.First(&topUp, order.TopUpID).Error; err != nil {
		return nil, err
	}
	var ledger BalanceLedger
	if err := db.Where("idempotency_key = ?", "usdt-trc20:"+*order.TxID).First(&ledger).Error; err != nil {
		return nil, err
	}
	if order.Status != USDTTopUpStatusSettled || topUp.Status != common.TopUpStatusSuccess ||
		ledger.SourceType != BalanceLedgerSourceUSDTTopUp || ledger.UserID != order.UserID || ledger.RequestID != order.TradeNo {
		return nil, ErrUSDTTopUpStateConflict
	}
	var bonusLedger BalanceLedger
	if err := db.Where("idempotency_key = ?", fmt.Sprintf("usdt-trc20-bonus:%d", order.ID)).First(&bonusLedger).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		if strings.Contains(*order.TxID, ":") {
			return nil, ErrUSDTTopUpStateConflict
		}
		// Settlements created before the bonus campaign have only the paid ledger.
		// Replays must remain read-only and must never grant a retroactive bonus.
		return &USDTSettlementResult{
			Order: &order, TopUp: &topUp, Ledger: &ledger,
			PaidQuota: ledger.Delta, QuotaAdded: ledger.Delta, Applied: false,
		}, nil
	}
	return &USDTSettlementResult{
		Order: &order, TopUp: &topUp, Ledger: &ledger, BonusLedger: &bonusLedger,
		PaidQuota: ledger.Delta, BonusQuota: bonusLedger.Delta,
		QuotaAdded: ledger.Delta + bonusLedger.Delta, Applied: false,
	}, nil
}

func validateUSDTSettlementTransfer(transfer TRC20Transfer) error {
	if strings.TrimSpace(transfer.TxID) == "" || strings.Contains(transfer.TxID, ":") || strings.TrimSpace(transfer.From) == "" || strings.TrimSpace(transfer.To) == "" || strings.TrimSpace(transfer.ContractAddress) == "" || transfer.AmountMicros <= 0 || transfer.BlockTimestampMS <= 0 {
		return ErrUSDTTopUpTransferMismatch
	}
	return nil
}

func settlementEvidenceMatches(order *USDTTopUpOrder, transfer TRC20Transfer) bool {
	if order == nil {
		return false
	}
	txID := order.publicTxID()
	if txID == nil {
		return false
	}
	if raw, scoped := CanonicalTRONTransactionID(transfer.TxID); scoped {
		historical, valid := CanonicalTRONTransactionID(*txID)
		if !valid || raw != historical || order.TxFrom == nil || *order.TxFrom != transfer.From {
			return false
		}
	} else if *txID != transfer.TxID {
		return false
	}
	return order.PayAmountMicros == transfer.AmountMicros &&
		order.ReceivingAddress == transfer.To &&
		order.ContractAddress == transfer.ContractAddress &&
		order.BlockTimestampMS != nil && *order.BlockTimestampMS == transfer.BlockTimestampMS
}

// An early block can only use drift tolerance if no earlier order used the
// same address, contract and amount. Overlapping historical reservations
// also disqualify a strict-window match.
func usdtTopUpPaymentWindowMatches(tx *gorm.DB, order USDTTopUpOrder, blockMS, driftMS int64) (bool, error) {
	createdMS := order.CreatedAt * 1000
	if blockMS < createdMS-driftMS || blockMS > order.ExpiresAt*1000 {
		return false, nil
	}
	q := tx.Model(&USDTTopUpOrder{}).Where(
		"pay_amount_micros = ? AND receiving_address = ? AND contract_address = ? AND (created_at < ? OR (created_at = ? AND id < ?))",
		order.PayAmountMicros, order.ReceivingAddress, order.ContractAddress, order.CreatedAt, order.CreatedAt, order.ID,
	)
	if blockMS >= createdMS {
		q = q.Where("(expires_at * 1000 >= ? OR cooldown_until * 1000 > ?)", blockMS, blockMS)
	}
	var prior USDTTopUpOrder
	err := q.Select("id").Take(&prior).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return true, nil
	}
	return false, err
}
