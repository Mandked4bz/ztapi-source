package service

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestUSDTWatcherOnlyExpiresOverdueOrderAfterCompleteScan(t *testing.T) {
	db, config := setupUSDTWatcherTest(t)
	now := time.Date(2026, time.August, 26, 10, 0, 0, 0, time.UTC)
	client := &fakeUSDTTransferClient{}
	watcher := NewUSDTWatcher(config, client, "idle-watcher")

	snapshot, err := watcher.pollOnce(context.Background(), now)
	require.NoError(t, err)
	require.Equal(t, int64(0), snapshot.PendingOrders)
	require.Equal(t, 0, client.callCount())

	user := createUSDTWatcherUser(t, db, "watch-expired")
	order, err := model.CreateUSDTTopUpOrder(user.Id, 10, now.Add(-13*time.Minute), config)
	require.NoError(t, err)
	snapshot, err = watcher.pollOnce(context.Background(), now)
	require.NoError(t, err)
	require.Equal(t, int64(0), snapshot.PendingOrders)
	require.Equal(t, 1, client.callCount())
	stored, err := model.GetUserUSDTTopUpOrder(user.Id, order.TradeNo)
	require.NoError(t, err)
	require.Equal(t, model.USDTTopUpStatusExpired, stored.Status)
	require.Equal(t, int64(1), snapshot.ExpiredTotal)
	var topUp model.TopUp
	require.NoError(t, db.First(&topUp, order.TopUpID).Error)
	require.Equal(t, common.TopUpStatusExpired, topUp.Status)
	_, err = watcher.pollOnce(context.Background(), now.Add(time.Minute))
	require.NoError(t, err)
	require.Equal(t, 1, client.callCount())
}

func TestUSDTWatcherSettlesInWindowTransferConfirmedDuringGrace(t *testing.T) {
	db, config := setupUSDTWatcherTest(t)
	createdAt := time.Date(2026, time.August, 26, 10, 0, 0, 0, time.UTC)
	user := createUSDTWatcherUser(t, db, "watch-confirmation-grace")
	order, err := model.CreateUSDTTopUpOrder(user.Id, 10, createdAt, config)
	require.NoError(t, err)
	client := &fakeUSDTTransferClient{transfers: []model.TRC20Transfer{
		watcherTransfer(order, "watcher-tx-confirmation-grace", createdAt.Add(9*time.Minute+59*time.Second)),
	}}
	watcher := NewUSDTWatcher(config, client, "confirmation-grace-watcher")

	snapshot, err := watcher.pollOnce(context.Background(), createdAt.Add(10*time.Minute+30*time.Second))

	require.NoError(t, err)
	require.Equal(t, 1, client.callCount())
	require.Equal(t, int64(1), snapshot.SettledTotal)
	require.Equal(t, int64(0), snapshot.PendingOrders)
	require.Equal(t, int64(0), snapshot.ConfirmingOrders)
	stored, err := model.GetUserUSDTTopUpOrder(user.Id, order.TradeNo)
	require.NoError(t, err)
	require.Equal(t, model.USDTTopUpStatusSettled, stored.Status)
	var reloaded model.User
	require.NoError(t, db.First(&reloaded, user.Id).Error)
	require.Greater(t, reloaded.Quota, 0)
}

