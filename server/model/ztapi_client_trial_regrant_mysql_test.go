package model

import (
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
)

// Only the isolated runner sets these. Never borrow a shared application Redis.
func TestZTAPIClientTrialRegrantIsolatedMySQLRedis(t *testing.T) {
	if os.Getenv("ZTAPI_S813_ISOLATED_SEATS") == "" {
		t.Skip("requires a fresh isolated loopback commercial MySQL and Redis pair")
	}
	seats, err := strconv.Atoi(os.Getenv("ZTAPI_S813_ISOLATED_SEATS"))
	require.NoError(t, err)
	require.Contains(t, []int{9, 10}, seats)
	require.Equal(t, "1", os.Getenv("ZTAPI_REQUIRE_COMMERCIAL_MYSQL"))
	db := ztapiReferralOpenCommercialMySQL(t)
	require.NoError(t, registerBalanceLedgerImmutability(db))
	oldSQL, oldSQLite := common.UsingMySQL, common.UsingSQLite
	common.UsingMySQL, common.UsingSQLite = true, false
	t.Cleanup(func() { common.UsingMySQL, common.UsingSQLite = oldSQL, oldSQLite })
	var version string
	require.NoError(t, db.Raw("SELECT VERSION()").Scan(&version).Error)
	require.True(t, len(version) > 4 && version[:4] == "8.4.")
	port, err := strconv.Atoi(os.Getenv("ZTAPI_S813_ISOLATED_REDIS_PORT"))
	require.NoError(t, err)
	require.True(t, port > 0 && port <= 65535)
	password := os.Getenv("ZTAPI_S813_ISOLATED_REDIS_PASSWORD")
	require.True(t, len(password) >= 32)
	rc := redis.NewClient(&redis.Options{Addr: fmt.Sprintf("127.0.0.1:%d", port), Password: password, DB: 13})
	prev, enabled := common.RDB, common.RedisEnabled
	common.RDB, common.RedisEnabled = rc, true
	t.Cleanup(func() { common.RDB, common.RedisEnabled = prev, enabled; _ = rc.Close() })
	ctx := t.Context()
	size, err := rc.DBSize(ctx).Result()
	require.NoError(t, err)
	require.Zero(t, size)
	info, err := rc.Info(ctx, "server").Result()
	require.NoError(t, err)
	require.Contains(t, info, "redis_version:7.4.")
	a := trialRegrantFixture(t, db, seats)
	// A concurrently committed login must be visible when this batch gets the user lock.
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	require.NoError(t, tx.Model(&User{}).Where("id = ?", a.OwnerBySlot[0]).Update("last_login_at", 11).Error)
	waiting := make(chan error, 1)
	go func() { _, e := regrantZTAPIClientTrialBatch(a); waiting <- e }()
	select {
	case <-waiting:
		t.Fatal("unexpected completion while owner lock is held")
	case <-time.After(100 * time.Millisecond):
	}
	require.NoError(t, tx.Commit().Error)
	require.ErrorIs(t, <-waiting, errZTAPIClientTrialBatchConflict)
	checkTrialWallets(t, db, 100, 500_000_000)
	// Rebuild the clean synthetic baseline only in the disposable test store.
	require.NoError(t, db.Model(&User{}).Where("id = ?", a.OwnerBySlot[0]).Update("last_login_at", 0).Error)
	for _, id := range a.OwnerBySlot {
		require.NoError(t, rc.HSet(ctx, getUserCacheKey(id), "Quota", trialSeedQuota).Err())
	}
	exerciseTrialRegrant(t, db, a)
	require.EqualValues(t, 100, rc.DBSize(ctx).Val())
	sync := balanceLedgerCacheSync
	t.Cleanup(func() { balanceLedgerCacheSync = sync })
	balanceLedgerCacheSync = func(id int) error {
		if id == a.OwnerBySlot[0] {
			return ErrBalanceLedgerCacheSync
		}
		return sync(id)
	}
	require.ErrorIs(t, SweepExpiredZTAPIClientTrials(time.Now(), 100), ErrBalanceLedgerCacheSync)
	require.EqualValues(t, 1, rc.Exists(ctx, getUserCacheKey(a.OwnerBySlot[0])).Val())
	var pending int64
	require.NoError(t, db.Model(&ZTAPIClientTrial{}).Where("cache_sync_pending = ?", true).Count(&pending).Error)
	require.EqualValues(t, 1, pending)
	balanceLedgerCacheSync = sync
	require.NoError(t, SweepExpiredZTAPIClientTrials(time.Now(), 100))
	require.NoError(t, db.Model(&ZTAPIClientTrial{}).Where("cache_sync_pending = ?", true).Count(&pending).Error)
	require.Zero(t, pending)
	for i, id := range a.OwnerBySlot {
		exists, e := rc.Exists(ctx, getUserCacheKey(id)).Result()
		require.NoError(t, e)
		require.Equal(t, i >= 98 || (i == 9 && seats == 9), exists == 1)
	}
	t.Logf("mysql=%s redis=7.4 lock_dirty_rejected=true cache_retry=1 pending=0", version)
	exerciseTrialRegrantLifecycle(t, db, a)
}
