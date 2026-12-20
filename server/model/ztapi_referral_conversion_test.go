package model

import (
	"context"
	"github.com/stretchr/testify/require"
	"sync"
	"testing"
	"time"
)

func TestZTAPIReferralConvertOnceAndCNYManualSettlement(t *testing.T) {
	db, order, _ := referralFund(t, 800)
	now := time.Unix(*order.SettledAt, 0).UTC()
	w, err := ConvertZTAPIReferralToBalance(t.Context(), 1, 1_000_002, "convert-once", now)
	require.NoError(t, err)
	require.Equal(t, "converted", w.Status)
	require.False(t, w.CacheSyncPending)
	replay, err := ConvertZTAPIReferralToBalance(t.Context(), 1, 1_000_002, "convert-once", now)
	require.NoError(t, err)
	require.Equal(t, w.ID, replay.ID)
	_, err = ConvertZTAPIReferralToBalance(t.Context(), 1, 1_000_003, "convert-inexact", now)
	require.Error(t, err)
	var user User
	require.NoError(t, db.First(&user, 1).Error)
	require.EqualValues(t, 500001, user.Quota)
	var ledger BalanceLedger
	require.NoError(t, db.Where("source_type = ? AND user_id = ?", BalanceLedgerSourceReferralCommission, 1).Take(&ledger).Error)
	require.EqualValues(t, user.Quota, ledger.BalanceAfter)
	row, err := RequestZTAPIReferralWithdrawal(t.Context(), ZTAPIReferralWithdrawalRequest{UserID: 1, AmountMicros: 20_000_000, IdempotencyKey: "cny-payout", PayoutMethod: "cny_manual", PayoutAccountNote: "fixture only", Now: now})
	require.NoError(t, err)
	quote := referralAction(row, now)
	quote.FXOKXCNYPerU = "6.63"
	quote.FXObservedAt = now.Unix()
	quote.Note = "fixture OKX quote"
	row, err = QuoteZTAPIReferralWithdrawal(t.Context(), quote)
	require.NoError(t, err)
	require.EqualValues(t, 12960, row.PayableCNYFen)
	require.Equal(t, "6.48", row.FXAppliedCNYPerU)
	row, err = ConfirmZTAPIReferralWithdrawal(t.Context(), referralAction(row, now))
	require.NoError(t, err)
	row, err = ClaimZTAPIReferralPaymentIntent(t.Context(), referralAction(row, now))
	require.NoError(t, err)
	action := referralAction(row, now)
	action.TxID = "fixture-payment-001"
	action.Note = "fixture manual receipt"
	row, err = ConfirmZTAPIReferralCNYManualPayment(t.Context(), action)
	require.NoError(t, err)
	require.Equal(t, "paid", row.Status)
	again, err := ConfirmZTAPIReferralCNYManualPayment(t.Context(), action)
	require.NoError(t, err)
	require.Equal(t, row.ID, again.ID)
	summary, err := GetZTAPIReferralSummary(t.Context(), 1, now)
	require.NoError(t, err)
	require.EqualValues(t, 1_000_002, summary.ConvertedCommissionMicros)
	require.EqualValues(t, 20_000_000, summary.PaidCommissionMicros)
	require.EqualValues(t, 18_999_998, summary.AvailableCommissionMicros)
}

func TestZTAPICommercialMySQLReferralConversionWithdrawalConcurrency(t *testing.T) {
	db := ztapiReferralOpenCommercialMySQL(t)
	f := newZTAPIReferralMySQLFixture(t, db, 400)
	f.fund(t)
	ctx := context.Background()
	start := make(chan struct{})
	result := make(chan error, 2)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		<-start
		_, err := ConvertZTAPIReferralToBalance(ctx, f.inviter.Id, 20_000_000, f.suffix+"convert", f.now)
		result <- err
	}()
	go func() { defer wg.Done(); <-start; _, err := f.request(ctx, 20_000_000, "withdraw"); result <- err }()
	close(start)
	wg.Wait()
	close(result)
	success := 0
	for err := range result {
		if err == nil {
			success++
		} else {
			require.ErrorIs(t, err, ErrZTAPIReferralInsufficient)
		}
	}
	require.Equal(t, 1, success)
	s, err := GetZTAPIReferralSummary(ctx, f.inviter.Id, f.now)
	require.NoError(t, err)
	require.EqualValues(t, 20_000_000, s.ConvertedCommissionMicros+s.WithdrawalReservedMicros)
	require.Zero(t, s.AvailableCommissionMicros)
}
