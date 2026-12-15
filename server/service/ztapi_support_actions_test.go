package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestSupportQianxingInstantUsesCanonicalWalletTransaction(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		channel, kind, debit int
		resolved             string
	}{{"billed", 13, 2, 100, "settled"}, {"zero", 14, 5, 0, "released"}} {
		t.Run(tc.name, func(t *testing.T) {
			db, user, token := newQianxingTestDB(t, tc.channel)
			row, attempt, source := newQianxingPendingTestRow(t, db, user, token, tc.channel, 1000, "recent", "fixture-wire", `["upstream_usage_missing"]`, 20*time.Second)
			p, c, cr := 18, 4, 2
			if tc.kind == 5 {
				p, c, cr = 0, 0, 0
			}
			client, count := qianxingFixtureClient(t, qianxingFixtureReceipt(t, attempt, source, 1, tc.kind, tc.debit, p, c, cr, 0, 0))
			require.False(t, reconcileSupportQianxing(context.Background(), row, []model.ZTAPIRequestAttempt{attempt}, client, time.Now()))
			require.Zero(t, *count, "a newly completed attempt must not query the supplier")
			now := time.Now().Add(4 * time.Second)
			require.False(t, model.ZTAPIQianxingPendingEligible(row, now))
			require.True(t, reconcileSupportQianxing(context.Background(), row, []model.ZTAPIRequestAttempt{attempt}, client, now))
			require.Equal(t, 1, *count)
			require.NoError(t, db.Take(&row, row.ID).Error)
			require.Equal(t, tc.resolved, row.Status)
			require.False(t, row.CacheSyncPending)
			require.NoError(t, db.Take(user, user.Id).Error)
			var ledger model.BalanceLedger
			require.NoError(t, db.Where("user_id = ?", user.Id).Order("id DESC").Take(&ledger).Error)
			require.EqualValues(t, user.Quota, ledger.BalanceAfter)
			require.EqualValues(t, 100000-row.ChargedQuota, user.Quota)
			require.False(t, reconcileSupportQianxing(context.Background(), row, []model.ZTAPIRequestAttempt{attempt}, client, now))
			require.Equal(t, 1, *count)
		})
	}
}

func TestSupportUSDTChainProofClassification(t *testing.T) {
	const hash = "aee87b7bb3e375c7e5e96f8b1a770c1fac60d483f56267fd77e663a3e9512a1a"
	const addr = "receiving-address-fixture"
	now := time.Now()
	row := TRC20Transfer{TxID: hash, To: addr, ContractAddress: model.USDTTopUpContractAddress, AmountMicros: 1000010, BlockTimestampMS: now.Add(-time.Minute).UnixMilli()}
	for _, tc := range []struct {
		name, want             string
		confirmed, unconfirmed []TRC20Transfer
		order, fail            bool
	}{
		{name: "matched waiting for posting", want: "confirming", confirmed: []TRC20Transfer{row}, order: true},
		{name: "confirmed unmatched", want: "unmatched_on_receiving_address", confirmed: []TRC20Transfer{row}},
		{name: "unconfirmed", want: "confirming", unconfirmed: []TRC20Transfer{row}},
		{name: "complete empty window", want: "not_found"},
		{name: "incomplete window", want: "unavailable", fail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := supportUSDTChainState(context.Background(), hash, []string{addr}, now,
				func(_ context.Context, address, contract string, from int64, confirmed bool) ([]TRC20Transfer, error) {
					require.Equal(t, addr, address)
					require.Equal(t, model.USDTTopUpContractAddress, contract)
					require.Equal(t, now.Add(-48*time.Hour).UnixMilli(), from)
					if tc.fail {
						return nil, errors.New("fixture unavailable")
					}
					if confirmed {
						return tc.confirmed, nil
					}
					return tc.unconfirmed, nil
				}, func(transfer TRC20Transfer) (bool, error) {
					require.Equal(t, row, transfer)
					return tc.order, nil
				})
			require.Equal(t, tc.want, got)
		})
	}
}

func TestSupportXcloudReceiptDoesNotGuessMissingBuckets(t *testing.T) {
	row := xcloudTokenLogRow{PromptTokens: 6774, CompletionTokens: 8192}
	for _, tc := range []struct {
		other string
		valid bool
	}{
		{`{"usage_semantic":"anthropic","cache_tokens":0,"cache_creation_tokens":0}`, true},
		{`{"usage_semantic":"anthropic","cache_tokens":0}`, false},
		{`{"cache_tokens":0,"cache_creation_tokens":12,"claude_cache_creation_5_m_tokens":10}`, false},
		{`{"cache_tokens":0,"cache_creation_tokens":12,"claude_cache_creation_5_m_tokens":10,"claude_cache_creation_1_h_tokens":2}`, true},
		{`{"cache_tokens":0,"cache_creation_tokens":0,"cache_write_12h_tokens":1}`, false},
		{`{"cache_tokens":0,"cache_creation_tokens":0,"tool_use":{"tool_search":1}}`, false},
		{`{"cache_tokens":0,"cache_tokens":1,"cache_creation_tokens":0}`, false},
	} {
		row.Other = tc.other
		require.Equal(t, tc.valid, unambiguousSupportXcloudStatement(row), tc.other)
	}
}
