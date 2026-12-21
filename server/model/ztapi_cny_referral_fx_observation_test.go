package model

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestZTAPICNYReferralFXObservationSQLite(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "cnyfx.sqlite")), &gorm.Config{})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	testZTAPICNYReferralFXObservation(t, db)
}

func TestZTAPICommercialMySQLCNYReferralFXObservation(t *testing.T) {
	testZTAPICNYReferralFXObservation(t, ztapiReferralOpenCommercialMySQL(t))
}

func testZTAPICNYReferralFXObservation(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.AutoMigrate(&ZTAPIFXPolicy{}, &ZTAPIModelConfig{}, &ZTAPICatalogLock{}, &ZTAPICNYReferralFXObservation{}))
	require.NoError(t, RegisterZTAPIReferralImmutability(db))
	start := time.Now().UTC().Truncate(time.Second)
	date := start.In(time.FixedZone("CST", 8*60*60)).Format("2006-01-02")
	policy := ZTAPICNYReferralPolicy{Version: 3, MerchantNo: "fixture", AppID: "app", EnabledAt: start.Add(-time.Hour).Unix(), VerifiedAt: start.Add(-time.Hour).Unix(), ExpiresAt: start.Add(90 * 24 * time.Hour).Unix(), CNYPerUnit: "7.00", QuotaPerUnit: 500000, FeeBPS: map[string]int{"alipay": 600}, MarketObservedAt: start.Unix(), ObservedMarketFX: "6.62", Evidence: "fixture " + start.String()}
	policy.FeeEvidence = ZTAPICNYReferralFeeEvidence{MerchantNo: policy.MerchantNo, AppID: policy.AppID, EffectiveAt: policy.VerifiedAt, ExpiresAt: policy.ExpiresAt, ScheduleReference: "reviewed fixture terms", SettlementReference: "fixture settlement"}
	fx, err := buildZTAPIFXPolicy(ZTAPIFXPolicyInput{MarketCNYPerUSDT: "6.62", StopLossCNY: "0.03", UpstreamCNYPerUSD: "6.70", UpstreamRateDate: date, UpstreamSource: ZTAPIFXUpstreamSourcePBOCMid, MarketSource: ZTAPIFXMarketSourceOKXAlipay, Reason: "fixture"})
	require.NoError(t, err)
	fx.CreatedAt = start.Unix()
	require.NoError(t, db.Create(&fx).Error)
	gate := ZTAPIReferralPriceGateInput{CatalogComplete: true, CatalogEvidence: "fixture", RequiredKeys: []string{"model/channel/input"}, Items: []ZTAPIReferralPriceGateItem{{Key: "model/channel/input", CustomerRevenue: "1.3", SupplierCostUpperBound: "1", UsageUpperBound: "1", BonusRate: "0.05", GroupMultiplier: "1", CashMultiplier: "1", PlatformFee: "0", Evidence: "fixture", ModelMappingKnown: true, CostKnown: true, UsageKnown: true, PlatformFeeKnown: true}}, profitFX: decimal.RequireFromString("6.70")}
	readiness := func(context.Context, *gorm.DB, time.Time) (ZTAPIReferralReadinessInput, []string, error) {
		return ZTAPIReferralReadinessInput{PriceGate: gate, FinanceReady: true, WorkerReady: true, PlatformFeeKnown: true}, nil, nil
	}
	reading := func(at time.Time, market string) ZTAPICNYReferralFXReading {
		return ZTAPICNYReferralFXReading{MarketCNYPerUSDT: market, UpstreamCNYPerUSD: "6.70", MarketObservedAt: at.Unix(), PBOCFetchedAt: at.Unix(), PBOCRateDate: date}
	}
	ctx := context.Background()
	var before int64
	require.NoError(t, db.Model(&ZTAPIModelConfig{}).Count(&before).Error)
	first, err := recordZTAPICNYReferralFXObservation(ctx, db, policy, reading(start, "6.62"), start, readiness)
	require.NoError(t, err)
	require.True(t, first.Accepted)
	var newest ZTAPICNYReferralFXObservation
	for _, hours := range []int{6, 12, 18, 24, 30} {
		at := start.Add(time.Duration(hours) * time.Hour)
		newest, err = recordZTAPICNYReferralFXObservation(ctx, db, policy, reading(at, "6.62"), at, readiness)
		require.NoError(t, err)
		require.True(t, newest.Accepted)
		current, err := CurrentZTAPIFXPolicy(db)
		require.NoError(t, err)
		_, err = cnyReferralEffectiveFX(db, policy, current, at.Unix())
		require.NoError(t, err)
	}
	badAt := start.Add(31 * time.Hour)
	bad, err := recordZTAPICNYReferralFXObservation(ctx, db, policy, reading(badAt, "8.90"), badAt, readiness)
	require.NoError(t, err)
	require.False(t, bad.Accepted)
	require.Equal(t, newest.FXPolicyID, bad.FXPolicyID)
	current, err := CurrentZTAPIFXPolicy(db)
	require.NoError(t, err)
	_, err = cnyReferralEffectiveFX(db, policy, current, badAt.Unix())
	require.ErrorIs(t, err, ErrZTAPIReferralNotReady)
	recoverAt := start.Add(32 * time.Hour)
	good, err := recordZTAPICNYReferralFXObservation(ctx, db, policy, reading(recoverAt, "6.62"), recoverAt, readiness)
	require.NoError(t, err)
	require.True(t, good.Accepted)
	current, err = CurrentZTAPIFXPolicy(db)
	require.NoError(t, err)
	_, err = cnyReferralEffectiveFX(db, policy, current, recoverAt.Add(23*time.Hour).Unix())
	require.NoError(t, err)
	_, err = cnyReferralEffectiveFX(db, policy, current, recoverAt.Add(24*time.Hour+time.Second).Unix())
	require.ErrorIs(t, err, ErrZTAPIReferralNotReady)
	changed := policy
	changed.AppID = "changed-app"
	_, err = cnyReferralEffectiveFX(db, changed, current, recoverAt.Unix())
	require.ErrorIs(t, err, ErrZTAPIReferralNotReady)
	changed = policy
	changed.ExpiresAt = recoverAt.Unix()
	_, err = cnyReferralEffectiveFX(db, changed, current, recoverAt.Unix())
	require.ErrorIs(t, err, ErrZTAPIReferralNotReady)
	_, err = recordZTAPICNYReferralFXObservation(ctx, db, policy, reading(recoverAt, "6.62"), recoverAt.Add(5*time.Minute), readiness)
	require.ErrorIs(t, err, ErrZTAPIReferralNotReady)
	require.ErrorIs(t, db.Model(&ZTAPICNYReferralFXObservation{}).Where("id = ?", good.ID).Update("accepted", false).Error, ErrZTAPIReferralImmutable)
	var after int64
	require.NoError(t, db.Model(&ZTAPIModelConfig{}).Count(&after).Error)
	require.Equal(t, before, after)
}
