package router

import (
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestWorkbenchFusedResponsesContract(t *testing.T) {
	testFusedResponsesContract(t, func(t *testing.T, route m2MediaRoute) m2MediaFixture {
		return newM2MediaFixtureWithMarket(t, route, setupZTAPIAuthRouterTestDB, true)
	})
}

func testFusedResponsesContract(t *testing.T, fixture func(*testing.T, m2MediaRoute) m2MediaFixture) {
	t.Setenv("ZTAPI_WORKBENCH_SINGLE_UPLOAD", "true")
	hub := m2MediaRoute{"zt-gpt-5.6-luna", "gpt-5.6-luna", "gpt-5.6-luna-hc", model.ZTAPIProviderOpenAI, "responses", "responses", m2YunxinOrigin, "/v1/responses", 2, 0}
	xcloud := m2MediaRoute{"zt-deepseek-v4.1-flash", "deepseek-v4.1-flash", "deepseek-v4.1-flash", model.ZTAPIProviderDeepSeek, "responses", "responses", model.ZTAPIWorkbenchXcloudOrigin, "/v1/responses", 8, 0}
	direct := m2MediaRoute{"zt-gpt-6-sol", "gpt-6-sol", "gpt-6-sol", model.ZTAPIProviderOpenAI, "responses", "responses", "https://fast.qianxing.pro", "/v1/responses", 42, 12288}
	for _, tc := range []struct {
		name   string
		route  m2MediaRoute
		status int
	}{
		{"hub", hub, 200}, {"direct", direct, 200}, {"malicious", hub, 200},
		{"payment", xcloud, 402}, {"auth", direct, 401}, {"forbidden", direct, 403}, {"wallet", hub, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := tc.route
			f := fixture(t, r)
			key, task, attempt := catalogSyncMint(t, f), uuid.NewString(), uuid.NewString()
			if tc.status == 0 {
				require.NoError(t, f.db.Model(&model.User{}).Where("id = ?", f.userID).Update("quota", 0).Error)
			}
			var before model.User
			require.NoError(t, f.db.First(&before, f.userID).Error)
			wire := fmt.Sprintf(`{"model":%q,"stream":true,"store":false,"input":[{"role":"user","content":"fixture"}],"max_output_tokens":3072}`, r.public)
			hold := uuid.NewSHA1(uuid.NameSpaceOID, []byte(fmt.Sprintf("workbench-native-v1/%d/%s/%s/0", f.userID, task, attempt))).String()
			proof := strings.Repeat("a", 64)
			var calls atomic.Int32
			service.GetHttpClient().Transport = rc39TestTransport(func(req *http.Request) (*http.Response, error) {
				calls.Add(1)
				if req.Method != "POST" || req.URL.String() != r.origin+r.path || tc.status == 0 {
					return nil, fmt.Errorf("unexpected dispatch")
				}
				header := http.Header{"Content-Type": {"application/json"}}
				body := `{"error":{"type":"authentication_error","code":"insufficient_quota","message":"private-diagnostic"}}`
				if tc.status == 200 {
					header.Set("Content-Type", "text/event-stream")
					parts := strings.Split(m2MediaSSE(r, "resp_fixture123456789012345"), "\n\n")
					timing := "event: responsesapi.websocket_timing\ndata: " + `{"type":"responsesapi.websocket_timing","id":"diag","response_id":"resp_inner","timing_metrics":{"response_id":"resp_inner","usage":null,"error":null},"response":null}` + "\n\n"
					meta := "event: codex.response.metadata\ndata: " + `{"type":"codex.response.metadata","id":"diag","response":{"id":"resp_inner","usage":null},"error":null}` + "\n\n"
					body = parts[0] + "\n\n" + strings.Repeat(parts[1]+"\n\n", 27) + timing + meta + parts[2] + "\n\n"
					if tc.name == "direct" {
						body = timing + meta + body
					}
					if tc.name == "malicious" {
						body = strings.Replace(body, `"usage":null`, `"usage":{"input_tokens":7}`, 1)
					}
				}
				return &http.Response{StatusCode: tc.status, Header: header, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
			})
			rec := catalogSyncPost(t, f, key, "/responses", wire, map[string]string{
				"X-ZTAPI-Task": task, "X-ZTAPI-Hold": hold, "X-ZTAPI-Workbench-Attempt": attempt, "X-ZTAPI-Workbench-Step": uuid.NewString(),
				"X-ZTAPI-Workbench-Fused": "single-v1", "X-ZTAPI-Workbench-Proof": proof, "X-ZTAPI-Workbench-Stage": "main", "X-ZTAPI-Workbench-Stream": "resumable-v1",
			})
			h := rec.Result().Header
			const reserved = "X-ZTAPI-Workbench-Reserved-Quota"
			if tc.status == 0 {
				require.Equal(t, 402, rec.Code)
				require.Equal(t, "wallet-insufficient", h.Get("X-ZTAPI-Workbench-Budget-Reason"))
				require.Empty(t, h.Get(reserved))
				require.Zero(t, calls.Load())
				return
			}
			require.EqualValues(t, 1, calls.Load(), "status=%d", rec.Code)
			var row model.ZTAPIRequestSettlement
			require.NoError(t, f.db.Where("operation_id = ?", hold).Take(&row).Error)
			require.True(t, row.Dispatched)
			require.Positive(t, row.ReservedQuota)
			require.Equal(t, strconv.FormatInt(row.ReservedQuota, 10), h.Get(reserved))
			require.Equal(t, hold, h.Get("X-ZTAPI-Budget-Hold"))
			if tc.status != 200 {
				require.Equal(t, 503, rec.Code)
				require.Equal(t, "true", h.Get("X-ZTAPI-Workbench-Dispatched"))
				require.Equal(t, "upstream-rejected", h.Get("X-ZTAPI-Workbench-Error"))
				require.Empty(t, h.Get("X-ZTAPI-Workbench-Budget-Reason"))
				require.NotContains(t, rec.Body.String(), "private-diagnostic")
				var a model.ZTAPIRequestAttempt
				require.NoError(t, f.db.Where("settlement_id = ?", row.ID).Take(&a).Error)
				require.Equal(t, tc.status, a.HTTPStatus)
				require.NotNil(t, a.WorkbenchUpstreamError)
				require.Equal(t, tc.status, a.WorkbenchUpstreamError.Status)
				for _, want := range []int{1, 0} {
					n, err := model.ReleaseZTAPIRejectedDispatchedHolds(10)
					require.NoError(t, err)
					require.Equal(t, want, n)
				}
				require.NoError(t, f.db.First(&row, row.ID).Error)
				require.Equal(t, model.ZTAPISettlementReleased, row.Status)
				require.Zero(t, row.ChargedQuota)
			} else {
				if tc.name == "malicious" {
					require.NotContains(t, rec.Body.String(), "response.completed")
					require.Equal(t, model.ZTAPISettlementPending, row.Status)
					require.Zero(t, row.ChargedQuota)
					return
				}
				require.Equal(t, 200, rec.Code)
				require.Equal(t, model.ZTAPISettlementSettled, row.Status, row.MissingDimensionsJSON)
				require.Positive(t, row.ChargedQuota)
				require.Contains(t, rec.Body.String(), "response.completed")
				require.NotContains(t, rec.Body.String(), "resp_inner")
				for range 2 {
					replay := catalogSyncPost(t, f, key, "/responses/subscribe", fmt.Sprintf(`{"task":%q,"hold":%q,"after_seq":0}`, task, hold), map[string]string{
						"X-ZTAPI-Workbench-Fused": "single-v1", "X-ZTAPI-Workbench-Proof": proof,
					})
					require.Equal(t, 200, replay.Code)
					require.Contains(t, replay.Body.String(), "response.completed")
					require.NotContains(t, replay.Body.String(), "websocket_timing")
					require.NotContains(t, replay.Body.String(), "codex.response.metadata")
					require.Equal(t, 27, strings.Count(replay.Body.String(), "event: response.output_text.delta"))
				}
			}
			require.EqualValues(t, 1, calls.Load())
			var after model.User
			require.NoError(t, f.db.First(&after, f.userID).Error)
			require.EqualValues(t, row.ChargedQuota, before.Quota-after.Quota)
		})
	}
}