func TestUSDTWatcherRejectsPostExpiryTransferThenStopsAfterGrace(t *testing.T) {
	db, config := setupUSDTWatcherTest(t)
	createdAt := time.Date(2026, time.August, 26, 10, 0, 0, 0, time.UTC)
	user := createUSDTWatcherUser(t, db, "watch-post-expiry")
	order, err := model.CreateUSDTTopUpOrder(user.Id, 10, createdAt, config)
	require.NoError(t, err)
	client := &fakeUSDTTransferClient{transfers: []model.TRC20Transfer{
		watcherTransfer(order, "watcher-tx-post-expiry", createdAt.Add(10*time.Minute+time.Second)),
	}}
	watcher := NewUSDTWatcher(config, client, "post-expiry-watcher")

	duringGrace, err := watcher.pollOnce(context.Background(), createdAt.Add(10*time.Minute+30*time.Second))
	require.NoError(t, err)
	require.Equal(t, 1, client.callCount())
	require.Equal(t, int64(0), duringGrace.SettledTotal)
	require.Equal(t, int64(0), duringGrace.PendingOrders)
	require.Equal(t, int64(1), duringGrace.ConfirmingOrders)
	var unchanged model.User
	require.NoError(t, db.First(&unchanged, user.Id).Error)
	require.Zero(t, unchanged.Quota)
	storedDuringGrace, err := model.GetUserUSDTTopUpOrder(user.Id, order.TradeNo)
	require.NoError(t, err)
	require.Equal(t, model.USDTTopUpStatusConfirming, storedDuringGrace.Status)

	afterGrace, err := watcher.pollOnce(context.Background(), createdAt.Add(12*time.Minute+time.Second))
	require.NoError(t, err)
	require.Equal(t, 2, client.callCount())
	require.Equal(t, int64(0), afterGrace.PendingOrders)
	require.Equal(t, int64(0), afterGrace.ConfirmingOrders)
	stored, err := model.GetUserUSDTTopUpOrder(user.Id, order.TradeNo)
	require.NoError(t, err)
	require.Equal(t, model.USDTTopUpStatusExpired, stored.Status)
}

func TestUSDTWatcherRetainsOverdueOrderUntilQueriesRecover(t *testing.T) {
	for _, failure := range []error{ErrTronGridUnavailable, ErrTronGridRateLimited, ErrTronGridMalformed} {
		t.Run(failure.Error(), func(t *testing.T) {
			db, config := setupUSDTWatcherTest(t)
			created := time.Date(2026, time.August, 26, 10, 0, 0, 0, time.UTC)
			user := createUSDTWatcherUser(t, db, "overdue-recovery")
			order, err := model.CreateUSDTTopUpOrder(user.Id, 10, created, config)
			require.NoError(t, err)
			client := &fakeUSDTTransferClient{
				transfers: []TRC20Transfer{watcherTransfer(order, "recovered-payment", created.Add(time.Minute))},
				errors:    []error{failure},
			}
			watcher := NewUSDTWatcher(config, client, "recover-watcher")
			watcher.backoffJitter = func(time.Duration) time.Duration { return 0 }
			now := created.Add(13 * time.Minute)
			failed, err := watcher.pollOnce(context.Background(), now)
			require.ErrorIs(t, err, failure)
			require.Zero(t, failed.ExpiredTotal)
			require.True(t, failed.LastSuccessfulQueryAt.IsZero())
			duringBackoff, err := watcher.pollOnce(context.Background(), now.Add(time.Second))
			require.NoError(t, err)
			require.Equal(t, 1, client.callCount())
			require.Zero(t, duringBackoff.ExpiredTotal)
			stored, err := model.GetUserUSDTTopUpOrder(user.Id, order.TradeNo)
			require.NoError(t, err)
			require.Equal(t, model.USDTTopUpStatusPending, stored.Status)
			var topUp model.TopUp
			require.NoError(t, db.First(&topUp, order.TopUpID).Error)
			require.Equal(t, common.TopUpStatusPending, topUp.Status)

			recovered, err := watcher.pollOnce(context.Background(), failed.NextPollAt)
			require.NoError(t, err)
			require.Equal(t, int64(1), recovered.SettledTotal)
			require.Zero(t, recovered.ExpiredTotal)
			stored, err = model.GetUserUSDTTopUpOrder(user.Id, order.TradeNo)
			require.NoError(t, err)
			require.Equal(t, model.USDTTopUpStatusSettled, stored.Status)
		})
	}
}

