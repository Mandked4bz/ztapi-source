package router

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestWorkbenchSampleMarketSync(t *testing.T) {
	testWorkbenchSampleMarketSync(t, setupZTAPIAuthRouterTestDB)
}

func TestWorkbenchFailedSubscribe(t *testing.T) {
	testWorkbenchFailedSubscribe(t, func(t *testing.T, route m2MediaRoute) m2MediaFixture {
		return newM2MediaFixture(t, route)
	})
}

func catalogSyncMint(t *testing.T, f m2MediaFixture) string {
	t.Helper()
	rec := f.accountRequest(http.MethodPost, "/api/workbench/keys", fmt.Sprintf(`{"name":%q,"status":1,"expired_time":%d,"remain_quota":%d,"model_limits_enabled":true,"model_limits":%q}`,
		"workbench-r37-"+uuid.NewString(), time.Now().Add(10*time.Minute).Unix(), f.limit, f.route.public))
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var result struct{ Data struct{ Key string } }
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &result))
	require.NotEmpty(t, result.Data.Key)
	return result.Data.Key
}

func catalogSyncPost(t *testing.T, f m2MediaFixture, key, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req := httptest.NewRequest(http.MethodPost, "/__workbench_budget"+path, strings.NewReader(body)).WithContext(ctx)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	f.engine.ServeHTTP(rec, req)
	return rec
}

func catalogSyncReserve(t *testing.T, f m2MediaFixture, key, task, wire string) (string, string) {
	t.Helper()
	path := "/reserve"
	if f.route.client == "messages" {
		path = "/messages/reserve"
	}
	rec := catalogSyncPost(t, f, key, path, fmt.Sprintf(`{"task":%q,"request":%q,"model":%q,"legs":[{"stage":"main","wire":%q}]}`,
		task, uuid.NewString(), f.route.public, wire), nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var reservation struct{ Holds []struct{ ID string } }
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &reservation))
	require.Len(t, reservation.Holds, 1)
	return reservation.Holds[0].ID, rec.Header().Get("X-ZTAPI-Workbench-Resume-Token")
}

