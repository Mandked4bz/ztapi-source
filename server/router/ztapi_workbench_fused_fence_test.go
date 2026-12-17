package router

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type fusedTestReply struct {
	status int
	header http.Header
	body   string
	err    error
}

type fusedSlowUpload struct {
	io.ReadCloser
	once    sync.Once
	started chan struct{}
}

func (body *fusedSlowUpload) Read(p []byte) (int, error) {
	n, err := body.ReadCloser.Read(p)
	if n > 0 {
		body.once.Do(func() { close(body.started) })
	}
	return n, err
}

func TestWorkbenchFusedUndispatchedFence(t *testing.T) {
	testWorkbenchFusedUndispatchedFence(t, func(t *testing.T, route m2MediaRoute) m2MediaFixture { return newM2MediaFixture(t, route) })
}

func testWorkbenchFusedUndispatchedFence(t *testing.T, fixture func(*testing.T, m2MediaRoute) m2MediaFixture) {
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
			mint := func() string {
				response := f.accountRequest(http.MethodPost, "/api/workbench/keys",
					fmt.Sprintf(`{"name":%q,"status":1,"expired_time":%d,"remain_quota":%d,"model_limits_enabled":true,"model_limits":%q}`,
						"workbench-r37-"+uuid.NewString(), time.Now().Add(10*time.Minute).Unix(), f.limit, route.public))
				require.Equal(t, 200, response.Code, response.Body.String())
				var row struct{ Data struct{ Key string } }
				require.NoError(t, common.Unmarshal(response.Body.Bytes(), &row))
				return row.Data.Key
			}
			key, otherKey := mint(), mint()
			var before model.User
			require.NoError(t, f.db.First(&before, f.userID).Error)
			wire, _ := m2MediaWire(t, route)
			var upstream atomic.Int32
			supplier := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				upstream.Add(1)
				w.Header().Set("Content-Type", "text/event-stream")
				prefix := "resp_"
				if route.client == "messages" {
					prefix = "msg_"
				}
				fmt.Fprint(w, m2MediaSSE(route, prefix+strings.Repeat("c", 32)))
			}))
			defer supplier.Close()
			local, err := url.Parse(supplier.URL)
			require.NoError(t, err)
			transport := &http.Transport{Proxy: nil}
			defer transport.CloseIdleConnections()
			service.GetHttpClient().Transport = rc39TestTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.String() != route.origin+route.path {
					return nil, fmt.Errorf("fixture blocked non-loopback route")
				}
				r := req.Clone(req.Context())
				r.URL = &url.URL{Scheme: "http", Host: local.Host, Path: route.path}
				r.Host = local.Host
				return transport.RoundTrip(r)
			})
			task, step, delayed := uuid.NewString(), uuid.NewString(), uuid.NewString()
			proof := strings.Repeat("a", 64)
			started := make(chan struct{})
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Header.Get("X-ZTAPI-Workbench-Attempt") == delayed && req.ContentLength < 0 {
					req.Body = &fusedSlowUpload{ReadCloser: req.Body, started: started}
				}
				f.engine.ServeHTTP(w, req)
			}))
			defer server.Close()
			path := "/__workbench_budget/" + route.client
			holdID := func(attempt string) string {
				return uuid.NewSHA1(uuid.NameSpaceOID, []byte(fmt.Sprintf("workbench-native-v1/%d/%s/%s/0", f.userID, task, attempt))).String()
			}
			send := func(suffix, token, marker, attempt string, body io.Reader) fusedTestReply {
				request, err := http.NewRequest(http.MethodPost, server.URL+path+suffix, body)
				if err != nil {
					return fusedTestReply{err: err}
				}
				request.Header.Set("Authorization", "Bearer "+token)
				request.Header.Set("Content-Type", "application/json")
				if marker != "" {
					request.Header.Set("X-ZTAPI-Workbench-Fused", "single-v1")
					request.Header.Set("X-ZTAPI-Workbench-Proof", marker)
				}
				if suffix == "" {
					request.Header.Set("X-ZTAPI-Task", task)
					request.Header.Set("X-ZTAPI-Hold", holdID(attempt))
					request.Header.Set("X-ZTAPI-Workbench-Attempt", attempt)
					request.Header.Set("X-ZTAPI-Workbench-Step", step)
					request.Header.Set("X-ZTAPI-Workbench-Stage", "main")
					request.Header.Set("X-ZTAPI-Workbench-Stream", "resumable-v1")
				}
				client := &http.Client{Transport: transport, Timeout: 12 * time.Second}
				response, err := client.Do(request)
				if err != nil {
					return fusedTestReply{err: err}
				}
				defer response.Body.Close()
				content, err := io.ReadAll(response.Body)
				return fusedTestReply{response.StatusCode, response.Header, string(content), err}
			}
			control := func(suffix, token, marker, hold string, seq int) fusedTestReply {
				body := fmt.Sprintf(`{"task":%q,"hold":%q`, task, hold)
				if route.client == "messages" {
					body += fmt.Sprintf(`,"resume_token":%q`, marker)
				}
				if suffix == "/subscribe" {
					body += fmt.Sprintf(`,"after_seq":%d`, seq)
				}
				return send(suffix, token, marker, "", strings.NewReader(body+"}"))
			}
			assertFence := func(out fusedTestReply, hold string) {
				require.NoError(t, out.err)
				require.Equal(t, 409, out.status, out.body)
				require.Equal(t, hold, out.header.Get("X-ZTAPI-Budget-Hold"))
				require.Equal(t, "released", out.header.Get("X-ZTAPI-Workbench-Settlement"))
				require.Equal(t, "false", out.header.Get("X-ZTAPI-Workbench-Dispatched"))
			}
			lostAttempt := uuid.NewString()
			lost := holdID(lostAttempt)
			require.Equal(t, 404, control("/subscribe", key, "", lost, 0).status, "legacy missing row is unchanged")
			require.Equal(t, 404, control("/subscribe", key, proof, lost, 1).status, "partial stream cannot be certified absent")
			controls := make(chan fusedTestReply, 2)
			for i := 0; i < 2; i++ {
				go func() { controls <- control("/subscribe", key, proof, lost, 0) }()
			}
			for i := 0; i < 2; i++ {
				assertFence(<-controls, lost)
			}
			require.Equal(t, 404, control("/subscribe", key, strings.Repeat("b", 64), lost, 0).status)
			require.Equal(t, 404, control("/subscribe", otherKey, proof, lost, 0).status)
			require.Equal(t, 409, send("", key, proof, lostAttempt, strings.NewReader(wire)).status)

			reader, writer := io.Pipe()
			defer writer.Close()
			reply := make(chan fusedTestReply, 1)
			go func() { reply <- send("", key, proof, delayed, reader) }()
			_, err = io.WriteString(writer, wire[:len(wire)/2])
			require.NoError(t, err)
			select {
			case <-started:
			case <-time.After(4 * time.Second):
				t.Fatal("the origin never started reading the delayed request")
			}
			delayedHold := holdID(delayed)
			assertFence(control("/subscribe", key, proof, delayedHold, 0), delayedHold)
			_, err = io.WriteString(writer, wire[len(wire)/2:])
			require.NoError(t, err)
			require.NoError(t, writer.Close())
			out := <-reply
			require.NoError(t, out.err)
			require.Equal(t, 409, out.status, out.body)
			// The fully received variant below must fail even if proxy buffering hid
			// its first bytes from the app until after the fence was committed.
			require.Equal(t, 409, send("", key, proof, delayed, strings.NewReader(wire)).status)
			cancelAttempt := uuid.NewString()
			cancel := control("/cancel", key, proof, holdID(cancelAttempt), 0)
			require.Equal(t, 200, cancel.status)
			require.Contains(t, cancel.body, `"cancel_state":"stopped"`)
			require.Equal(t, 409, send("", key, proof, cancelAttempt, strings.NewReader(wire)).status)
			require.Zero(t, upstream.Load())
			var count int64
			require.NoError(t, f.db.Model(&model.ZTAPIRequestSettlement{}).Where("workbench_task_id = ?", task).Count(&count).Error)
			require.Zero(t, count, "a fence is not a financial row")
			var wallet model.User
			require.NoError(t, f.db.First(&wallet, f.userID).Error)
			require.Equal(t, before.Quota, wallet.Quota)

			next := uuid.NewString()
			accepted := send("", key, proof, next, strings.NewReader(wire))
			require.NoError(t, accepted.err)
			require.Equal(t, 200, accepted.status, accepted.body)
			require.EqualValues(t, 1, upstream.Load())
			var settled model.ZTAPIRequestSettlement
			require.NoError(t, f.db.Where("operation_id = ?", holdID(next)).Take(&settled).Error)
			require.Equal(t, model.ZTAPISettlementSettled, settled.Status)
			require.NoError(t, f.db.First(&wallet, f.userID).Error)
			require.EqualValues(t, int64(before.Quota)-settled.ChargedQuota, wallet.Quota)
			resumed := control("/subscribe", key, proof, holdID(next), 0)
			require.Equal(t, 200, resumed.status, "dispatch won; replay the real result, never certify release")
			require.Contains(t, resumed.body, "m2-image-result")
			for i := 0; i < 5; i++ {
				hold := holdID(uuid.NewString())
				assertFence(control("/subscribe", key, proof, hold, 0), hold)
			}
			require.Equal(t, 404, control("/subscribe", key, proof, holdID(uuid.NewString()), 0).status,
				"exhausting the per-key fence limit must not return proof")
			assertFence(control("/subscribe", key, proof, lost, 0), lost)
			require.NoError(t, f.db.Model(&model.ZTAPIRequestSettlement{}).Where("workbench_task_id = ?", task).Count(&count).Error)
			require.EqualValues(t, 1, count)
			// Open circuits cannot invent a receipt; an outage continues to be ambiguous.
			require.NoError(t, f.db.Migrator().DropTable(&model.ZTAPIWorkbenchFusedAttempt{}))
			unknown := control("/subscribe", key, proof, holdID(uuid.NewString()), 0)
			require.Equal(t, 503, unknown.status)
			require.Empty(t, unknown.header.Get("X-ZTAPI-Workbench-Settlement"))
		})
	}
}
