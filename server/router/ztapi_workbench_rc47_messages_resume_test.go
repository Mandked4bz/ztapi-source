package router

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRC47MessagesStreamResume(t *testing.T) {
	for _, tc := range []struct{ name, path, mode string }{
		{"native_disconnected_replay", "/v1/messages", "rc47-replay:pilot-messages"},
		{"converted_disconnected_replay", "/v1/chat/completions", "rc47-replay:pilot-messages-chat"},
		{"disconnect_before_headers", "/v1/messages", "rc47-preheaders:pilot-messages"},
		{"cancel_via_drain", "/v1/messages", "rc47-cancel:pilot-messages"},
		{"truncation_withholds_terminal", "/v1/messages", "rc47-truncated:pilot-messages"},
		{"settlement_failure_withholds_received_terminal", "/v1/messages", "rc47-settlement-failure:pilot-messages"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testZTAPIWorkbenchRelayLoopback(t, "claude-sonnet-5", tc.path, tc.mode)
		})
	}
}

func testRC47MessagesResume(t *testing.T, api *httptest.Server, drainEngine *gin.Engine, db *gorm.DB, public, secret, mode string, hits *atomic.Int32, entered, stopped <-chan struct{}, proceed func()) {
	t.Helper()
	const path = "/__workbench_budget/messages"
	const tokenHeader = "X-ZTAPI-Workbench-Resume-Token"
	const streamHeader = "X-ZTAPI-Workbench-Stream"
	drain := httptest.NewServer(drainEngine)
	t.Cleanup(drain.Close)
	ctx, stop := context.WithTimeout(context.Background(), 10*time.Second)
	defer stop()
	post := func(ctx context.Context, srv *httptest.Server, route, credential, payload string, headers map[string]string) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+route, strings.NewReader(payload))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		if credential != "" {
			req.Header.Set("Authorization", "Bearer "+credential)
		}
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		return srv.Client().Do(req)
	}
	read := func(resp *http.Response, err error) (int, http.Header, string) {
		t.Helper()
		require.NoError(t, err)
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return resp.StatusCode, resp.Header, string(body)
	}
	getManifest := func(srv *httptest.Server) map[string]any {
		t.Helper()
		status, _, body := read(srv.Client().Get(srv.URL + "/.well-known/ztapi-workbench"))
		require.Equal(t, http.StatusOK, status)
		var manifest map[string]any
		require.NoError(t, common.Unmarshal([]byte(body), &manifest))
		return manifest
	}
	locked := getManifest(drain)
	require.Equal(t, "locked", locked["dispatch"])
	require.NotContains(t, locked, "messages_stream_resume")

	task := uuid.NewString()
	wire := fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"rc35-stream-fixture"}],"stream":true,"max_tokens":1024}`, public)
	reserve := fmt.Sprintf(`{"task":%q,"request":%q,"model":%q,"legs":[{"stage":"main","wire":%q}]}`, task, uuid.NewString(), public, wire)
	status, hdr, raw := read(post(ctx, api, path+"/reserve", secret, reserve, nil))
	require.Equal(t, http.StatusOK, status, raw)
	token := hdr.Get(tokenHeader)
	require.Regexp(t, `^[0-9a-f]{64}$`, token)
	require.Equal(t, "no-store", hdr.Get("Cache-Control"))
	var result struct{ Holds []struct{ ID string } }
	require.NoError(t, common.Unmarshal([]byte(raw), &result))
	require.Len(t, result.Holds, 1)
	hold := result.Holds[0].ID
	status, hdr, rawRetry := read(post(ctx, api, path+"/reserve", secret, reserve, nil))
	require.Equal(t, http.StatusOK, status, rawRetry)
	require.JSONEq(t, raw, rawRetry)
	require.Equal(t, token, hdr.Get(tokenHeader))
	status, _, _ = read(post(ctx, drain, path+"/reserve", secret, reserve, nil))
	require.Equal(t, http.StatusServiceUnavailable, status)
	dispatchHeaders := map[string]string{"X-ZTAPI-Task": task, "X-ZTAPI-Hold": hold, streamHeader: "resumable-v1"}
	status, _, _ = read(post(ctx, drain, path, secret, wire, dispatchHeaders))
	require.Equal(t, http.StatusServiceUnavailable, status)
	sub := func(after int, tok string) string {
		return fmt.Sprintf(`{"task":%q,"hold":%q,"after_seq":%d,"resume_token":%q}`, task, hold, after, tok)
	}
	cancelBody := func(tok string) string {
		return fmt.Sprintf(`{"task":%q,"hold":%q,"resume_token":%q}`, task, hold, tok)
	}
	for _, invalid := range []string{"", strings.ToUpper(token), strings.Repeat("a", 65)} {
		status, _, _ = read(post(ctx, drain, path+"/subscribe", secret, sub(0, invalid), nil))
		require.Equal(t, http.StatusNotFound, status)
		status, _, _ = read(post(ctx, drain, path+"/cancel", secret, cancelBody(invalid), nil))
		require.Equal(t, http.StatusNotFound, status)
	}
	status, _, _ = read(post(ctx, drain, path+"/cancel", "", cancelBody(token), nil))
	require.Equal(t, http.StatusUnauthorized, status)
	var owner model.ZTAPIRequestSettlement
	require.NoError(t, db.Take(&owner, "operation_id = ?", hold).Error)
	otherSecret, hash, prefix, err := common.GenerateZTAPIWorkbenchKey()
	require.NoError(t, err)
	otherKey := model.Token{UserId: owner.UserID, KeyHash: hash, KeyPrefix: prefix, Name: "workbench-r37-" + uuid.NewString(),
		Status: common.TokenStatusEnabled, ExpiredTime: time.Now().Add(10 * time.Minute).Unix(), RemainQuota: 100000,
		ModelLimitsEnabled: true, ModelLimits: public, WorkbenchOnly: true}
	require.NoError(t, db.Create(&otherKey).Error)
	status, _, _ = read(post(ctx, drain, path+"/subscribe", otherSecret, sub(0, token), nil))
	require.Equal(t, http.StatusNotFound, status)
	status, _, _ = read(post(ctx, drain, path+"/cancel", otherSecret, cancelBody(token), nil))
	require.Equal(t, http.StatusNotFound, status)

	responsesEngine := gin.New()
	responsesEngine.Use(middleware.RequestId(), middleware.I18n(), middleware.BodyStorageCleanup())
	MountZTAPIWorkbenchRoutes(responsesEngine, 500000)
	responses := httptest.NewServer(responsesEngine)
	t.Cleanup(responses.Close)
	require.NotContains(t, getManifest(responses), "messages_stream_resume")
	for _, action := range []string{"subscribe", "cancel"} {
		status, _, _ = read(post(ctx, responses, "/__workbench_budget/responses/"+action, secret, fmt.Sprintf(`{"task":%q,"hold":%q}`, task, hold), nil))
		require.Equal(t, http.StatusNotFound, status, "Responses must not bypass the Messages token gate")
	}

	postCtx, disconnect := context.WithCancel(ctx)
	defer disconnect()
	after := 0
	var attached *bufio.Scanner
	unsettled := mode == "truncated" || mode == "settlement-failure" || mode == "cancel"
	if mode == "settlement-failure" {
		require.NoError(t, db.Exec(`CREATE TRIGGER rc47_reject_settlement BEFORE UPDATE OF status ON ztapi_request_settlements
			WHEN NEW.status = 'settled' BEGIN SELECT RAISE(ABORT, 'simulated settlement failure'); END`).Error)
	}
	if mode == "preheaders" {
		done := make(chan error, 1)
		go func() {
			resp, err := post(postCtx, api, path, secret, wire, dispatchHeaders)
			if resp != nil {
				resp.Body.Close()
			}
			done <- err
		}()
		select {
		case <-entered:
		case <-ctx.Done():
			t.Fatal("upstream never started")
		}
		disconnect()
		select {
		case err := <-done:
			require.ErrorIs(t, err, context.Canceled)
		case <-ctx.Done():
			t.Fatal("dispatch connection did not close")
		}
	} else {
		resp, err := post(postCtx, api, path, secret, wire, dispatchHeaders)
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		require.Equal(t, token, resp.Header.Get(tokenHeader))
		require.Equal(t, "resumable-v1", resp.Header.Get(streamHeader))
		scanner := bufio.NewScanner(resp.Body)
		for scanner.Scan() {
			line := scanner.Text()
			require.NotEqual(t, "event: message_stop", line)
			if id, ok := strings.CutPrefix(line, "id: "); ok {
				after, err = strconv.Atoi(id)
				require.NoError(t, err)
			}
			if strings.Contains(line, "fixture-part-one") {
				break
			}
		}
		require.NoError(t, scanner.Err())
		require.Positive(t, after)
		if mode == "settlement-failure" {
			attached = scanner
		} else {
			disconnect()
			resp.Body.Close()
		}
	}
	var row model.ZTAPIRequestSettlement
	require.NoError(t, db.Where("operation_id = ?", hold).Take(&row).Error)
	require.True(t, row.Dispatched)
	require.Equal(t, model.ZTAPISettlementReserved, row.Status)
	require.Zero(t, row.ChargedQuota)
	status, _, _ = read(post(ctx, api, path, secret, wire, dispatchHeaders))
	require.Equal(t, http.StatusConflict, status, "same hold must not dispatch again while detached")
	if mode == "cancel" {
		status, _, raw = read(post(ctx, drain, path+"/cancel", secret, cancelBody(token), nil))
		require.Equal(t, http.StatusOK, status, raw)
		require.Contains(t, raw, `"cancelled":true`)
		select {
		case <-stopped:
		case <-ctx.Done():
			t.Fatal("cancel did not stop the detached request")
		}
	} else {
		// Attach with the reserve token while the original request is disconnected
		// and upstream is still paused (even before dispatch SSE headers).
		resp, err := post(ctx, drain, path+"/subscribe", secret, sub(after, token), nil)
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		proceed()
		status, hdr, raw = read(resp, nil)
		require.Equal(t, "resumable-v1", hdr.Get(streamHeader))
		if unsettled {
			require.NotContains(t, raw, "event: message_stop\n")
		} else {
			require.Contains(t, raw, fmt.Sprintf("id: %d\n", after+1))
			require.Equal(t, 1, strings.Count(raw, "event: message_stop\n"))
			if after > 0 {
				require.NotContains(t, raw, "fixture-part-one")
			}
		}
	}
	if attached != nil {
		for attached.Scan() {
			require.NotEqual(t, "event: message_stop", attached.Text())
		}
		require.NoError(t, attached.Err())
	}

	status, hdr, raw = read(post(ctx, drain, path+"/subscribe", secret, sub(0, token), nil))
	if mode == "cancel" {
		// Cancellation closes the stream before the detached relay necessarily
		// finishes billing. Wait for that independent transition, not just EOF.
		require.Eventually(t, func() bool {
			return db.Where("operation_id = ?", hold).Take(&row).Error == nil && row.Status == model.ZTAPISettlementPending
		}, 2*time.Second, 10*time.Millisecond)
	}
	require.NoError(t, db.Where("operation_id = ?", hold).Take(&row).Error)
	var ledger []model.BalanceLedger
	require.NoError(t, db.Where("request_id = ?", hold).Find(&ledger).Error)
	if unsettled && mode != "cancel" {
		require.Equal(t, http.StatusGone, status, raw)
		require.Equal(t, hold, hdr.Get("X-ZTAPI-Budget-Hold"))
		require.Equal(t, model.ZTAPISettlementPending, hdr.Get("X-ZTAPI-Workbench-Settlement"))
		require.Equal(t, "true", hdr.Get("X-ZTAPI-Workbench-Dispatched"))
		require.Equal(t, "expired", hdr.Get("X-ZTAPI-Workbench-Frames"))
		require.Contains(t, raw, `"frames_expired":true`)
		require.NotContains(t, raw, "event:")
	} else {
		require.Equal(t, http.StatusOK, status, raw)
		require.Contains(t, raw, "id: 1\nevent: message_start")
		require.Contains(t, raw, "fixture-part-one")
	}
	if unsettled {
		require.NotContains(t, raw, "event: message_stop\n")
		require.Equal(t, model.ZTAPISettlementPending, row.Status)
		require.Zero(t, row.ChargedQuota)
		require.Len(t, ledger, 1)
	} else {
		require.Equal(t, 1, strings.Count(raw, "event: message_stop\n"))
		require.Equal(t, model.ZTAPISettlementSettled, row.Status)
		require.Equal(t, 1, row.FinalAttempt)
		require.Positive(t, row.ChargedQuota)
		require.Len(t, ledger, 2)
		require.Equal(t, -row.ChargedQuota, ledger[0].Delta+ledger[1].Delta)
	}
	var attempts int64
	require.NoError(t, db.Model(&model.ZTAPIRequestAttempt{}).Where("settlement_id = ?", row.ID).Count(&attempts).Error)
	require.EqualValues(t, 1, attempts)
	require.EqualValues(t, 1, hits.Load())
	if mode == "replay" {
		t.Setenv("ZTAPI_WORKBENCH_DISABLE_STREAM_RESUME", "true")
		require.NotContains(t, getManifest(api), "messages_stream_resume")
		status, _, _ = read(post(ctx, api, path, secret, wire, dispatchHeaders))
		require.Equal(t, http.StatusServiceUnavailable, status)
		status, _, raw = read(post(ctx, drain, path+"/subscribe", secret, sub(after, token), nil))
		require.Equal(t, http.StatusOK, status, raw)
		require.Contains(t, raw, "event: message_stop\n", "disabling new resume negotiation must not break drain")
		require.EqualValues(t, 1, hits.Load())
	}
}
