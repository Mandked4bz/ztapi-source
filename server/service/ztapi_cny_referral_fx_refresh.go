package service

import (
	"context"
	"errors"
	"os"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
)

var ztapiCNYFXObserverOnce sync.Once

func ZTAPICNYReferralFXObserverEnabled() bool {
	return os.Getenv("ZTAPI_CNY_REFERRAL_FX_OBSERVER_ENABLED") == "true"
}

func runZTAPICNYReferralFXRefresh(ctx context.Context, readMarket func(context.Context) (*ZTAPIOKXAlipayBid, error), readPBOC func(context.Context) (*ZTAPIPBOCMidRate, error), record func(context.Context, model.ZTAPICNYReferralFXReading, time.Time) (model.ZTAPICNYReferralFXObservation, error), now func() time.Time) error {
	market, err := readMarket(ctx)
	if err != nil || market == nil || len(market.Quotes) < 3 {
		return errors.New("okx_market_observation_unavailable")
	}
	mid, err := readPBOC(ctx)
	if err != nil || mid == nil || mid.Source != model.ZTAPIFXUpstreamSourcePBOCMid {
		return errors.New("pboc_observation_unavailable")
	}
	observation, err := record(ctx, model.ZTAPICNYReferralFXReading{MarketCNYPerUSDT: market.MedianCNYPerUSDT, MarketObservedAt: market.FetchedAt, UpstreamCNYPerUSD: mid.CNYPerUSD, PBOCFetchedAt: mid.FetchedAt, PBOCRateDate: mid.RateDate}, now())
	if err != nil {
		return errors.New("cny_referral_observation_not_committed")
	}
	if !observation.Accepted {
		return errors.New("cny_referral_margin_floor_blocked")
	}
	return nil
}

// The observer is separate from the historical auto-repricer. A transient
// source outage does not alter the last genuine observation or its expiry.
func StartZTAPICNYReferralFXObserver(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})
	if !common.IsMasterNode || !ZTAPICNYReferralFXObserverEnabled() || os.Getenv("ZTAPI_CNY_REFERRAL_WORKER_ENABLED") != "true" {
		close(done)
		return done
	}
	started := false
	ztapiCNYFXObserverOnce.Do(func() {
		started = true
		go func() {
			defer close(done)
			backoff := 5 * time.Minute
			for ctx.Err() == nil {
				bounded, cancel := context.WithTimeout(ctx, 30*time.Second)
				err := runZTAPICNYReferralFXRefresh(bounded, FetchZTAPIOKXAlipayUSDTBid, FetchZTAPIPBOCUSDCNYMidRate, model.RecordZTAPICNYReferralFXObservation, time.Now)
				cancel()
				delay := 6 * time.Hour
				if err != nil {
					logger.LogWarn(ctx, "ZTAPI CNY referral FX observer: "+err.Error())
					delay = backoff
					backoff = min(2*backoff, 30*time.Minute)
				} else {
					backoff = 5 * time.Minute
					common.SysLog("ZTAPI CNY referral FX observer verified and committed; no repricing")
				}
				timer := time.NewTimer(delay)
				select {
				case <-ctx.Done():
					timer.Stop()
					return
				case <-timer.C:
				}
			}
		}()
	})
	if !started {
		close(done)
	}
	return done
}
