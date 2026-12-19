package router

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestWorkbenchFusedLoopback(t *testing.T) {
	testWorkbenchFusedLoopback(t, func(t *testing.T, route m2MediaRoute) m2MediaFixture { return newM2MediaFixture(t, route) })
}

func testWorkbenchFusedLoopback(t *testing.T, fixture func(*testing.T, m2MediaRoute) m2MediaFixture, parentMode ...string) {
	t.Helper()
	for _, route := range []m2MediaRoute{
		{"zt-gpt-6-sol", "gpt-6-sol", "gpt-6-sol", model.ZTAPIProviderOpenAI,
			"responses", "responses", "https://fast.qianxing.pro", "/v1/responses", 42, 12288},
		{"zt-claude-opus-5.5", "claude-opus-5-5", "claude-opus-5-5", model.ZTAPIProviderAnthropic,
			"messages", "messages", "https://fast.qianxing.pro", "/v1/messages", 14, 6656},
	} {
		t.Run(route.client, func(t *testing.T) {
			t.Setenv("ZTAPI_WORKBENCH_SINGLE_UPLOAD", "true")
			f := fixture(t, route)
			require.Contains(t, f.accountRequest(http.MethodGet, "/.well-known/ztapi-workbench", "").Body.String(),
				`"single_upload":"single-v1"`)
			if len(parentMode) != 0 {
				require.Contains(t, f.accountRequest(http.MethodGet, "/.well-known/ztapi-workbench", "").Body.String(), `"parent_budget":"wire-bound-v1"`)
			}
			key := f.accountRequest(http.MethodPost, "/api/workbench/keys",
				fmt.Sprintf(`{"name":%q,"status":1,"expired_time":%d,"remain_quota":%d,"model_limits_enabled":true,"model_limits":%q}`,
					"workbench-r37-"+uuid.NewString(), time.Now().Add(10*time.Minute).Unix(), f.limit, route.public))
			require.Equal(t, http.StatusOK, key.Code, key.Body.String())
			var minted struct {
				Data struct {
					ID  int
					Key string
				}
			}
			require.NoError(t, common.Unmarshal(key.Body.Bytes(), &minted))
			wire, _ := m2MediaWire(t, route)
			var before model.User
			require.NoError(t, f.db.First(&before, f.userID).Error)
			var calls atomic.Int32
			supplier := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method != http.MethodPost || req.URL.Path != route.path || req.Header.Get("X-ZTAPI-Workbench-Proof") != "" {
					t.Error("unexpected upstream payload or leaked control proof")
					http.Error(w, "bad upstream fixture request", 400)
					return
				}
				body, _ := io.ReadAll(req.Body)
				if !strings.Contains(string(body), route.upstream) {
					t.Error("wrong upstream route")
				}
				if calls.Add(1) == 1 {
					http.Error(w, "edge interrupted", 520)
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				id := "resp_" + strings.Repeat("c", 32)
				if route.client == "messages" {
					id = "msg_" + strings.Repeat("c", 32)
				}
				fmt.Fprint(w, m2MediaSSE(route, id))
			}))
			defer supplier.Close()
			supplierURL, err := url.Parse(supplier.URL)
			require.NoError(t, err)
			transport := &http.Transport{Proxy: nil}
			defer transport.CloseIdleConnections()
			service.GetHttpClient().Transport = rc39TestTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.String() != route.origin+route.path {
					return nil, fmt.Errorf("fixture blocked non-loopback route")
				}
				r := req.Clone(req.Context())
				r.URL = &url.URL{Scheme: "http", Host: supplierURL.Host, Path: route.path}
				r.Host = supplierURL.Host
				return transport.RoundTrip(r)
			})
			server := httptest.NewServer(f.engine)
			defer server.Close()
			task, step := uuid.NewString(), uuid.NewString()
			parent := task
			if len(parentMode) != 0 && parentMode[0] == "distinct" {
				parent = uuid.NewString()
			}
			proof := strings.Repeat("a", 64)
			holdID := func(attempt string) string {
				return uuid.NewSHA1(uuid.NameSpaceOID, []byte(fmt.Sprintf("workbench-native-v1/%d/%s/%s/0", f.userID, task, attempt))).String()
			}
			request := func(path, body, attempt, retry, cap, token string) (int, http.Header, string) {
				req, err := http.NewRequest(http.MethodPost, server.URL+"/__workbench_budget/"+route.client+path, strings.NewReader(body))
				require.NoError(t, err)
				req.Header.Set("Authorization", "Bearer "+minted.Data.Key)
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("X-ZTAPI-Workbench-Fused", "single-v1")
				req.Header.Set("X-ZTAPI-Workbench-Proof", token)
				if path == "" {
					req.Header.Set("X-ZTAPI-Task", task)
					req.Header.Set("X-ZTAPI-Hold", holdID(attempt))
					req.Header.Set("X-ZTAPI-Workbench-Attempt", attempt)
					req.Header.Set("X-ZTAPI-Workbench-Step", step)
					req.Header.Set("X-ZTAPI-Workbench-Stage", "main")
					req.Header.Set("X-ZTAPI-Workbench-Stream", "resumable-v1")
					if len(parentMode) != 0 {
						req.Header.Set("X-ZTAPI-Workbench-Parent", parent)
						req.Header.Set("X-ZTAPI-Workbench-Parent-Limit", fmt.Sprint(f.limit))
					}
					if retry != "" {
						req.Header.Set("X-ZTAPI-Workbench-Retry-Of", retry)
						req.Header.Set("X-ZTAPI-Workbench-Retry-Cap", cap)
					}
				}
				peer := &http.Client{Timeout: 5 * time.Second}
				res, err := peer.Do(req)
				require.NoError(t, err)
				defer res.Body.Close()
				data, err := io.ReadAll(res.Body)
				require.NoError(t, err)
				return res.StatusCode, res.Header, string(data)
			}
			attempt := uuid.NewString()
			hold := holdID(attempt)
			status, _, body := request("", wire, attempt, "", "", proof)
			require.Equal(t, 520, status, body)
			var original model.ZTAPIRequestSettlement
			require.NoError(t, f.db.Where("operation_id = ?", hold).Take(&original).Error)
			require.Equal(t, model.ZTAPISettlementPending, original.Status)
			require.True(t, original.Dispatched)
			require.Equal(t, common.HashZTAPIKey(wire), original.WorkbenchBodySHA256)
			status, _, _ = request("/subscribe", fmt.Sprintf(`{"task":%q,"hold":%q,"after_seq":0}`, task, hold), "", "", "", strings.Repeat("b", 64))
			require.Equal(t, 404, status, "bound proof must not be forgeable")
			status, header, body := request("/subscribe", fmt.Sprintf(`{"task":%q,"hold":%q,"after_seq":0}`, task, hold), "", "", "", proof)
			require.Equal(t, 410, status, body)
			require.Equal(t, "pending-ended", header.Get("X-ZTAPI-Workbench-Recovery"))
			status, _, body = request("", wire, uuid.NewString(), hold, "1", proof)
			require.Equal(t, 402, status, body)
			require.EqualValues(t, 1, calls.Load())
			type raceReply struct {
				attempt string
				status  int
				header  http.Header
				body    string
			}
			results := make(chan raceReply, 2)
			for range 2 {
				go func() {
					id := uuid.NewString()
					code, h, content := request("", wire, id, hold, fmt.Sprint(original.ReservedQuota), proof)
					results <- raceReply{id, code, h, content}
				}()
			}
			win, lose := <-results, <-results
			if lose.status == 200 {
				win, lose = lose, win
			}
			require.Equal(t, 200, win.status, win.body)
			require.Equal(t, 409, lose.status, lose.body)
			next := win.attempt
			require.Equal(t, holdID(next), win.header.Get("X-ZTAPI-Budget-Hold"))
			require.Contains(t, win.body, "m2-image-result")
			status, _, _ = request("", wire, next, hold, fmt.Sprint(original.ReservedQuota), proof)
			require.Equal(t, 409, status)
			status, _, _ = request("", wire, uuid.NewString(), hold, fmt.Sprint(original.ReservedQuota), proof)
			require.Equal(t, 409, status)
			require.EqualValues(t, 2, calls.Load())
			var after, replacement model.ZTAPIRequestSettlement
			require.NoError(t, f.db.First(&after, original.ID).Error)
			require.NoError(t, f.db.Where("operation_id = ?", holdID(next)).Take(&replacement).Error)
			require.Equal(t, model.ZTAPISettlementPending, after.Status)
			require.Equal(t, original.ReservedQuota, after.ReservedQuota)
			require.Equal(t, model.ZTAPISettlementSettled, replacement.Status, replacement.MissingDimensionsJSON)
			var wallet model.User
			require.NoError(t, f.db.First(&wallet, f.userID).Error)
			require.EqualValues(t, int64(before.Quota)-original.ReservedQuota-replacement.ChargedQuota, wallet.Quota)
			var all int64
			require.NoError(t, f.db.Model(&model.ZTAPIRequestSettlement{}).Where("workbench_task_id = ?", task).Count(&all).Error)
			require.EqualValues(t, 2, all)
			if len(parentMode) != 0 {
				var link model.ZTAPIWorkbenchParentTaskLink
				require.NoError(t, f.db.Where("task_id = ?", task).Take(&link).Error)
				require.Equal(t, parent, link.ParentID)
				var budget model.ZTAPIWorkbenchParentBudget
				require.NoError(t, f.db.Where("id = ?", parent).Take(&budget).Error)
				require.Equal(t, f.limit, budget.LimitQuota)
			}
		})
	}
}