func TestUSDTWatcherMatchesDistinctAmountWithoutRecreditingSameTx(t *testing.T) {
	db, config := setupUSDTWatcherTest(t)
	now := time.Date(2026, time.August, 26, 10, 0, 0, 0, time.UTC)
	firstUser := createUSDTWatcherUser(t, db, "matched-event")
	secondUser := createUSDTWatcherUser(t, db, "sibling-event")
	first, err := model.CreateUSDTTopUpOrder(firstUser.Id, 10, now, config)
	require.NoError(t, err)
	second, err := model.CreateUSDTTopUpOrder(secondUser.Id, 11, now, config)
	require.NoError(t, err)
	const txID = "synthetic-distinct-amounts"
	payment := watcherTransfer(first, txID, now.Add(time.Second))
	unmatched := payment
	unmatched.AmountMicros = 12_250_000
	client := &fakeUSDTTransferClient{transfers: []TRC20Transfer{unmatched, payment}}
	watcher := NewUSDTWatcher(config, client, "distinct-watcher")
	credited, err := watcher.pollOnce(context.Background(), now.Add(2*time.Second))
	require.NoError(t, err)
	require.Equal(t, int64(1), credited.SettledTotal)
	stored, err := model.GetUserUSDTTopUpOrder(firstUser.Id, first.TradeNo)
	require.NoError(t, err)
	require.NotNil(t, stored.TxID)
	require.Equal(t, txID, *stored.TxID)
	require.Equal(t, payment.AmountMicros, stored.PayAmountMicros)

	sibling := watcherTransfer(second, txID, now.Add(time.Second))
	client.transfers = append(client.transfers, sibling)
	replayed, err := watcher.pollOnce(context.Background(), now.Add(13*time.Minute))
	require.NoError(t, err)
	require.Equal(t, int64(1), replayed.SettledTotal)
	require.Equal(t, int64(1), replayed.ManualReviewTotal)
	require.Zero(t, replayed.ExpiredTotal)
	var ledgers int64
	require.NoError(t, db.Model(&model.BalanceLedger{}).Where("source_type = ?", model.BalanceLedgerSourceUSDTTopUp).Count(&ledgers).Error)
	require.Equal(t, int64(1), ledgers)
	readOnlyReplay, err := model.SettleUSDTTopUp(payment, now.Add(13*time.Minute))
	require.NoError(t, err)
	require.False(t, readOnlyReplay.Applied)
	require.Equal(t, first.ID, readOnlyReplay.Order.ID)
}

func TestUSDTWatcherHoldsTwoMatchingEventsOfOneTransaction(t *testing.T) {
	db, config := setupUSDTWatcherTest(t)
	now := time.Date(2026, time.August, 26, 10, 0, 0, 0, time.UTC)
	var transfers []TRC20Transfer
	for i, name := range []string{"multi-event-first", "multi-event-second"} {
		user := createUSDTWatcherUser(t, db, name)
		order, err := model.CreateUSDTTopUpOrder(user.Id, int64(10+i), now, config)
		require.NoError(t, err)
		transfers = append(transfers, watcherTransfer(order, "synthetic-batched-payment", now.Add(time.Second)))
	}
	watcher := NewUSDTWatcher(config, &fakeUSDTTransferClient{transfers: transfers}, "multi-event-watcher")
	result, err := watcher.pollOnce(context.Background(), now.Add(13*time.Minute))
	require.NoError(t, err)
	require.Equal(t, int64(2), result.PendingOrders)
	require.Equal(t, int64(1), result.ManualReviewTotal)
	require.Zero(t, result.SettledTotal)
	require.Zero(t, result.ExpiredTotal)
}

