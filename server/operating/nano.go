package operating

import (
	"errors"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Separately disclose losses; supplier-wide spending may already include
// these receipts. Do not subtract them again from supplier cash balances.
type NanoLossSummary struct {
	Unknown       int64           `json:"unconfirmed_count"`
	Billed        int64           `json:"billed_count"`
	SupplierQuota int64           `json:"supplier_quota"`
	LossCNY       decimal.Decimal `json:"confirmed_loss_cny"`
	LossU         decimal.Decimal `json:"confirmed_loss_u"`
}

func readNanoLosses(tx *gorm.DB, w Window) (*NanoLossSummary, error) {
	var rows []struct {
		State    string
		Known    int
		N, Total int64
	}
	err := tx.Model(&model.NanoReceipt{}).Select("state, CASE WHEN billed_at <= ? THEN 1 ELSE 0 END AS known, COUNT(*) AS n, SUM(supplier_quota) AS total", w.cutoff.UTC()).
		Where("state IN ? AND created_at >= ? AND created_at < ? AND created_at <= ?", []string{model.NanoUnknown, model.NanoLoss}, w.start.UTC(), w.end.UTC(), w.cutoff.UTC()).
		Group("state, known").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	s := new(NanoLossSummary)
	for _, r := range rows {
		if (r.State == model.NanoUnknown && (r.Total != 0 || r.Known == 1)) || (r.State == model.NanoLoss && r.Total != 100000*r.N) {
			return nil, errors.New("invalid image supplier loss")
		}
		if r.Known == 0 {
			s.Unknown += r.N
			continue
		}
		s.Billed += r.N
		s.SupplierQuota += r.Total
	}
	s.LossCNY = decimal.NewFromInt(s.SupplierQuota).DivRound(decimal.NewFromInt(500000), 6)
	s.LossU = s.LossCNY.DivRound(decimal.New(663, -2), 12)
	return s, nil
}
