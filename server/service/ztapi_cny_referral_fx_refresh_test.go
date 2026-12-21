package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestZTAPICNYReferralFXRefreshPreservesActualObservations(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1797818400, 0)
	market := func(context.Context) (*ZTAPIOKXAlipayBid, error) {
		return &ZTAPIOKXAlipayBid{MedianCNYPerUSDT: "6.62", FetchedAt: now.Add(-9 * time.Second).Unix(), Quotes: make([]ZTAPIOKXQuote, 5)}, nil
	}
	pboc := func(context.Context) (*ZTAPIPBOCMidRate, error) {
		return &ZTAPIPBOCMidRate{CNYPerUSD: "6.7083", FetchedAt: now.Add(-3 * time.Second).Unix(), RateDate: "2026-12-21", Source: model.ZTAPIFXUpstreamSourcePBOCMid}, nil
	}
	calls := 0
	accept := true
	record := func(_ context.Context, reading model.ZTAPICNYReferralFXReading, at time.Time) (model.ZTAPICNYReferralFXObservation, error) {
		calls++
		require.Equal(t, "6.62", reading.MarketCNYPerUSDT)
		require.Equal(t, "6.7083", reading.UpstreamCNYPerUSD)
		require.Equal(t, "2026-12-21", reading.PBOCRateDate)
		require.Equal(t, now.Add(-9*time.Second).Unix(), reading.MarketObservedAt)
		require.Equal(t, now.Add(-3*time.Second).Unix(), reading.PBOCFetchedAt)
		require.Equal(t, now, at)
		return model.ZTAPICNYReferralFXObservation{Accepted: accept}, nil
	}
	clock := func() time.Time { return now }
	require.NoError(t, runZTAPICNYReferralFXRefresh(ctx, market, pboc, record, clock))
	require.Equal(t, 1, calls)
	fail := func(context.Context) (*ZTAPIPBOCMidRate, error) { return nil, errors.New("fixture network outage") }
	require.Error(t, runZTAPICNYReferralFXRefresh(ctx, market, fail, record, clock))
	require.Equal(t, 1, calls)
	accept = false
	require.ErrorContains(t, runZTAPICNYReferralFXRefresh(ctx, market, pboc, record, clock), "margin_floor_blocked")
	require.Equal(t, 2, calls)
}