func TestUSDTWatcherSettlesTwoDistinctRealFormatEventsAfterCompletePagination(t *testing.T) {
	db, config := setupUSDTWatcherTest(t)
	now := time.Date(2026, time.August, 26, 10, 0, 0, 0, time.UTC)
	var orders []*model.USDTTopUpOrder
	for i, name := range []string{"scoped-first", "scoped-second"} {
		user := createUSDTWatcherUser(t, db, name)
		order, err := model.CreateUSDTTopUpOrder(user.Id, int64(10+i), now, config)
		require.NoError(t, err)
		orders = append(orders, order)
	}
	const label = "one-transaction-two-events"
	row := func(order *model.USDTTopUpOrder) string {
		return tronGridTransferJSON(label, order.ReceivingAddress, order.ContractAddress, 6,
			strconv.FormatInt(order.PayAmountMicros, 10), now.Add(time.Second).UnixMilli(), true)
	}
	firstRow, secondRow := row(orders[0]), row(orders[1])
	const nextPage = "second-page"
	var secondPageReady atomic.Bool
	grid := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("fingerprint") != nextPage {
			_, _ = fmt.Fprintf(w, `{"success":true,"data":[%s],"meta":{"fingerprint":%q}}`, firstRow, nextPage)
		} else if !secondPageReady.Load() {
			_, _ = fmt.Fprint(w, `{"success":true,"meta":{}}`)
		} else {
			_, _ = fmt.Fprintf(w, `{"success":true,"data":[%s,%s],"meta":{}}`, firstRow, secondRow)
		}
	}))
	t.Cleanup(grid.Close)
	watcher := NewUSDTWatcher(config, NewTronGridClient(grid.URL, testTronGridAPIKey, grid.Client()), "scoped-watcher")
	at := now.Add(13 * time.Minute)
	failed, err := watcher.pollOnce(context.Background(), at)
	require.ErrorIs(t, err, ErrTronGridMalformed)
	require.Zero(t, failed.SettledTotal)
	require.Zero(t, failed.ExpiredTotal)
	secondPageReady.Store(true)
	result, err := watcher.pollOnce(context.Background(), failed.NextPollAt)
	require.NoError(t, err)
	require.Equal(t, int64(2), result.SettledTotal)
	require.Zero(t, result.ExpiredTotal)

	raw := syntheticTronHash(label)
	for i, order := range orders {
		var stored model.USDTTopUpOrder
		require.NoError(t, db.First(&stored, order.ID).Error)
		wantReference := raw
		if i > 0 {
			wantReference += ":" + strconv.FormatInt(order.PayAmountMicros, 10)
		}
		require.Equal(t, wantReference, *stored.TxID)
		public, err := model.GetUserUSDTTopUpOrder(order.UserID, order.TradeNo)
		require.NoError(t, err)
		require.Equal(t, raw, *public.TxID)
		replay, err := model.SettleUSDTTopUp(watcherTransfer(order, raw, now.Add(time.Second)), failed.NextPollAt)
		require.NoError(t, err)
		require.False(t, replay.Applied)
		require.Equal(t, order.ID, replay.Order.ID)
		require.Equal(t, "usdt-trc20:"+*stored.TxID, replay.Ledger.IdempotencyKey)
	}
	var ledgers int64
	require.NoError(t, db.Model(&model.BalanceLedger{}).Count(&ledgers).Error)
	require.Equal(t, int64(4), ledgers)
}

func TestUSDTWatcherSettlesUnambiguousClockDriftEvidence(t *testing.T) {
	db, config := setupUSDTWatcherTest(t)
	now := time.Date(2026, time.August, 26, 10, 0, 0, 0, time.UTC)
	user := createUSDTWatcherUser(t, db, "clock-drift")
	order, err := model.CreateUSDTTopUpOrder(user.Id, 10, now, config)
	require.NoError(t, err)
	timestamp := now.Add(-30 * time.Second)
	client := &fakeUSDTTransferClient{transfers: []TRC20Transfer{watcherTransfer(order, syntheticTronHash("clock-drift-event"), timestamp)}}
	watcher := NewUSDTWatcher(config, client, "clock-drift-watcher")
	result, err := watcher.pollOnce(context.Background(), now.Add(13*time.Minute))
	require.NoError(t, err)
	require.Equal(t, []int64{timestamp.UnixMilli()}, client.minTimestamps)
	require.Zero(t, result.ManualReviewTotal)
	require.Equal(t, int64(1), result.SettledTotal)
	require.Zero(t, result.ExpiredTotal)
	stored, err := model.GetUserUSDTTopUpOrder(user.Id, order.TradeNo)
	require.NoError(t, err)
	require.Equal(t, timestamp.UnixMilli(), *stored.BlockTimestampMS)
}