func testWorkbenchSampleMarketSync(t *testing.T, setup func(*testing.T) *gorm.DB) {
	t.Helper()
	route := m2MediaRoute{"zt-claude-sonnet-5.5", "claude-sonnet-5-5", "claude-sonnet-5-5", model.ZTAPIProviderAnthropic, "messages", "messages", m2XcloudOrigin, "/v1/messages", 4, 6656}
	f := newM2MediaFixtureWithMarket(t, route, setup, true)
	query := func(want string) {
		t.Helper()
		rec := f.accountRequest(http.MethodGet, "/api/workbench/models", "")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var result struct {
			Market []model.ZTAPIWorkbenchMarketItem
		}
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &result))
		require.Contains(t, result.Market, model.ZTAPIWorkbenchMarketItem{ModelName: route.public, Modality: "text", Signal: want, SupportsVision: true})
		require.Contains(t, result.Market, model.ZTAPIWorkbenchMarketItem{ModelName: m2SolAnchor.public, Modality: "text", Signal: "available", SupportsVision: true})
	}
	table := f.db.Table("ztapi_xcloud_sample_routes").Where("source_model = ? AND channel_id = ?", route.source, route.channel)
	now := time.Now().UTC()
	update := func(fields map[string]any) {
		t.Helper()
		require.NoError(t, table.Session(&gorm.Session{}).Updates(fields).Error)
	}
	query("available")
	if f.db.Dialector.Name() == "mysql" {
		// A competing writer holds the exact sample route. InnoDB's consistent
		// SELECT must not wait for the row lock or mutate the sampled state.
		tx := f.db.Begin()
		require.NoError(t, tx.Error)
		defer tx.Rollback()
		var id int
		require.NoError(t, tx.Raw("SELECT channel_id FROM ztapi_xcloud_sample_routes WHERE source_model=? AND channel_id=? FOR UPDATE", route.source, route.channel).Scan(&id).Error)
		require.Equal(t, route.channel, id)
		query("available")
		require.NoError(t, tx.Rollback().Error)
	}
	key := catalogSyncMint(t, f)
	wire, _ := m2MediaWire(t, route)
	assertBlocked := func() {
		t.Helper()
		query("unavailable")
		task := uuid.NewString()
		hold, _ := catalogSyncReserve(t, f, key, task, wire)
		rec := catalogSyncPost(t, f, key, "/messages", wire, map[string]string{"X-ZTAPI-Task": task, "X-ZTAPI-Hold": hold})
		require.Equal(t, http.StatusServiceUnavailable, rec.Code, rec.Body.String())
		require.Equal(t, "route-unavailable", rec.Header().Get("X-ZTAPI-Workbench-Error"))
		require.Equal(t, "false", rec.Header().Get("X-ZTAPI-Workbench-Dispatched"))
		var row model.ZTAPIRequestSettlement
		require.NoError(t, f.db.Where("operation_id = ?", hold).Take(&row).Error)
		require.Equal(t, model.ZTAPISettlementReleased, row.Status)
		require.False(t, row.Dispatched)
		require.Zero(t, row.ChargedQuota)
		var attempts int64
		require.NoError(t, f.db.Model(&model.ZTAPIRequestAttempt{}).Where("settlement_id = ?", row.ID).Count(&attempts).Error)
		require.Zero(t, attempts)
	}
	t.Run("paused", func(t *testing.T) {
		update(map[string]any{"paused_settlement_id": 77})
		assertBlocked()
		update(map[string]any{"paused_settlement_id": 0})
		query("available")
	})
	t.Run("stale-heartbeat", func(t *testing.T) {
		update(map[string]any{"observed_at": now.Add(-11 * time.Minute).Unix()})
		assertBlocked()
		update(map[string]any{"observed_at": time.Now().Unix()})
		query("available")
	})
	t.Run("stale-pending", func(t *testing.T) {
		sample := map[string]any{"settlement_id": 987654, "source_model": route.source, "channel_id": route.channel, "status": "pending", "created_at": now.Add(-11 * time.Minute), "credential_sha256": common.HashZTAPIKey(m2MediaCredential(route.channel)), "wire_id": "", "bill_count": 0, "cash_micro_u": 0, "net_quota": 0, "booked_net_quota": 0}
		require.NoError(t, f.db.Table("ztapi_xcloud_sample_requests").Create(sample).Error)
		assertBlocked()
		require.NoError(t, f.db.Table("ztapi_xcloud_sample_requests").Where("settlement_id = ?", 987654).Update("status", "pass").Error)
		query("available")
	})
}

