package operating

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"regexp"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const ManualSupplierOption = "ZTAPIOperatingManualSupplierBalances"

var supplierDecimal = regexp.MustCompile(`^[0-9]{1,10}(?:\.[0-9]{1,12})?$`)

type ManualSupplierSnapshot struct {
	YunxinPoints       string     `json:"yunxin_points"`
	XcloudNominalUSD   string     `json:"xcloud_nominal_usd"`
	ObservedAt         time.Time  `json:"observed_at"`
	YunxinObservedAt   *time.Time `json:"yunxin_observed_at,omitempty"`
	XcloudObservedAt   *time.Time `json:"xcloud_observed_at,omitempty"`
	QianxingNominalUSD string     `json:"qianxing_nominal_usd,omitempty"`
	QianxingObservedAt *time.Time `json:"qianxing_observed_at,omitempty"`
	Revision           string     `json:"revision,omitempty"`
}

type manualSupplierDraft struct {
	YunxinPoints     string `json:"yunxin_points"`
	XcloudNominalUSD string `json:"xcloud_nominal_usd"`
}

func manualSupplierDraftFromEnv(now time.Time) *manualSupplierDraft {
	s, err := NewManualSupplierSnapshot(os.Getenv("ZTAPI_OPERATING_DRAFT_YUNXIN_POINTS"), os.Getenv("ZTAPI_OPERATING_DRAFT_XCLOUD_NOMINAL_USD"), now)
	if err != nil {
		return nil
	}
	return &manualSupplierDraft{s.YunxinPoints, s.XcloudNominalUSD}
}

type supplierQuoteWeek struct {
	cost            decimal.Decimal
	quoted, settled int
}

func NewManualSupplierSnapshot(points, nominal string, now time.Time) (ManualSupplierSnapshot, error) {
	if !supplierDecimal.MatchString(points) || !supplierDecimal.MatchString(nominal) || now.IsZero() {
		return ManualSupplierSnapshot{}, errors.New("invalid supplier balances")
	}
	a, aErr := decimal.NewFromString(points)
	b, bErr := decimal.NewFromString(nominal)
	if aErr != nil || bErr != nil || !saneSupplierNum(&a) || !saneSupplierNum(&b) {
		return ManualSupplierSnapshot{}, errors.New("invalid supplier balances")
	}
	return ManualSupplierSnapshot{YunxinPoints: a.String(), XcloudNominalUSD: b.String(), ObservedAt: now.UTC()}, nil
}

func (s ManualSupplierSnapshot) WithQianxingBalance(nominal string, at time.Time) (ManualSupplierSnapshot, error) {
	value, err := decimal.NewFromString(nominal)
	if !supplierDecimal.MatchString(nominal) || err != nil || !saneSupplierNum(&value) || at.IsZero() {
		return ManualSupplierSnapshot{}, errors.New("invalid Qianxing supplier balance")
	}
	at = at.UTC()
	s.QianxingNominalUSD, s.QianxingObservedAt = value.String(), &at
	return s, nil
}

func (s ManualSupplierSnapshot) WithLegacyBalances(points, nominal *string, at time.Time) (ManualSupplierSnapshot, error) {
	y, x := s.YunxinPoints, s.XcloudNominalUSD
	if points != nil {
		y = *points
	}
	if nominal != nil {
		x = *nominal
	}
	updated, err := NewManualSupplierSnapshot(y, x, at)
	if err != nil {
		return ManualSupplierSnapshot{}, err
	}
	s.YunxinPoints, s.XcloudNominalUSD = updated.YunxinPoints, updated.XcloudNominalUSD
	switch {
	case points != nil && nominal != nil:
		s.ObservedAt = updated.ObservedAt
		s.YunxinObservedAt, s.XcloudObservedAt = nil, nil
	case points != nil:
		s.YunxinObservedAt = &updated.ObservedAt
	case nominal != nil:
		s.XcloudObservedAt = &updated.ObservedAt
	}
	return s, nil
}

