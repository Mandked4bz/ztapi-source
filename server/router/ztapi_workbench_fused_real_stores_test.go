package router

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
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
	t.Run("responses-contract", func(t *testing.T) {
		testFusedResponsesContract(t, func(t *testing.T, route m2MediaRoute) m2MediaFixture {
			f := newM2MediaFixtureWithMarket(t, route, setup, true)
			t.Cleanup(service.SetWorkbenchStreamStoreForTest(store))
			return f
		})
	})
	t.Run("sample-market-sync", func(t *testing.T) { testWorkbenchSampleMarketSync(t, setup) })
	t.Run("failed-subscribe", func(t *testing.T) { testWorkbenchFailedSubscribe(t, fixture) })
	t.Run("rc70-reject-image", func(t *testing.T) { testWorkbenchRC70RejectImage(t, fixture) })
	testWorkbenchFusedLoopback(t, fixture)
	t.Run("mixed-collation-recovery-owner", func(t *testing.T) {
		testWorkbenchRecoveryOwner(t, func(t *testing.T, route m2MediaRoute) m2MediaFixture {
			f := fixture(t, route)
			require.NoError(t, f.db.Exec("ALTER TABLE ztapi_workbench_fused_attempts MODIFY hold VARCHAR(36) CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci NOT NULL, MODIFY retry_of VARCHAR(36) CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci NOT NULL DEFAULT ''").Error)
			require.NoError(t, f.db.Exec("ALTER TABLE ztapi_request_settlements MODIFY operation_id VARCHAR(64) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci NOT NULL").Error)
			var count int64
			require.ErrorContains(t, f.db.Raw("SELECT count(*) FROM ztapi_request_settlements s JOIN ztapi_workbench_fused_attempts f ON s.operation_id=f.retry_of").Scan(&count).Error, "1267")
			return f
		})
	})
	for _, mode := range []string{"same", "distinct"} {
		t.Run("mixed-collation-parent-"+mode, func(t *testing.T) {
			testWorkbenchFusedLoopback(t, func(t *testing.T, route m2MediaRoute) m2MediaFixture {
				f := fixture(t, route)
				require.NotContains(t, f.accountRequest(http.MethodGet, "/.well-known/ztapi-workbench", "").Body.String(), `"parent_budget"`)
				require.NoError(t, f.db.AutoMigrate(&model.ZTAPIWorkbenchParentBudget{}, &model.ZTAPIWorkbenchParentTaskLink{}))
				require.NoError(t, f.db.Exec("ALTER TABLE ztapi_workbench_parent_task_links MODIFY task_id VARCHAR(36) CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci NOT NULL").Error)
				require.NoError(t, f.db.Exec("ALTER TABLE ztapi_request_settlements MODIFY workbench_task_id VARCHAR(36) CHARACTER SET utf8mb4 COLLATE utf8mb4_0900_ai_ci").Error)
				var count int64
				err := f.db.Raw("SELECT count(*) FROM ztapi_request_settlements s JOIN ztapi_workbench_parent_task_links l ON s.workbench_task_id = l.task_id").Scan(&count).Error
				require.ErrorContains(t, err, "1267")
				// A negative readiness result is retried after its bounded cooldown.
				time.Sleep(5100 * time.Millisecond)
				require.True(t, model.ZTAPIWorkbenchParentBudgetReady())
				require.NoError(t, f.db.Model(&model.ZTAPIWorkbenchParentBudget{}).Count(&count).Error)
				require.Zero(t, count, "readiness probe must roll back")
				return f
			}, mode)
		})
	}
	t.Run("authenticated-key-rate-limit", func(t *testing.T) {
		oldCache, oldEnabled := common.RDB, common.RedisEnabled
		common.RDB, common.RedisEnabled = cache, true
		defer func() { common.RDB, common.RedisEnabled = oldCache, oldEnabled }()
		ids := []int{int(time.Now().UnixNano() % 1000000000), int(time.Now().UnixNano()%1000000000) + 1000000000}
		defer func() {
			for _, id := range ids {
				require.NoError(t, cache.Del(context.Background(), fmt.Sprintf("rateLimit:WB_TASK_KEY:user:%d", id)).Err())
			}
		}()
		limiter := middleware.WorkbenchTaskKeyRateLimit()
		engine := gin.New()
		engine.POST("/keys/:user", func(c *gin.Context) {
			for _, id := range ids {
				if c.Param("user") == fmt.Sprint(id) {
					c.Set("id", id)
				}
			}
		}, limiter, func(c *gin.Context) { c.Status(200) })
		request := func(id int) int {
			req := httptest.NewRequest(http.MethodPost, fmt.Sprintf("/keys/%d", id), nil)
			req.RemoteAddr = "192.0.2.1:12345"
			out := httptest.NewRecorder()
			engine.ServeHTTP(out, req)
			return out.Code
		}
		var admitted, rejected atomic.Int32
		var wg sync.WaitGroup
		for range 130 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				switch request(ids[0]) {
				case 200:
					admitted.Add(1)
				case 429:
					rejected.Add(1)
				}
			}()
		}
		wg.Wait()
		require.EqualValues(t, 120, admitted.Load())
		require.EqualValues(t, 10, rejected.Load())
		require.Equal(t, 200, request(ids[1]))
		require.Equal(t, 401, request(0))
	})
	t.Run("undispatched-fencing", func(t *testing.T) { testWorkbenchFusedUndispatchedFence(t, fixture) })
	t.Run("redis-wire-limit", func(t *testing.T) { assertFusedReplayWireLimit(t, store) })
}