func TestUSDTWatcherHoldsDistinctRowsWithSameTransactionAndAmount(t *testing.T) {
	db, config := setupUSDTWatcherTest(t)
	now := time.Date(2026, time.August, 26, 10, 0, 0, 0, time.UTC)
	user := createUSDTWatcherUser(t, db, "same-amount-events")
	order, err := model.CreateUSDTTopUpOrder(user.Id, 10, now, config)
	require.NoError(t, err)
	first := watcherTransfer(order, syntheticTronHash("same-amount-events"), now.Add(time.Second))
	second := first
	second.From = "TSecondSyntheticSender11111111111111"
	client := &fakeUSDTTransferClient{transfers: []TRC20Transfer{first, second}}
	watcher := NewUSDTWatcher(config, client, "same-amount-watcher")
	result, err := watcher.pollOnce(context.Background(), now.Add(13*time.Minute))
	require.NoError(t, err)
	require.Zero(t, result.SettledTotal)
	require.Zero(t, result.ExpiredTotal)
	require.Equal(t, int64(1), result.ManualReviewTotal)
}

func TestUSDTWatcherFutureBlockClockBoundary(t *testing.T) {
	for _, lead := range []time.Duration{30 * time.Second, 30*time.Second + time.Millisecond} {
		t.Run(lead.String(), func(t *testing.T) {
			db, config := setupUSDTWatcherTest(t)
			now := time.Date(2026, time.August, 26, 10, 0, 0, 123_000_000, time.UTC)
			user := createUSDTWatcherUser(t, db, "future-block-clock")
			order, err := model.CreateUSDTTopUpOrder(user.Id, 10, now, config)
			require.NoError(t, err)
			transfer := watcherTransfer(order, syntheticTronHash("future-block-clock"), now.Add(lead))
			watcher := NewUSDTWatcher(config, &fakeUSDTTransferClient{transfers: []TRC20Transfer{transfer}}, "future-block-watcher")
			result, err := watcher.pollOnce(context.Background(), now)
			require.NoError(t, err)
			if lead == 30*time.Second {
				require.Equal(t, int64(1), result.SettledTotal)
			} else {
				require.Zero(t, result.SettledTotal)
				require.Equal(t, int64(1), result.ManualReviewTotal)
			}
			require.Zero(t, result.ExpiredTotal)
		})
	}
}

func TestUSDTWatcherSettlesAllMatchingPendingOrdersFromOneWalletQuery(t *testing.T) {
	db, config := setupUSDTWatcherTest(t)
	now := time.Date(2026, time.August, 26, 10, 0, 0, 0, time.UTC)
	firstUser := createUSDTWatcherUser(t, db, "watch-first")
	secondUser := createUSDTWatcherUser(t, db, "watch-second")
	first, err := model.CreateUSDTTopUpOrder(firstUser.Id, 10, now, config)
	require.NoError(t, err)
	second, err := model.CreateUSDTTopUpOrder(secondUser.Id, 11, now, config)
	require.NoError(t, err)
	client := &fakeUSDTTransferClient{transfers: []model.TRC20Transfer{
		watcherTransfer(first, "watcher-tx-first", now.Add(time.Second)),
		watcherTransfer(second, "watcher-tx-second", now.Add(2*time.Second)),
	}}
	watcher := NewUSDTWatcher(config, client, "settlement-watcher")

	snapshot, err := watcher.pollOnce(context.Background(), now.Add(3*time.Second))

	require.NoError(t, err)
	require.Equal(t, 1, client.callCount())
	require.Equal(t, int64(0), snapshot.PendingOrders)
	require.Equal(t, int64(2), snapshot.SettledTotal)
	for _, user := range []model.User{firstUser, secondUser} {
		var reloaded model.User
		require.NoError(t, db.First(&reloaded, user.Id).Error)
		require.Greater(t, reloaded.Quota, 0)
	}
}

