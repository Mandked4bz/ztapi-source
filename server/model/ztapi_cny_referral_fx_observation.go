package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// An independent, append-only observation binds real market timestamps to the
// reviewed merchant authority. An unsafe observation supersedes a safe one.
type ZTAPICNYReferralFXObservation struct {
	ID                int64  `gorm:"primaryKey" json:"id"`
	PolicySHA256      string `gorm:"size:64;not null;index" json:"policy_sha256"`
	MarketCNYPerUSDT  string `gorm:"type:decimal(24,10);not null" json:"market_cny_per_usdt"`
	UpstreamCNYPerUSD string `gorm:"type:decimal(24,10);not null" json:"upstream_cny_per_usd"`
	MarketObservedAt  int64  `gorm:"not null" json:"market_observed_at"`
	PBOCFetchedAt     int64  `gorm:"not null" json:"pboc_fetched_at"`
	PBOCRateDate      string `gorm:"size:10;not null" json:"pboc_rate_date"`
	FXPolicyID        int64  `gorm:"not null" json:"fx_policy_id"`
	Accepted          bool   `gorm:"not null" json:"accepted"`
	Reason            string `gorm:"size:64;not null" json:"reason"`
	RecordedAt        int64  `gorm:"not null" json:"recorded_at"`
}

func (ZTAPICNYReferralFXObservation) TableName() string { return "ztapi_cny_referral_fx_observations" }

type ZTAPICNYReferralFXReading struct {
	MarketCNYPerUSDT, UpstreamCNYPerUSD, PBOCRateDate string
	MarketObservedAt, PBOCFetchedAt                   int64
}

func cnyReferralPolicyDigest(policy ZTAPICNYReferralPolicy) (string, error) {
	raw, err := common.Marshal(policy)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:]), nil
}

func latestCNYReferralFXObservation(db *gorm.DB, policy ZTAPICNYReferralPolicy) (*ZTAPICNYReferralFXObservation, error) {
	digest, err := cnyReferralPolicyDigest(policy)
	if err != nil {
		return nil, err
	}
	var row ZTAPICNYReferralFXObservation
	if err := db.Where("policy_sha256 = ?", digest).Order("id DESC").First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &row, nil
}

func cnyReferralFXRate(fx *ZTAPIFXPolicy, marketRaw, upstreamRaw string) (decimal.Decimal, error) {
	if fx == nil {
		return decimal.Zero, ErrZTAPIReferralNotReady
	}
	var rate decimal.Decimal
	for _, raw := range []string{fx.MarketCNYPerUSDT, fx.UpstreamCNYPerUSD, marketRaw, upstreamRaw} {
		d, err := decimal.NewFromString(raw)
		if err != nil || !ztapiFXRateInRange(d) {
			return decimal.Zero, ErrZTAPIReferralNotReady
		}
		rate = decimal.Max(rate, d)
	}
	return rate, nil
}

func cnyReferralEffectiveFX(db *gorm.DB, policy ZTAPICNYReferralPolicy, fx *ZTAPIFXPolicy, now int64) (decimal.Decimal, error) {
	if policy.Version != 3 {
		return cnyReferralReviewedFX(policy, fx, now)
	}
	if !cnyReferralFeeReviewed(policy, now) || now >= policy.ExpiresAt {
		return decimal.Zero, ErrZTAPIReferralNotReady
	}
	row, err := latestCNYReferralFXObservation(db, policy)
	if err != nil {
		return decimal.Zero, ErrZTAPIReferralNotReady
	}
	if row == nil {
		// During a rolling upgrade the last manually reviewed observation is
		// still usable, but only within its original unextended 24h window.
		return cnyReferralReviewedFX(policy, fx, now)
	}
	if !row.Accepted || row.RecordedAt > now || row.MarketObservedAt < now-86400 || row.MarketObservedAt > now || row.PBOCFetchedAt < now-86400 || row.PBOCFetchedAt > now || fx == nil || fx.CreatedAt > now || fx.ID < row.FXPolicyID {
		return decimal.Zero, ErrZTAPIReferralNotReady
	}
	return cnyReferralFXRate(fx, row.MarketCNYPerUSDT, row.UpstreamCNYPerUSD)
}

// Auto observations never call the repricer. Only an actual, fresh pair of
// published rates and a passing cost gate can append a new internal FX policy.
func RecordZTAPICNYReferralFXObservation(ctx context.Context, reading ZTAPICNYReferralFXReading, at time.Time) (ZTAPICNYReferralFXObservation, error) {
	policy, err := readZTAPICNYReferralPolicy(at)
	if err != nil || policy.Version != 3 || DB == nil {
		return ZTAPICNYReferralFXObservation{}, ErrZTAPIReferralNotReady
	}
	return recordZTAPICNYReferralFXObservation(ctx, DB, policy, reading, at, ProductionZTAPIReferralReadiness)
}

