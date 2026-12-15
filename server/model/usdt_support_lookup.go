package model

import (
	"time"

	"gorm.io/gorm"
)

// LookupUSDTSupportCredit returns no ownership, amounts or addresses.
func LookupUSDTSupportCredit(db *gorm.DB, hash string) (string, error) {
	var orders []USDTTopUpOrder
	err := db.Where("network = ? AND asset = ? AND contract_address = ? AND (tx_id = ? OR tx_id LIKE ?)",
		USDTTopUpNetworkTronMainnet, USDTTopUpAssetUSDT, USDTTopUpContractAddress, hash, hash+":%").
		Limit(33).Find(&orders).Error
	if err != nil {
		return "", err
	}
	if len(orders) > 32 {
		return "", ErrUSDTTopUpStateConflict
	}
	confirming := false
	for _, order := range orders {
		if tx := order.publicTxID(); tx == nil || *tx != hash {
			continue
		}
		switch order.Status {
		case USDTTopUpStatusSettled:
			if _, err := loadUSDTSettlementByOrder(db, order); err != nil {
				return "", err
			}
			return "credited", nil
		case USDTTopUpStatusConfirming:
			confirming = true
		}
	}
	if confirming {
		return "confirming", nil
	}
	return "", nil
}

func HasUSDTSupportOrderMatch(db *gorm.DB, transfer TRC20Transfer, now time.Time) (bool, error) {
	var orders []USDTTopUpOrder
	if err := db.Where("network = ? AND asset = ? AND receiving_address = ? AND contract_address = ? AND pay_amount_micros = ? AND status IN ? AND expires_at * 1000 >= ? AND created_at * 1000 <= ?",
		USDTTopUpNetworkTronMainnet, USDTTopUpAssetUSDT, transfer.To, transfer.ContractAddress, transfer.AmountMicros,
		[]string{USDTTopUpStatusPending, USDTTopUpStatusConfirming}, transfer.BlockTimestampMS,
		transfer.BlockTimestampMS+USDTTopUpClockDrift.Milliseconds()).Limit(2).Find(&orders).Error; err != nil {
		return false, err
	}
	if len(orders) != 1 || !USDTTopUpBlockFitsSettlementClock(transfer.TxID, transfer.BlockTimestampMS, now) {
		return false, nil
	}
	if orders[0].TxID != nil {
		if hash := orders[0].publicTxID(); hash == nil || *hash != transfer.TxID {
			return false, nil
		}
	}
	return usdtTopUpPaymentWindowMatches(db, orders[0], transfer.BlockTimestampMS, USDTTopUpClockDrift.Milliseconds())
}
