package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUSDTSupportCreditRequiresOrderAndLedger(t *testing.T) {
	db, _, _, transfer, at := setupUSDTSettlementTest(t, "support-usdt")
	const hash = "aee87b7bb3e375c7e5e96f8b1a770c1fac60d483f56267fd77e663a3e9512a1a"
	transfer.TxID = hash
	state, err := LookupUSDTSupportCredit(db, hash)
	require.NoError(t, err)
	require.Empty(t, state)
	matched, err := HasUSDTSupportOrderMatch(db, transfer, at)
	require.NoError(t, err)
	require.True(t, matched)
	bad := transfer
	bad.AmountMicros++
	matched, err = HasUSDTSupportOrderMatch(db, bad, at)
	require.NoError(t, err)
	require.False(t, matched)
	out, err := SettleUSDTTopUp(transfer, at)
	require.NoError(t, err)
	state, err = LookupUSDTSupportCredit(db, hash)
	require.NoError(t, err)
	require.Equal(t, "credited", state)
	require.NoError(t, db.Model(&TopUp{}).Where("id = ?", out.Order.TopUpID).Update("status", "fixture_inconsistent").Error)
	state, err = LookupUSDTSupportCredit(db, hash)
	require.ErrorIs(t, err, ErrUSDTTopUpStateConflict)
	require.Empty(t, state)
}