func testWorkbenchFailedSubscribe(t *testing.T, fixture func(*testing.T, m2MediaRoute) m2MediaFixture) {
	t.Helper()
	for _, route := range []m2MediaRoute{
		{"zt-gpt-6-sol", "gpt-6-sol", "gpt-6-sol", model.ZTAPIProviderOpenAI, "responses", "responses", "https://fast.qianxing.pro", "/v1/responses", 42, 12288},
		{"zt-claude-opus-5.5", "claude-opus-5-5", "claude-opus-5-5", model.ZTAPIProviderAnthropic, "messages", "messages", "https://fast.qianxing.pro", "/v1/messages", 14, 6656},
	} {
		for _, fused := range []bool{false, true} {
			for _, fault := range []string{"upstream-failed", "missing-quote"} {
				t.Run(fmt.Sprintf("%s/fused-%t/%s", route.client, fused, fault), func(t *testing.T) {
					t.Setenv("ZTAPI_WORKBENCH_SINGLE_UPLOAD", "true")
					f := fixture(t, route)
					key := catalogSyncMint(t, f)
					wire, _ := m2MediaWire(t, route)
					task, hold, proof := uuid.NewString(), "", strings.Repeat("a", 64)
					resume := ""
					headers := map[string]string{"X-ZTAPI-Task": task, "X-ZTAPI-Workbench-Stream": "resumable-v1"}
					if fused {
						attempt := uuid.NewString()
						hold = uuid.NewSHA1(uuid.NameSpaceOID, []byte(fmt.Sprintf("workbench-native-v1/%d/%s/%s/0", f.userID, task, attempt))).String()
						headers["X-ZTAPI-Workbench-Fused"], headers["X-ZTAPI-Workbench-Proof"] = "single-v1", proof
						headers["X-ZTAPI-Workbench-Attempt"], headers["X-ZTAPI-Workbench-Step"], headers["X-ZTAPI-Workbench-Stage"] = attempt, uuid.NewString(), "main"
						if route.client == "messages" {
							resume = proof
						}
					} else {
						hold, resume = catalogSyncReserve(t, f, key, task, wire)
					}
					headers["X-ZTAPI-Hold"] = hold
					id := "resp_" + strings.Repeat("c", 32)
					if route.client == "messages" {
						id = "msg_" + strings.Repeat("c", 32)
					}
					sse := m2MediaSSE(route, id)
					if fault == "upstream-failed" {
						if route.client == "responses" {
							sse = strings.Split(sse, "event: response.completed")[0] + fmt.Sprintf("event: response.failed\ndata: {\"type\":\"response.failed\",\"response\":{\"id\":%q,\"status\":\"failed\",\"error\":{\"code\":\"server_error\",\"message\":\"fixture failure\"}}}\n\n", id)
						} else {
							sse = strings.Split(sse, "event: message_delta")[0] + "event: error\ndata: {\"type\":\"error\",\"error\":{\"type\":\"api_error\",\"message\":\"fixture failure\"}}\n\n"
						}
					} else if route.client == "responses" {
						sse = strings.Replace(sse, `"total_tokens":15`, `"total_tokens":15,"output_tokens_details":{"audio_tokens":1}`, 1)
					} else {
						sse = strings.Replace(sse, `"usage":{"output_tokens":3}`, `"usage":{"output_tokens":3,"server_tool_use":{"web_search_requests":1}}`, 1)
					}
					calls := 0
					service.GetHttpClient().Transport = rc39TestTransport(func(req *http.Request) (*http.Response, error) {
						calls++
						require.Equal(t, route.origin+route.path, req.URL.String())
						return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(sse)), Request: req}, nil
					})
					dispatch := catalogSyncPost(t, f, key, "/"+route.client, wire, headers)
					require.Equal(t, 1, calls)
					var row model.ZTAPIRequestSettlement
					require.NoError(t, f.db.Where("operation_id = ?", hold).Take(&row).Error)
					require.Equal(t, model.ZTAPISettlementPending, row.Status, dispatch.Body.String())
					require.True(t, row.Dispatched)
					if fault == "missing-quote" {
						require.Contains(t, row.MissingDimensionsJSON, map[string]string{"responses": "audio_output_tokens", "messages": "web_search"}[route.client])
					}
					snap, err := service.ActiveWorkbenchStreamStore().ReadAfter(context.Background(), hold, 0)
					require.NoError(t, err)
					require.True(t, snap.Exists)
					require.Equal(t, service.WorkbenchStreamStateFailed, snap.State)
					subHeaders := map[string]string{}
					if fused {
						subHeaders["X-ZTAPI-Workbench-Fused"], subHeaders["X-ZTAPI-Workbench-Proof"] = "single-v1", proof
					}
					for _, after := range []int{0, 1} {
						body := fmt.Sprintf(`{"task":%q,"hold":%q,"after_seq":%d,"resume_token":%q}`, task, hold, after, resume)
						start := time.Now()
						rec := catalogSyncPost(t, f, key, "/"+route.client+"/subscribe", body, subHeaders)
						require.Less(t, time.Since(start), 2*time.Second)
						require.Equal(t, http.StatusGone, rec.Code, rec.Body.String())
						require.Equal(t, hold, rec.Header().Get("X-ZTAPI-Budget-Hold"))
						require.Equal(t, "pending", rec.Header().Get("X-ZTAPI-Workbench-Settlement"))
						require.Equal(t, "true", rec.Header().Get("X-ZTAPI-Workbench-Dispatched"))
						require.Equal(t, "expired", rec.Header().Get("X-ZTAPI-Workbench-Frames"))
						require.Contains(t, rec.Body.String(), `"frames_expired":true`)
						require.NotContains(t, rec.Body.String(), "event:")
					}
					var after model.ZTAPIRequestSettlement
					require.NoError(t, f.db.First(&after, row.ID).Error)
					require.Equal(t, row, after)
					require.Equal(t, 1, calls)
				})
			}
		}
	}
}