func recordZTAPICNYReferralFXObservation(ctx context.Context, db *gorm.DB, policy ZTAPICNYReferralPolicy, reading ZTAPICNYReferralFXReading, at time.Time, readiness func(context.Context, *gorm.DB, time.Time) (ZTAPIReferralReadinessInput, []string, error)) (ZTAPICNYReferralFXObservation, error) {
	var row ZTAPICNYReferralFXObservation
	now := at.Unix()
	if policy.Version != 3 || !cnyReferralFeeReviewed(policy, now) || now < policy.EnabledAt || now >= policy.ExpiresAt || reading.MarketObservedAt < now-120 || reading.MarketObservedAt > now || reading.PBOCFetchedAt < now-120 || reading.PBOCFetchedAt > now {
		return row, ErrZTAPIReferralNotReady
	}
	market, e1 := decimal.NewFromString(reading.MarketCNYPerUSDT)
	upstream, e2 := decimal.NewFromString(reading.UpstreamCNYPerUSD)
	date, e3 := time.Parse("2006-01-02", reading.PBOCRateDate)
	beijing := at.In(time.FixedZone("CST", 8*60*60))
	today, _ := time.Parse("2006-01-02", beijing.Format("2006-01-02"))
	if e1 != nil || e2 != nil || e3 != nil || !ztapiFXRateInRange(market) || !ztapiFXRateInRange(upstream) || date.After(today) || date.Before(today.AddDate(0, 0, -10)) {
		return row, ErrZTAPIReferralNotReady
	}
	digest, err := cnyReferralPolicyDigest(policy)
	if err != nil {
		return row, err
	}
	err = withZTAPICatalogWriteDB(db.WithContext(ctx), func(tx *gorm.DB) error {
		var fx ZTAPIFXPolicy
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Order("id DESC").First(&fx).Error; err != nil {
			return err
		}
		if fx.MarketSource != ZTAPIFXMarketSourceOKXAlipay || fx.UpstreamSource != ZTAPIFXUpstreamSourcePBOCMid || fx.UpstreamRateDate > reading.PBOCRateDate || fx.CreatedAt > now {
			return ErrZTAPIReferralNotReady
		}
		previous, err := latestCNYReferralFXObservation(tx, policy)
		if err != nil {
			return err
		}
		if previous != nil && (reading.MarketObservedAt <= previous.MarketObservedAt || reading.PBOCFetchedAt <= previous.PBOCFetchedAt || previous.PBOCRateDate > reading.PBOCRateDate) {
			return ErrZTAPIReferralNotReady
		}
		input, blockers, err := readiness(ctx, tx, at)
		if err != nil || len(blockers) != 0 || !input.FinanceReady || !input.WorkerReady || !input.PlatformFeeKnown || !input.PriceGate.profitFX.IsPositive() {
			return ErrZTAPIReferralNotReady
		}
		rate, err := cnyReferralFXRate(&fx, market.String(), upstream.String())
		if err != nil {
			return err
		}
		row = ZTAPICNYReferralFXObservation{PolicySHA256: digest, MarketCNYPerUSDT: market.StringFixed(10), UpstreamCNYPerUSD: upstream.StringFixed(10), MarketObservedAt: reading.MarketObservedAt, PBOCFetchedAt: reading.PBOCFetchedAt, PBOCRateDate: reading.PBOCRateDate, RecordedAt: now, FXPolicyID: fx.ID, Reason: "margin_floor_blocked"}
		if _, err := EvaluateZTAPICNYReferralMargin(input.PriceGate, policy, rate); err == nil {
			next, err := buildZTAPIFXPolicy(ZTAPIFXPolicyInput{MarketCNYPerUSDT: market.String(), StopLossCNY: fx.StopLossCNY, UpstreamCNYPerUSD: upstream.String(), UpstreamRateDate: reading.PBOCRateDate, UpstreamSource: ZTAPIFXUpstreamSourcePBOCMid, MarketSource: ZTAPIFXMarketSourceOKXAlipay, Reason: "CNY referral scheduled verified market observation (no repricing)"})
			if err != nil {
				return err
			}
			next.CreatedAt = now
			if err := tx.Create(&next).Error; err != nil {
				return err
			}
			row.FXPolicyID, row.Accepted, row.Reason = next.ID, true, "margin_verified"
		}
		return tx.Create(&row).Error
	})
	return row, err
}
