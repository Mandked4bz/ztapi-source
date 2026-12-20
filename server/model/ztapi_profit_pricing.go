package model

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/types"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Profit pricing uses the verified procurement envelope, not a mutable draft's
// headline input cost. The factor is kept as a fraction until the last step.
type ZTAPIProfitBasis struct {
	FXPolicyID int64  `json:"fx_policy_id"`
	FX         string `json:"fx_cny_per_u"`
	ObservedAt int64  `json:"observed_at"`
	NetPerUnit string `json:"net_u_per_credit"`
	NetCNY100  string `json:"net_cny_per_100_paid_u"`
}

type ZTAPIProfitBucket struct {
	Key        string `json:"key"`
	CostU      string `json:"cost_u"`
	SaleU      string `json:"sale_u"`
	MinSaleU   string `json:"min_sale_u"`
	ProfitPct  string `json:"profit_pct"`
	QuoteOnly  bool   `json:"quote_only"`
	MeetsFloor bool   `json:"meets_floor"`
}

type ZTAPIProfitCatalog struct {
	Basis   ZTAPIProfitBasis               `json:"basis"`
	Buckets map[string][]ZTAPIProfitBucket `json:"buckets"`
}

var ErrZTAPIProfitPricing = errors.New("invalid or unverified profit pricing")

func ztapiProfitDecimal(raw string) (decimal.Decimal, error) {
	if raw == "" || len(raw) > 40 || strings.Count(raw, ".") > 1 || strings.Trim(raw, "0123456789.") != "" {
		return decimal.Zero, ErrZTAPIProfitPricing
	}
	d, err := decimal.NewFromString(raw)
	if err != nil || d.IsNegative() || d.Exponent() < -30 || d.GreaterThan(decimal.New(1, 12)) {
		return decimal.Zero, ErrZTAPIProfitPricing
	}
	return d, nil
}

func ztapiProfitFraction(fx decimal.Decimal) (decimal.Decimal, decimal.Decimal, error) {
	if !ztapiFXRateInRange(fx) {
		return decimal.Zero, decimal.Zero, ErrZTAPIProfitPricing
	}
	netCNY := decimal.RequireFromString("6.58").Sub(fx.Mul(decimal.RequireFromString("0.05")))
	denominator := fx.Mul(decimal.RequireFromString("1.05"))
	return netCNY, denominator, nil
}

// ZTAPIProfitSale rounds upward at the persisted 8-decimal retail precision.
// The floor itself is enforced by cross multiplication, without division.
func ZTAPIProfitSale(cost, fx, pct decimal.Decimal) (decimal.Decimal, error) {
	n, d, err := ztapiProfitFraction(fx)
	if err != nil || cost.IsNegative() || pct.LessThan(decimal.NewFromInt(5)) || !pct.LessThan(decimal.NewFromInt(100)) {
		return decimal.Zero, ErrZTAPIProfitPricing
	}
	divisor := n.Mul(decimal.NewFromInt(1).Sub(pct.Shift(-2)))
	q, remainder := cost.Mul(d).QuoRem(divisor, 8)
	if !remainder.IsZero() {
		q = q.Add(decimal.New(1, -8))
	}
	if q.GreaterThanOrEqual(decimal.New(1, 12)) {
		return decimal.Zero, ErrZTAPIProfitPricing
	}
	return q, nil
}

func ZTAPIProfitPercent(cost, sale, fx decimal.Decimal) (decimal.Decimal, bool) {
	n, d, err := ztapiProfitFraction(fx)
	if err != nil || cost.IsNegative() || !sale.IsPositive() {
		return decimal.Zero, false
	}
	retained := sale.Mul(n)
	paidCost := cost.Mul(d)
	return retained.Sub(paidCost).Mul(decimal.NewFromInt(100)).DivRound(retained, 12), !retained.Mul(decimal.RequireFromString("0.95")).LessThan(paidCost)
}

