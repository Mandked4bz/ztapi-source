package model

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ListOpenUSDTTopUpOrders includes overdue orders until a completed scan
// has reconciled them. An outage must not shrink the next scan's window.
func ListOpenUSDTTopUpOrders() ([]USDTTopUpOrder, error) {
	if DB == nil {
		return nil, errors.New("database is not initialized")
	}
	var orders []USDTTopUpOrder
	err := DB.Where("status IN ?", []string{USDTTopUpStatusPending, USDTTopUpStatusConfirming}).
		Order("created_at ASC, id ASC").Find(&orders).Error
	return orders, err
}

// AdvanceScannedUSDTTopUpOrders only finalizes orders included in the
// caller's complete chain scan. Orders settled in the scan are excluded
// by the state predicate.
func AdvanceScannedUSDTTopUpOrders(ctx context.Context, ids []int64, scanStartedAt time.Time, confirmationGrace time.Duration) (int64, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	if DB == nil || confirmationGrace <= 0 {
		return 0, errors.New("invalid USDT scan expiry configuration")
	}
	if DB.Dialector.Name() == "sqlite" {
		usdtTopUpSQLiteMu.Lock()
		defer usdtTopUpSQLiteMu.Unlock()
	}

	statuses := []string{USDTTopUpStatusPending, USDTTopUpStatusConfirming}
	now, cutoff := scanStartedAt.Unix(), scanStartedAt.Add(-confirmationGrace).Unix()
	var expired int64
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for batch := range slices.Chunk(ids, 200) {
			var orders []USDTTopUpOrder
			query := tx.Where("id IN ? AND status IN ? AND expires_at <= ?", batch, statuses, now).Order("id")
			if tx.Dialector.Name() != "sqlite" {
				query = query.Clauses(clause.Locking{Strength: "UPDATE"})
			}
			if err := query.Find(&orders).Error; err != nil {
				return err
			}
			var confirmingIDs, expiredIDs []int64
			var topUpIDs []int
			for _, order := range orders {
				if order.ExpiresAt <= cutoff {
					expiredIDs = append(expiredIDs, order.ID)
					topUpIDs = append(topUpIDs, order.TopUpID)
				} else if order.Status == USDTTopUpStatusPending {
					confirmingIDs = append(confirmingIDs, order.ID)
				}
			}
			for _, transition := range []struct {
				ids  []int64
				from []string
				to   string
			}{
				{confirmingIDs, []string{USDTTopUpStatusPending}, USDTTopUpStatusConfirming},
				{expiredIDs, statuses, USDTTopUpStatusExpired},
			} {
				if len(transition.ids) == 0 {
					continue
				}
				result := tx.Model(&USDTTopUpOrder{}).Where("id IN ? AND status IN ?", transition.ids, transition.from).
					Updates(map[string]any{"status": transition.to, "updated_at": now})
				if result.Error != nil {
					return result.Error
				}
				if result.RowsAffected != int64(len(transition.ids)) {
					return ErrUSDTTopUpStateConflict
				}
			}
			if len(topUpIDs) > 0 {
				result := tx.Model(&TopUp{}).Where("id IN ? AND status = ?", topUpIDs, common.TopUpStatusPending).
					Update("status", common.TopUpStatusExpired)
				if result.Error != nil {
					return result.Error
				}
				if result.RowsAffected != int64(len(topUpIDs)) {
					return ErrUSDTTopUpStateConflict
				}
				expired += result.RowsAffected
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return expired, nil
}