func ReadManualSupplierSnapshot(db *gorm.DB) (*ManualSupplierSnapshot, string, error) {
	var entry model.Option
	if err := db.Take(&entry, &model.Option{Key: ManualSupplierOption}).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, "", nil
		}
		return nil, "", err
	}
	var wire ManualSupplierSnapshot
	if len(entry.Value) > 512 || common.UnmarshalJsonStr(entry.Value, &wire) != nil || wire.Revision != "" {
		return nil, "", errors.New("invalid stored supplier snapshot")
	}
	snapshot, err := NewManualSupplierSnapshot(wire.YunxinPoints, wire.XcloudNominalUSD, wire.ObservedAt)
	if err != nil {
		return nil, "", err
	}
	for _, at := range []*time.Time{wire.YunxinObservedAt, wire.XcloudObservedAt} {
		if at != nil && at.IsZero() {
			return nil, "", errors.New("invalid stored supplier observation")
		}
	}
	snapshot.YunxinObservedAt, snapshot.XcloudObservedAt = wire.YunxinObservedAt, wire.XcloudObservedAt
	if wire.QianxingNominalUSD != "" {
		at := wire.ObservedAt
		if wire.QianxingObservedAt != nil {
			at = *wire.QianxingObservedAt
		}
		snapshot, err = snapshot.WithQianxingBalance(wire.QianxingNominalUSD, at)
		if err != nil {
			return nil, "", err
		}
	} else if wire.QianxingObservedAt != nil {
		return nil, "", errors.New("invalid stored Qianxing observation")
	}
	digest := sha256.Sum256([]byte(entry.Value))
	snapshot.Revision = hex.EncodeToString(digest[:])
	return &snapshot, entry.Value, nil
}

func (b *book) manualSupplierEvidence(s *ManualSupplierSnapshot) {
	if s == nil || s.ObservedAt.After(b.window.cutoff) {
		return
	}
	b.report.ManualSupplierSnapshot = s
	points, _ := decimal.NewFromString(s.YunxinPoints)
	nominal, _ := decimal.NewFromString(s.XcloudNominalUSD)
	yAt, xAt := s.ObservedAt, s.ObservedAt
	if s.YunxinObservedAt != nil {
		yAt = *s.YunxinObservedAt
	}
	if s.XcloudObservedAt != nil {
		xAt = *s.XcloudObservedAt
	}
	y := supplierWatermark{Supplier: "yunxin", Currency: "CNY_POINT", ObservedAt: yAt, Balance: &points, Source: "manual", Stale: b.window.cutoff.Sub(yAt) > 24*time.Hour}
	x := supplierWatermark{Supplier: "xcloud", Currency: "USD_CREDIT", ObservedAt: xAt, Balance: &nominal, Source: "manual", Stale: b.window.cutoff.Sub(xAt) > 24*time.Hour}
	if fx := b.report.Totals.CNYPerU; fx != nil {
		u := points.Shift(-2).DivRound(*fx, 12)
		y.CashBalanceU = &u
	}
	if fx := b.report.Coverage.XcloudCashFactor; fx != nil {
		u := nominal.Mul(*fx).Round(12)
		x.CashBalanceU = &u
	}
	type supplierRow struct {
		a        *supplierWatermark
		provider string
	}
	rows := []supplierRow{{&y, "Yunxin"}, {&x, "Xcloud"}}
	if s.QianxingNominalUSD != "" && s.QianxingObservedAt != nil && !s.QianxingObservedAt.After(b.window.cutoff) {
		balance, _ := decimal.NewFromString(s.QianxingNominalUSD)
		q := &supplierWatermark{Supplier: "qianxing", Currency: "USD_CREDIT", ObservedAt: *s.QianxingObservedAt,
			Balance: &balance, Source: "manual", Stale: b.window.cutoff.Sub(*s.QianxingObservedAt) > 24*time.Hour}
		if fx := b.report.Totals.CNYPerU; fx != nil {
			cash := balance.DivRound(*fx, 12)
			q.CashBalanceU = &cash
		}
		rows = append(rows, supplierRow{q, "Qianxing"})
	}
	for _, row := range rows {
		a := row.a
		if a.ObservedAt.After(b.window.cutoff) {
			continue
		}
		w := b.supplierWeek[row.provider]
		a.QuoteCount, a.SettledCount = w.quoted, w.settled
		a.RunwayBasis = "quote_7_closed_days"
		if w.cost.IsPositive() {
			avg := w.cost.DivRound(decimal.NewFromInt(7), 12)
			a.DailyQuoteU = &avg
			if a.CashBalanceU != nil {
				days := a.CashBalanceU.Mul(decimal.NewFromInt(7)).DivRound(w.cost, 2)
				a.RunwayDays = &days
			}
		}
		found := false
		for i, existing := range b.report.SupplierBalances {
			if existing.Supplier == a.Supplier {
				if a.ObservedAt.After(existing.ObservedAt) {
					b.report.SupplierBalances[i] = *a
				}
				found = true
				break
			}
		}
		if !found {
			b.report.SupplierBalances = append(b.report.SupplierBalances, *a)
		}
	}
	b.report.Coverage.SupplierBalanceFresh = len(b.report.SupplierBalances) == len(rows)
	for _, balance := range b.report.SupplierBalances {
		b.report.Coverage.SupplierBalanceFresh = b.report.Coverage.SupplierBalanceFresh && !balance.Stale
	}
}