func ztapiProfitBucket(item ZTAPIReferralPriceGateItem, fx decimal.Decimal) (ZTAPIProfitBucket, error) {
	var cost decimal.Decimal
	quoteOnly := false
	sale, err := ztapiProfitDecimal(item.CustomerRevenue)
	if err != nil {
		return ZTAPIProfitBucket{}, err
	}
	switch {
	case item.SampleAdmission != nil:
		if !validXcloudReferralSample(item) {
			return ZTAPIProfitBucket{}, ErrZTAPIProfitPricing
		}
		_, dimension, ok := strings.Cut(item.Key, "/tier:1/")
		rate, exists := item.SampleAdmission.Rates[dimension]
		if !ok || !exists {
			return ZTAPIProfitBucket{}, ErrZTAPIProfitPricing
		}
		cost, err = ztapiProfitDecimal(rate.QuotedCash)
		quoteOnly = true
	case strings.Contains(item.Key, "/spec:image_sale_"):
		if evaluateZTAPIImageSaleQuotedGateItem(item) != "" {
			return ZTAPIProfitBucket{}, ErrZTAPIProfitPricing
		}
		var evidence types.ZTAPIImageSaleReferralEvidence
		evidence, err = types.ParseZTAPIImageSaleReferralEvidence(item.Evidence)
		if err == nil {
			cost, err = ztapiProfitDecimal(evidence.Item.QuotedSupplierCostUSD)
		}
		quoteOnly = true // Per-image token assumptions are not a supplier hard cap.
	default:
		var supplier, usage, group, cash, fee decimal.Decimal
		for i, raw := range []string{item.SupplierCostUpperBound, item.UsageUpperBound, item.GroupMultiplier, item.CashMultiplier, item.PlatformFee} {
			v, parseErr := ztapiProfitDecimal(raw)
			if parseErr != nil {
				return ZTAPIProfitBucket{}, parseErr
			}
			*[]*decimal.Decimal{&supplier, &usage, &group, &cash, &fee}[i] = v
		}
		bonus, e := ztapiProfitDecimal(item.BonusRate)
		if e != nil || bonus.GreaterThan(decimal.NewFromInt(1)) || !usage.IsPositive() || !group.IsPositive() || !cash.IsPositive() {
			return ZTAPIProfitBucket{}, ErrZTAPIProfitPricing
		}
		cost = supplier.Mul(usage).Mul(group).Mul(cash).Add(fee)
	}
	if err != nil || (cost.IsZero() && !sale.IsZero()) || (sale.IsZero() && !cost.IsZero()) {
		return ZTAPIProfitBucket{}, ErrZTAPIProfitPricing
	}
	minimum, err := ZTAPIProfitSale(cost, fx, decimal.NewFromInt(5))
	if err != nil {
		return ZTAPIProfitBucket{}, err
	}
	if item.SampleAdmission != nil {
		guard, err := ZTAPIXcloudRetailFloor20261128(cost)
		if err != nil {
			return ZTAPIProfitBucket{}, err
		}
		minimum = decimal.Max(minimum, guard)
	}
	pct, pass := ZTAPIProfitPercent(cost, sale, fx)
	if cost.IsZero() && sale.IsZero() {
		pass = true
	}
	return ZTAPIProfitBucket{Key: item.Key, CostU: cost.String(), SaleU: sale.String(), MinSaleU: minimum.String(), ProfitPct: pct.String(), QuoteOnly: quoteOnly, MeetsFloor: pass}, nil
}

// Read from the protected cost envelope whose identity includes the exact
// active publication snapshots, procurement sources, groups and routes.
func ReadZTAPIProfitCatalog(ctx context.Context, db *gorm.DB, at time.Time) (ZTAPIProfitCatalog, error) {
	input, blockers, err := ProductionZTAPIReferralReadiness(ctx, db, at)
	if err != nil || len(blockers) != 0 || !input.PlatformFeeKnown {
		return ZTAPIProfitCatalog{}, ErrZTAPIProfitPricing
	}
	verdict, err := EvaluateZTAPIReferralPriceGate(input.PriceGate)
	if err != nil {
		return ZTAPIProfitCatalog{}, ErrZTAPIProfitPricing
	}
	for _, reason := range verdict.BlockedReasons {
		if !strings.HasSuffix(reason, ":net_profit_below_5pct") && !strings.HasSuffix(reason, ":sample_net_profit_below_5pct") {
			return ZTAPIProfitCatalog{}, ErrZTAPIProfitPricing
		}
	}
	fxRow, err := CurrentZTAPIFXPolicy(db.WithContext(ctx))
	if err != nil || fxRow == nil {
		return ZTAPIProfitCatalog{}, ErrZTAPIProfitPricing
	}
	fx := input.PriceGate.profitFX
	if !fx.IsPositive() {
		var err error
		fx, err = ztapiProfitDecimal(fxRow.MarketCNYPerUSDT)
		if err != nil {
			return ZTAPIProfitCatalog{}, err
		}
	}
	n, d, err := ztapiProfitFraction(fx)
	if err != nil {
		return ZTAPIProfitCatalog{}, err
	}
	result := ZTAPIProfitCatalog{Basis: ZTAPIProfitBasis{FXPolicyID: fxRow.ID, FX: fx.String(), ObservedAt: fxRow.CreatedAt, NetPerUnit: n.DivRound(d, 16).String(), NetCNY100: n.Mul(decimal.NewFromInt(100)).StringFixed(2)}, Buckets: map[string][]ZTAPIProfitBucket{}}
	for _, item := range input.PriceGate.Items {
		source, _, ok := strings.Cut(item.Key, "/")
		if !ok || source == "hosted-tools" {
			continue
		}
		bucket, err := ztapiProfitBucket(item, fx)
		if err != nil {
			return ZTAPIProfitCatalog{}, fmt.Errorf("%w: %s", err, item.Key)
		}
		if sale, ok := input.PriceGate.profitSales[item.Key]; ok {
			bucket.SaleU = sale
			cost, _ := ztapiProfitDecimal(bucket.CostU)
			price, _ := ztapiProfitDecimal(sale)
			pct, pass := ZTAPIProfitPercent(cost, price, fx)
			bucket.ProfitPct, bucket.MeetsFloor = pct.String(), pass || cost.IsZero() && price.IsZero()
		}
		result.Buckets[source] = append(result.Buckets[source], bucket)
	}
	for _, items := range result.Buckets {
		sort.Slice(items, func(i, j int) bool { return items[i].Key < items[j].Key })
	}
	return result, nil
}