func TestUSDTWatcherUsesConfiguredCadenceAndRateLimitBackoff(t *testing.T) {
	db, config := setupUSDTWatcherTest(t)
	now := time.Date(2026, time.August, 26, 10, 0, 0, 0, time.UTC)
	user := createUSDTWatcherUser(t, db, "watch-cadence")
	_, err := model.CreateUSDTTopUpOrder(user.Id, 10, now, config)
	require.NoError(t, err)
	client := &fakeUSDTTransferClient{errors: []error{nil, ErrTronGridRateLimited, nil}}
	watcher := NewUSDTWatcher(config, client, "cadence-watcher")
	watcher.backoffJitter = func(time.Duration) time.Duration { return 0 }

	first, err := watcher.pollOnce(context.Background(), now)
	require.NoError(t, err)
	require.Equal(t, now.Add(5*time.Second), first.NextPollAt)
	require.Equal(t, 1, client.callCount())

	_, err = watcher.pollOnce(context.Background(), now.Add(time.Second))
	require.NoError(t, err)
	require.Equal(t, 1, client.callCount())

	rateLimited, err := watcher.pollOnce(context.Background(), now.Add(5*time.Second))
	require.ErrorIs(t, err, ErrTronGridRateLimited)
	require.Equal(t, 2, client.callCount())
	require.Equal(t, 1, rateLimited.ConsecutiveFailures)
	require.Equal(t, now.Add(15*time.Second), rateLimited.NextPollAt)

	_, err = watcher.pollOnce(context.Background(), now.Add(14*time.Second))
	require.NoError(t, err)
	require.Equal(t, 2, client.callCount())
	_, err = watcher.pollOnce(context.Background(), now.Add(15*time.Second))
	require.NoError(t, err)
	require.Equal(t, 3, client.callCount())
}

func TestUSDTWatcherForbiddenStateAndDatabaseLeasePreventTightRetries(t *testing.T) {
	db, config := setupUSDTWatcherTest(t)
	now := time.Date(2026, time.August, 26, 10, 0, 0, 0, time.UTC)
	user := createUSDTWatcherUser(t, db, "watch-lease")
	_, err := model.CreateUSDTTopUpOrder(user.Id, 10, now, config)
	require.NoError(t, err)
	firstClient := &fakeUSDTTransferClient{errors: []error{ErrTronGridForbidden}}
	firstWatcher := NewUSDTWatcher(config, firstClient, "lease-holder-one")

	forbidden, err := firstWatcher.pollOnce(context.Background(), now)
	require.ErrorIs(t, err, ErrTronGridForbidden)
	require.False(t, forbidden.Healthy)
	require.Equal(t, "forbidden", forbidden.LastErrorCategory)
	require.Equal(t, 1, firstClient.callCount())
	_, err = firstWatcher.pollOnce(context.Background(), now.Add(time.Minute))
	require.NoError(t, err)
	require.Equal(t, 1, firstClient.callCount())

	secondClient := &fakeUSDTTransferClient{}
	secondWatcher := NewUSDTWatcher(config, secondClient, "lease-holder-two")
	standby, err := secondWatcher.pollOnce(context.Background(), now.Add(time.Second))
	require.NoError(t, err)
	require.True(t, standby.Standby)
	require.Equal(t, 0, secondClient.callCount())
}

func TestUSDTWatcherWakeIsNonBlockingAndCoalesced(t *testing.T) {
	_, config := setupUSDTWatcherTest(t)
	watcher := NewUSDTWatcher(config, &fakeUSDTTransferClient{}, "wake-watcher")

	watcher.Wake()
	watcher.Wake()

	require.Len(t, watcher.wake, 1)
}

type fakeUSDTTransferClient struct {
	mu            sync.Mutex
	calls         int
	transfers     []model.TRC20Transfer
	errors        []error
	minTimestamps []int64
}

func (client *fakeUSDTTransferClient) ListConfirmedIncomingUSDT(_ context.Context, _, _ string, minTimestamp int64) ([]model.TRC20Transfer, error) {
	client.mu.Lock()
	defer client.mu.Unlock()
	client.calls++
	client.minTimestamps = append(client.minTimestamps, minTimestamp)
	var err error
	if len(client.errors) > 0 {
		err = client.errors[0]
		client.errors = client.errors[1:]
	}
	if err != nil {
		return nil, err
	}
	return append([]model.TRC20Transfer(nil), client.transfers...), nil
}

