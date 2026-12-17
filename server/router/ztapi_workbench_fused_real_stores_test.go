package router

import (
	"context"
	"database/sql"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/service"
	"github.com/go-redis/redis/v8"
	mysqlcfg "github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func TestWorkbenchFusedRealStores(t *testing.T) {
	dsn, redisURL := os.Getenv("ZTAPI_FUSED_MYSQL_TEST_DSN"), os.Getenv("ZTAPI_REDIS_TEST_URL")
	if dsn == "" || redisURL == "" {
		if os.Getenv("ZTAPI_REQUIRE_FUSED_REAL_STORES") == "true" {
			t.Fatal("dedicated Workbench MySQL and Redis test services are required")
		}
		t.Skip("dedicated Workbench MySQL and Redis test services not configured")
	}
	cfg, err := mysqlcfg.ParseDSN(dsn)
	require.NoError(t, err)
	host, _, err := net.SplitHostPort(cfg.Addr)
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1", host)
	require.Equal(t, "tcp", cfg.Net)
	require.Equal(t, "ztapi_commercial_test", cfg.DBName)
	require.NotEmpty(t, cfg.Passwd)
	cfg.ParseTime, cfg.Timeout = true, 5*time.Second
	admin, err := sql.Open("mysql", cfg.FormatDSN())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, admin.Close()) })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var mysqlVersion string
	require.NoError(t, admin.QueryRowContext(ctx, "SELECT VERSION()").Scan(&mysqlVersion))
	require.True(t, strings.HasPrefix(mysqlVersion, "8.4."), mysqlVersion)
	options, err := redis.ParseURL(redisURL)
	require.NoError(t, err)
	host, _, err = net.SplitHostPort(options.Addr)
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1", host)
	require.Equal(t, 13, options.DB)
	require.NotEmpty(t, options.Password)
	cache := redis.NewClient(options)
	t.Cleanup(func() { require.NoError(t, cache.Close()) })
	redisInfo, err := cache.Info(ctx, "server").Result()
	require.NoError(t, err)
	require.Contains(t, redisInfo, "redis_version:7.4.")
	for _, line := range strings.Split(redisInfo, "\r\n") {
		if strings.HasPrefix(line, "redis_version:") {
			t.Logf("MySQL %s, %s", mysqlVersion, line)
		}
	}
	store := service.NewRedisWorkbenchStreamStore(cache)
	setup := func(t *testing.T) *gorm.DB {
		t.Helper()
		name := "ztapi_rc66_fused_" + strings.ReplaceAll(uuid.NewString(), "-", "")
		ctx, done := context.WithTimeout(context.Background(), 10*time.Second)
		defer done()
		_, err := admin.ExecContext(ctx, "CREATE DATABASE `"+name+"` CHARACTER SET utf8mb4")
		require.NoError(t, err)
		t.Cleanup(func() {
			ctx, done := context.WithTimeout(context.Background(), 10*time.Second)
			defer done()
			_, err := admin.ExecContext(ctx, "DROP DATABASE `"+name+"`")
			require.NoError(t, err)
		})
		child := *cfg
		child.DBName = name
		return setupZTAPIAuthRouterTestDBWithDialect(t, mysql.Open(child.FormatDSN()))
	}
	fixture := func(t *testing.T, route m2MediaRoute) m2MediaFixture {
		f := newM2MediaFixtureWithDB(t, route, setup)
		t.Cleanup(service.SetWorkbenchStreamStoreForTest(store))
		return f
	}
	testWorkbenchFusedLoopback(t, fixture)
	t.Run("qianxing-websocket-receipt", func(t *testing.T) { testWorkbenchFusedQianxingWebSocket(t, fixture) })
	t.Run("undispatched-fencing", func(t *testing.T) { testWorkbenchFusedUndispatchedFence(t, fixture) })
	t.Run("redis-wire-limit", func(t *testing.T) { assertFusedReplayWireLimit(t, store) })
}
