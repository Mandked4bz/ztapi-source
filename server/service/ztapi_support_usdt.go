package service

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
)

const supportUSDTLookback = 48 * time.Hour

func checkSupportUSDTTransaction(ctx context.Context, hash string, now time.Time) string {
	db := model.DB.WithContext(ctx)
	if known, err := model.LookupUSDTSupportCredit(db, hash); err != nil {
		return "unavailable"
	} else if known != "" {
		return known
	}
	cacheKey := supportActionRedisPrefix + "chain-result:" + hash
	if cached, _ := common.RDB.Get(ctx, cacheKey).Result(); cached != "" {
		switch cached {
		case "confirming", "unmatched_on_receiving_address", "not_found":
			return cached
		}
	}
	lock, err := common.RDB.SetNX(ctx, supportActionRedisPrefix+"chain-inflight:"+hash, "1", 20*time.Second).Result()
	if err != nil || !lock {
		return "unavailable"
	}
	cfg, err := setting.LoadUSDTTopUpConfig()
	if err != nil || !cfg.Enabled || cfg.ReceivingAddress == "" || cfg.TronGridAPIKey == "" {
		return "unavailable"
	}
	addresses, err := (&USDTWatcher{config: cfg}).watchedAddresses()
	if err != nil {
		return "unavailable"
	}
	client := NewTronGridClient("https://api.trongrid.io", cfg.TronGridAPIKey, newSupportReadbackHTTP("chain-per-minute", 10))
	state := supportUSDTChainState(ctx, hash, addresses, now, client.listIncomingUSDT,
		func(t TRC20Transfer) (bool, error) { return model.HasUSDTSupportOrderMatch(db, t, now) })
	if known, err := model.LookupUSDTSupportCredit(db, hash); err != nil {
		return "unavailable"
	} else if known != "" {
		return known
	}
	if state != "unavailable" {
		_ = common.RDB.Set(ctx, cacheKey, state, 20*time.Second).Err()
	}
	return state
}

func supportUSDTChainState(ctx context.Context, hash string, addresses []string, now time.Time,
	list func(context.Context, string, string, int64, bool) ([]TRC20Transfer, error),
	match func(TRC20Transfer) (bool, error)) string {
	if len(addresses) == 0 {
		return "unavailable"
	}
	from := now.Add(-supportUSDTLookback).UnixMilli()
	for _, confirmed := range []bool{true, false} {
		for _, addr := range addresses {
			rows, err := list(ctx, addr, model.USDTTopUpContractAddress, from, confirmed)
			if err != nil {
				return "unavailable"
			}
			for _, row := range rows {
				if row.TxID != hash || row.To != addr || row.ContractAddress != model.USDTTopUpContractAddress ||
					row.AmountMicros < usdtMinTransferMicros || row.BlockTimestampMS < from ||
					!model.USDTTopUpBlockFitsSettlementClock(row.TxID, row.BlockTimestampMS, now) {
					continue
				}
				if !confirmed {
					return "confirming"
				}
				valid, err := match(row)
				if err != nil {
					return "unavailable"
				}
				if valid {
					return "confirming"
				}
				return "unmatched_on_receiving_address"
			}
		}
	}
	return "not_found"
}