func (client *fakeUSDTTransferClient) callCount() int {
	client.mu.Lock()
	defer client.mu.Unlock()
	return client.calls
}

func setupUSDTWatcherTest(t *testing.T) (*gorm.DB, setting.USDTTopUpConfig) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "usdt-watcher.db")), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(
		&model.User{}, &model.BalanceLedger{}, &model.TopUp{}, &model.USDTTopUpOrder{},
		&model.USDTTopUpAmountLock{}, &model.USDTWatcherLease{},
		&model.USDTWatchedReceivingAddress{},
	))
	previousDB := model.DB
	previousSQLite := common.UsingSQLite
	previousMySQL := common.UsingMySQL
	previousPostgres := common.UsingPostgreSQL
	previousRedis := common.RedisEnabled
	model.DB = db
	common.UsingSQLite = true
	common.UsingMySQL = false
	common.UsingPostgreSQL = false
	common.RedisEnabled = false
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() {
		model.DB = previousDB
		common.UsingSQLite = previousSQLite
		common.UsingMySQL = previousMySQL
		common.UsingPostgreSQL = previousPostgres
		common.RedisEnabled = previousRedis
		_ = sqlDB.Close()
	})
	return db, setting.USDTTopUpConfig{
		Enabled: true, ReceivingAddress: testTronWallet, TronGridAPIKey: "test-only-key", MinTopUp: 10,
		OrderTTL: 10 * time.Minute, PollInterval: 5 * time.Second, SuffixCooldown: 24 * time.Hour,
	}
}

func createUSDTWatcherUser(t *testing.T, db *gorm.DB, username string) model.User {
	t.Helper()
	user := model.User{Username: username, Password: "not-used", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, AffCode: username + "-aff"}
	require.NoError(t, db.Create(&user).Error)
	return user
}

func watcherTransfer(order *model.USDTTopUpOrder, txID string, timestamp time.Time) model.TRC20Transfer {
	return model.TRC20Transfer{
		TxID: txID, From: "TSender1111111111111111111111111111", To: order.ReceivingAddress,
		ContractAddress: order.ContractAddress, AmountMicros: order.PayAmountMicros, BlockTimestampMS: timestamp.UnixMilli(),
	}
}

type addressAwareUSDTTransferClient struct {
	mu        sync.Mutex
	requested []string
	byAddress map[string][]model.TRC20Transfer
	errors    map[string]error
}

func (client *addressAwareUSDTTransferClient) ListConfirmedIncomingUSDT(_ context.Context, address string, _ string, _ int64) ([]model.TRC20Transfer, error) {
	client.mu.Lock()
	defer client.mu.Unlock()
	client.requested = append(client.requested, address)
	if err := client.errors[address]; err != nil {
		return nil, err
	}
	return append([]model.TRC20Transfer(nil), client.byAddress[address]...), nil
}

// A customer given the old deposit address before the site moved to a new one
// still gets credited, because the administration site keeps the old address
// watched.
func TestUSDTWatcherCreditsPaymentToAnAdministrationWatchedAddress(t *testing.T) {
	db, config := setupUSDTWatcherTest(t)
	createdAt := time.Date(2026, time.September, 19, 10, 0, 0, 0, time.UTC)
	user := createUSDTWatcherUser(t, db, "watch-retired-address")
	order, err := model.CreateUSDTTopUpOrder(user.Id, 10, createdAt, config)
	require.NoError(t, err)

	retired := "TTn3KVXkxSi9eHnpdLBFL1PpncMZmm6Tpu"
	require.NoError(t, db.Model(&model.USDTTopUpOrder{}).
		Where("trade_no = ?", order.TradeNo).Update("receiving_address", retired).Error)
	order.ReceivingAddress = retired
	_, err = model.CreateUSDTWatchedReceivingAddress(retired, "retired deposit address", 7, createdAt)
	require.NoError(t, err)

	client := &addressAwareUSDTTransferClient{byAddress: map[string][]model.TRC20Transfer{
		retired: {watcherTransfer(order, "watcher-tx-retired-address", createdAt.Add(time.Minute))},
	}}
	watcher := NewUSDTWatcher(config, client, "retired-address-watcher")

	snapshot, err := watcher.pollOnce(context.Background(), createdAt.Add(2*time.Minute))

	require.NoError(t, err)
	require.Equal(t, []string{config.ReceivingAddress, retired}, client.requested)
	require.Equal(t, int64(1), snapshot.SettledTotal)
	stored, err := model.GetUserUSDTTopUpOrder(user.Id, order.TradeNo)
	require.NoError(t, err)
	require.Equal(t, model.USDTTopUpStatusSettled, stored.Status)
	var reloaded model.User
	require.NoError(t, db.First(&reloaded, user.Id).Error)
	require.Greater(t, reloaded.Quota, 0)
}