type ZTAPIProfitTarget struct {
	ModelConfigID   int    `json:"model_config_id"`
	ExpectedVersion uint64 `json:"expected_version"`
	TargetProfitPct string `json:"target_profit_pct"`
	TargetSaleU     string `json:"target_sale_u,omitempty"`
	ReferenceKey    string `json:"reference_key,omitempty"`
}

// Preview is deliberately read-only. It uses the same floor predicate as
// publication must use, rather than trusting any client-provided cost.
func PreviewZTAPIProfitTarget(buckets []ZTAPIProfitBucket, fx decimal.Decimal, target ZTAPIProfitTarget) ([]ZTAPIProfitBucket, error) {
	if len(buckets) == 0 || (target.TargetSaleU != "" && target.TargetProfitPct != "") {
		return nil, ErrZTAPIProfitPricing
	}
	pct, err := ztapiProfitDecimal(target.TargetProfitPct)
	var referenceSale, referenceCost decimal.Decimal
	if target.TargetSaleU != "" {
		sale, e := ztapiProfitDecimal(target.TargetSaleU)
		if e != nil || !sale.IsPositive() || !sale.Equal(sale.Round(8)) {
			return nil, ErrZTAPIProfitPricing
		}
		found := false
		for _, item := range buckets {
			if item.Key == target.ReferenceKey {
				cost, e := ztapiProfitDecimal(item.CostU)
				if e != nil || !cost.IsPositive() {
					return nil, ErrZTAPIProfitPricing
				}
				var pass bool
				pct, pass = ZTAPIProfitPercent(cost, sale, fx)
				if !pass {
					return nil, ErrZTAPIProfitPricing
				}
				referenceCost, referenceSale = cost, sale
				found = true
				break
			}
		}
		if !found {
			return nil, ErrZTAPIProfitPricing
		}
		err = nil
	}
	if err != nil || pct.LessThan(decimal.NewFromInt(5)) || !pct.LessThan(decimal.NewFromInt(100)) {
		return nil, ErrZTAPIProfitPricing
	}
	result := make([]ZTAPIProfitBucket, len(buckets))
	for i, row := range buckets {
		cost, e := ztapiProfitDecimal(row.CostU)
		if e != nil {
			return nil, e
		}
		sale, e := ZTAPIProfitSale(cost, fx, pct)
		if referenceCost.IsPositive() {
			// Derive the other prices from the exact reference ratio, not the
			// displayed rounded profit percentage. Preserve the entered price.
			var remainder decimal.Decimal
			sale, remainder = cost.Mul(referenceSale).QuoRem(referenceCost, 8)
			if !remainder.IsZero() {
				sale = sale.Add(decimal.New(1, -8))
			}
			if sale.GreaterThanOrEqual(decimal.New(1, 12)) {
				return nil, ErrZTAPIProfitPricing
			}
		}
		if e != nil {
			return nil, e
		}
		pricePct, pass := ZTAPIProfitPercent(cost, sale, fx)
		if cost.IsZero() {
			pass = true
		}
		if !pass {
			return nil, ErrZTAPIProfitPricing
		}
		if row.MinSaleU != "" {
			minimum, err := ztapiProfitDecimal(row.MinSaleU)
			if err != nil || sale.LessThan(minimum) {
				return nil, ErrZTAPIProfitPricing
			}
		}
		row.SaleU = sale.String()
		row.ProfitPct = pricePct.String()
		row.MeetsFloor = true
		result[i] = row
	}
	return result, nil
}