func TestUSDTWatcherStopsPollingADisabledWatchedAddress(t *testing.T) {
	db, config := setupUSDTWatcherTest(t)
	createdAt := time.Date(2026, time.September, 19, 10, 0, 0, 0, time.UTC)
	user := createUSDTWatcherUser(t, db, "watch-disabled-address")
	_, err := model.CreateUSDTTopUpOrder(user.Id, 10, createdAt, config)
	require.NoError(t, err)

	retired := "TTn3KVXkxSi9eHnpdLBFL1PpncMZmm6Tpu"
	record, err := model.CreateUSDTWatchedReceivingAddress(retired, "retired deposit address", 7, createdAt)
	require.NoError(t, err)
	_, err = model.SetUSDTWatchedReceivingAddressEnabled(record.ID, false, 7, createdAt)
	require.NoError(t, err)
	oldConfig := config
	oldConfig.ReceivingAddress = retired
	oldOrder, err := model.CreateUSDTTopUpOrder(user.Id, 11, createdAt, oldConfig)
	require.NoError(t, err)

	client := &addressAwareUSDTTransferClient{byAddress: map[string][]model.TRC20Transfer{}}
	watcher := NewUSDTWatcher(config, client, "disabled-address-watcher")

	result, err := watcher.pollOnce(context.Background(), createdAt.Add(13*time.Minute))
	require.NoError(t, err)
	require.Equal(t, []string{config.ReceivingAddress}, client.requested)
	require.Equal(t, int64(1), result.ExpiredTotal, "only the configured address was scanned")
	stored, err := model.GetUserUSDTTopUpOrder(user.Id, oldOrder.TradeNo)
	require.NoError(t, err)
	require.Equal(t, model.USDTTopUpStatusPending, stored.Status)
}

func TestUSDTWatcherDoesNotFinalizePartiallyScannedAddresses(t *testing.T) {
	db, config := setupUSDTWatcherTest(t)
	createdAt := time.Date(2026, time.September, 19, 10, 0, 0, 0, time.UTC)
	user := createUSDTWatcherUser(t, db, "partially-scanned-address")
	order, err := model.CreateUSDTTopUpOrder(user.Id, 10, createdAt, config)
	require.NoError(t, err)
	otherAddress := "TTn3KVXkxSi9eHnpdLBFL1PpncMZmm6Tpu"
	_, err = model.CreateUSDTWatchedReceivingAddress(otherAddress, "second deposit address", 7, createdAt)
	require.NoError(t, err)
	client := &addressAwareUSDTTransferClient{errors: map[string]error{otherAddress: ErrTronGridUnavailable}}
	watcher := NewUSDTWatcher(config, client, "partially-scanned-watcher")
	result, err := watcher.pollOnce(context.Background(), createdAt.Add(13*time.Minute))
	require.ErrorIs(t, err, ErrTronGridUnavailable)
	require.Equal(t, []string{config.ReceivingAddress, otherAddress}, client.requested)
	require.Zero(t, result.ExpiredTotal)
	stored, err := model.GetUserUSDTTopUpOrder(user.Id, order.TradeNo)
	require.NoError(t, err)
	require.Equal(t, model.USDTTopUpStatusPending, stored.Status)
}
