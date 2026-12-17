package router

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type inMemoryRESPStore struct {
	mu     sync.Mutex
	hashes map[string]map[string]string
	lists  map[string][]string
}

func (s *inMemoryRESPStore) deleteKey(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.hashes, key)
	delete(s.lists, key)
}

func newTestStreamResumeRedisClient(t *testing.T) (*redis.Client, *inMemoryRESPStore) {
	t.Helper()
	state := &inMemoryRESPStore{
		hashes: make(map[string]map[string]string),
		lists:  make(map[string][]string),
	}

	execCmd := func(args []string) string {
		cmd := strings.ToLower(args[0])
		switch cmd {
		case "ping":
			return "+PONG\r\n"
		case "del":
			removed := 0
			for _, k := range args[1:] {
				if _, ok := state.hashes[k]; ok {
					delete(state.hashes, k)
					removed++
				}
				if _, ok := state.lists[k]; ok {
					delete(state.lists, k)
					removed++
				}
			}
			return fmt.Sprintf(":%d\r\n", removed)
		case "pexpire":
			key := args[1]
			_, hOK := state.hashes[key]
			_, lOK := state.lists[key]
			if hOK || lOK {
				return ":1\r\n"
			}
			return ":0\r\n"
		case "hset":
			key := args[1]
			h := state.hashes[key]
			if h == nil {
				h = make(map[string]string)
				state.hashes[key] = h
			}
			added := 0
			for i := 2; i+1 < len(args); i += 2 {
				if _, exists := h[args[i]]; !exists {
					added++
				}
				h[args[i]] = args[i+1]
			}
			return fmt.Sprintf(":%d\r\n", added)
		case "hincrby":
			key, field := args[1], args[2]
			delta, _ := strconv.ParseInt(args[3], 10, 64)
			h := state.hashes[key]
			if h == nil {
				h = make(map[string]string)
				state.hashes[key] = h
			}
			cur, _ := strconv.ParseInt(h[field], 10, 64)
			next := cur + delta
			h[field] = strconv.FormatInt(next, 10)
			return fmt.Sprintf(":%d\r\n", next)
		case "hmget":
			key := args[1]
			h := state.hashes[key]
			var b strings.Builder
			fmt.Fprintf(&b, "*%d\r\n", len(args)-2)
			for _, field := range args[2:] {
				val, ok := h[field]
				if !ok {
					b.WriteString("$-1\r\n")
				} else {
					fmt.Fprintf(&b, "$%d\r\n%s\r\n", len(val), val)
				}
			}
			return b.String()
		case "rpush":
			key := args[1]
			state.lists[key] = append(state.lists[key], args[2:]...)
			return fmt.Sprintf(":%d\r\n", len(state.lists[key]))
		case "lrange":
			key := args[1]
			start, _ := strconv.Atoi(args[2])
			stop, _ := strconv.Atoi(args[3])
			list := state.lists[key]
			n := len(list)
			if start < 0 {
				start = n + start
			}
			if stop < 0 {
				stop = n + stop
			}
			if start < 0 {
				start = 0
			}
			if n == 0 || start >= n || stop < start {
				return "*0\r\n"
			}
			if stop >= n {
				stop = n - 1
			}
			slice := list[start : stop+1]
			var b strings.Builder
			fmt.Fprintf(&b, "*%d\r\n", len(slice))
			for _, item := range slice {
				fmt.Fprintf(&b, "$%d\r\n%s\r\n", len(item), item)
			}
			return b.String()
		default:
			return "-ERR unsupported command " + cmd + "\r\n"
		}
	}

	client := redis.NewClient(&redis.Options{
		MaxRetries: -1,
		PoolSize:   4,
		Dialer: func(context.Context, string, string) (net.Conn, error) {
			cConn, sConn := net.Pipe()
			go func() {
				defer sConn.Close()
				reader := bufio.NewReader(sConn)
				writer := bufio.NewWriter(sConn)
				var inTx bool
				var queued [][]string
				for {
					line, err := reader.ReadString('\n')
					if err != nil {
						return
					}
					count, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "*")))
					if err != nil || count < 1 {
						return
					}
					args := make([]string, count)
					for i := range args {
						line, err = reader.ReadString('\n')
						if err != nil {
							return
						}
						size, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "$")))
						if err != nil || size < 0 || size > 2*1024*1024 {
							return
						}
						buf := make([]byte, size+2)
						if _, err = io.ReadFull(reader, buf); err != nil {
							return
						}
						args[i] = string(buf[:size])
					}
					cmd := strings.ToLower(args[0])
					var reply string
					switch {
					case cmd == "multi":
						inTx = true
						queued = nil
						reply = "+OK\r\n"
					case cmd == "exec":
						state.mu.Lock()
						var b strings.Builder
						fmt.Fprintf(&b, "*%d\r\n", len(queued))
						for _, q := range queued {
							b.WriteString(execCmd(q))
						}
						state.mu.Unlock()
						inTx = false
						queued = nil
						reply = b.String()
					case inTx:
						queued = append(queued, args)
						reply = "+QUEUED\r\n"
					default:
						state.mu.Lock()
						reply = execCmd(args)
						state.mu.Unlock()
					}
					// net.Pipe has no socket buffers. Let the client finish sending MULTI through EXEC.
					if _, err := writer.WriteString(reply); err != nil {
						return
					}
					if !inTx && writer.Flush() != nil {
						return
					}
				}
			}()
			return cConn, nil
		},
	})
	t.Cleanup(func() { _ = client.Close() })
	return client, state
}

func TestRC41BStreamResumeSixGates(t *testing.T) {
	t.Setenv(workbenchPilotConfigEnv, "")
	t.Setenv("ZTAPI_HEALTH_ENABLED", "false")
	t.Setenv("ZTAPI_HOSTED_SEARCH_ENABLED", "0")
	translate := common.TranslateMessage
	require.NoError(t, i18n.Init())
	t.Cleanup(func() { common.TranslateMessage = translate })
	initializeRouterRelayTestColumnNames(t)
	db := setupZTAPIAuthRouterTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.Channel{}, &model.Ability{}, &model.BalanceLedger{}, &model.BillingRefundPending{},
		&model.ZTAPIRequestSettlement{}, &model.ZTAPIRequestAttempt{}, &model.ZTAPISettlementFinalizationIntent{},
		&model.ZTAPIWorkbenchTask{}, &model.ZTAPIModelConfig{}, &model.ZTAPIModelPriceSource{},
		&model.ZTAPIModelPublicationSnapshot{}, &model.ZTAPIHealthState{},
	))
	require.NoError(t, model.MigrateZTAPISupplierRefund(db))
	require.NoError(t, model.MigrateZTAPIAttemptBilling(db))
	require.NoError(t, model.MigrateZTAPISettlementLogOutbox(db))
	require.NoError(t, model.MigrateLogDBZTAPISettlementLogs(db))
	require.NoError(t, model.MigrateZTAPIFinanceAlerts(db))

	oldRate, oldBatch, oldQuota := setting.ModelRequestRateLimitEnabled, common.BatchUpdateEnabled, common.QuotaPerUnit
	setting.ModelRequestRateLimitEnabled, common.BatchUpdateEnabled, common.QuotaPerUnit = false, false, 500000
	t.Cleanup(func() {
		setting.ModelRequestRateLimitEnabled, common.BatchUpdateEnabled, common.QuotaPerUnit = oldRate, oldBatch, oldQuota
		model.InvalidateZTAPIAliasCache()
	})
	ratio_setting.InitRatioSettings()
	service.InitTokenEncoders()

	rdb, respState := newTestStreamResumeRedisClient(t)
	redisStore := service.NewRedisWorkbenchStreamStore(rdb)
	restoreStore := service.SetWorkbenchStreamStoreForTest(redisStore)
	t.Cleanup(restoreStore)
	restoreHB := service.SetWorkbenchSubscribeHeartbeatForTest(40 * time.Millisecond)
	t.Cleanup(restoreHB)

	const sourceModel = "gpt-5.5"
	const publicModel = "zt-gpt-5.5"
	const channelID = 47

	var upstreamHits atomic.Int32
	var upstreamMu sync.Mutex
	var upstreamMode string
	firstDeltaFlushed := make(chan struct{})
	releaseFinish := make(chan struct{})
	upstreamCancelled := make(chan struct{})

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit := upstreamHits.Add(1)
		_, _ = io.ReadAll(r.Body)
		upstreamMu.Lock()
		mode := upstreamMode
		flushedCh := firstDeltaFlushed
		finishCh := releaseFinish
		cancelCh := upstreamCancelled
		upstreamMu.Unlock()

		if mode == "reject-before-sse" {
			w.WriteHeader(520)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if mode == "pause-before-first-frame" {
			w.(http.Flusher).Flush()
			select {
			case <-finishCh:
			case <-r.Context().Done():
				return
			}
		}
		id := fmt.Sprintf("resp_rc41b_%d", hit)
		_, _ = fmt.Fprintf(w, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":%q,\"model\":%q,\"status\":\"in_progress\"}}\n\n", id, sourceModel)
		_, _ = io.WriteString(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"part-A \"}\n\n")
		w.(http.Flusher).Flush()

		switch mode {
		case "pause-then-complete":
			select {
			case <-flushedCh:
			default:
				close(flushedCh)
			}
			select {
			case <-finishCh:
			case <-r.Context().Done():
				return
			}
			_, _ = io.WriteString(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"part-B\"}\n\n")
			w.(http.Flusher).Flush()
			_, _ = fmt.Fprintf(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":%q,\"model\":%q,\"status\":\"completed\",\"output\":[{\"type\":\"function_call\",\"id\":\"fc_1\",\"call_id\":\"call_rc41b_1\",\"name\":\"stage_edit\",\"arguments\":\"{}\",\"status\":\"completed\"}],\"usage\":{\"input_tokens\":20,\"output_tokens\":5,\"total_tokens\":25}}}\n\n", id, sourceModel)
			w.(http.Flusher).Flush()
		case "wait-for-cancel":
			select {
			case <-flushedCh:
			default:
				close(flushedCh)
			}
			<-r.Context().Done()
			select {
			case <-cancelCh:
			default:
				close(cancelCh)
			}
			return
		default:
			_, _ = fmt.Fprintf(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":%q,\"model\":%q,\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":12,\"output_tokens\":3,\"total_tokens\":15}}}\n\n", id, sourceModel)
			w.(http.Flusher).Flush()
		}
	}))
	t.Cleanup(upstream.Close)

	if service.GetHttpClient() == nil {
		service.InitHttpClient()
	}
	httpClient := service.GetHttpClient()
	oldTransport := httpClient.Transport
	var blocked atomic.Int32
	transport := &http.Transport{Proxy: nil}
	httpClient.Transport = partialImageLoopbackTransport{url: upstream.URL, base: transport, blocked: &blocked}
	t.Cleanup(func() {
		httpClient.Transport = oldTransport
		transport.CloseIdleConnections()
	})

	pw, err := service.HashZTAPIPassword("synthetic-password")
	require.NoError(t, err)
	userA := model.User{Username: "rc41b-user-a", AffCode: "rc41b-a", Password: pw, Status: common.UserStatusEnabled, Role: common.RoleCommonUser, Group: "default", Quota: 2000000}
	userB := model.User{Username: "rc41b-user-b", AffCode: "rc41b-b", Password: pw, Status: common.UserStatusEnabled, Role: common.RoleCommonUser, Group: "default", Quota: 2000000}
	require.NoError(t, db.Create(&userA).Error)
	require.NoError(t, db.Create(&userB).Error)

	issueWorkbenchKey := func(uid int) (string, model.Token) {
		secret, hash, prefix, gErr := common.GenerateZTAPIWorkbenchKey()
		require.NoError(t, gErr)
		tok := model.Token{
			UserId: uid, Name: "workbench-r37-" + uuid.NewString(), KeyHash: hash, KeyPrefix: prefix,
			Status: common.TokenStatusEnabled, RemainQuota: 500000, Group: "",
			ExpiredTime: time.Now().Add(15 * time.Minute).Unix(), ModelLimitsEnabled: true,
			ModelLimits: publicModel, WorkbenchOnly: true,
		}
		require.NoError(t, db.Create(&tok).Error)
		return secret, tok
	}
	secretA, tokenA := issueWorkbenchKey(userA.Id)
	secretB, _ := issueWorkbenchKey(userB.Id)

	baseURL := upstream.URL
	channel := model.Channel{
		Id: channelID, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled,
		Name: "rc41b-loopback", Key: "synthetic-not-a-provider-key", BaseURL: &baseURL,
		Models: sourceModel, Group: "default",
	}
	require.NoError(t, db.Create(&channel).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: sourceModel, ChannelId: channel.Id, Enabled: true, Weight: 1}).Error)
	seedWorkbenchRouterPublicTariff(t, db, channel.Id, sourceModel, publicModel, false)

	pub, err := model.GetZTAPIRuntimePublication(publicModel)
	require.NoError(t, err)

	buildPilotServer := func(t *testing.T, drainOnly bool) *httptest.Server {
		t.Helper()
		cfg := workbenchPilotConfig{
			WorkbenchAcceptanceConfig: WorkbenchAcceptanceConfig{
				TaskLimitQuota: 500000,
				UserIDs:        []int{userA.Id, userB.Id},
				Models: []WorkbenchAcceptanceModel{{
					Model: publicModel, Version: pub.Version, SnapshotID: pub.SnapshotID,
					ChannelID: channel.Id, UpstreamOrigin: baseURL,
					CredentialSHA256: common.HashZTAPIKey(channel.Key),
				}},
			},
			DispatchEnabled: !drainOnly,
			DrainOnly:       drainOnly,
		}
		cfgPath := filepath.Join(t.TempDir(), "pilot.json")
		rawCfg, mErr := common.Marshal(cfg)
		require.NoError(t, mErr)
		require.NoError(t, os.WriteFile(cfgPath, rawCfg, 0600))
		engine := gin.New()
		engine.Use(middleware.RequestId(), middleware.I18n(), middleware.BodyStorageCleanup())
		require.NoError(t, mountWorkbenchPilotFile(engine, cfgPath))
		srv := httptest.NewServer(engine)
		t.Cleanup(srv.Close)
		return srv
	}

	apiA := buildPilotServer(t, false)
	wireFor := func(prompt string) string {
		return fmt.Sprintf(`{"model":%q,"input":[{"role":"user","content":%q}],"stream":true,"store":false,"max_output_tokens":1024}`, publicModel, prompt)
	}
	doJSON := func(srv *httptest.Server, secret, path string, payload any, extraHeaders map[string]string) (int, http.Header, string) {
		t.Helper()
		var body []byte
		switch v := payload.(type) {
		case string:
			body = []byte(v)
		default:
			var jErr error
			body, jErr = json.Marshal(v)
			require.NoError(t, jErr)
		}
		req, rErr := http.NewRequest(http.MethodPost, srv.URL+path, strings.NewReader(string(body)))
		require.NoError(t, rErr)
		req.Header.Set("Content-Type", "application/json")
		if secret != "" {
			req.Header.Set("Authorization", "Bearer "+secret)
		}
		for k, v := range extraHeaders {
			req.Header.Set(k, v)
		}
		resp, dErr := srv.Client().Do(req)
		require.NoError(t, dErr)
		defer resp.Body.Close()
		out, readErr := io.ReadAll(resp.Body)
		require.NoError(t, readErr)
		return resp.StatusCode, resp.Header, string(out)
	}

	// Gate 1: Reserve succeeded, response lost -> exact retry deduplicates with zero double hold.
	t.Run("gate1_reserve_retry_deduplicates_without_double_hold", func(t *testing.T) {
		task := uuid.NewString()
		reqID := uuid.NewString()
		wire := wireFor("gate1-prompt")
		reserveBody := map[string]any{
			"task": task, "request": reqID, "model": publicModel,
			"legs": []map[string]string{{"stage": "main", "wire": wire}},
		}
		code1, _, raw1 := doJSON(apiA, secretA, "/__workbench_budget/reserve", reserveBody, nil)
		require.Equal(t, http.StatusOK, code1, raw1)
		code2, _, raw2 := doJSON(apiA, secretA, "/__workbench_budget/reserve", reserveBody, nil)
		require.Equal(t, http.StatusOK, code2, raw2)
		require.JSONEq(t, raw1, raw2)

		var parsed struct{ Holds []struct{ ID string } }
		require.NoError(t, json.Unmarshal([]byte(raw1), &parsed))
		require.Len(t, parsed.Holds, 1)
		hold := parsed.Holds[0].ID

		var entries []model.BalanceLedger
		require.NoError(t, db.Where("request_id = ?", hold).Find(&entries).Error)
		require.Len(t, entries, 1, "must record strictly one reservation ledger entry")

		codeRel, _, _ := doJSON(apiA, secretA, "/__workbench_budget/release", map[string]string{"task": task, "hold": hold}, nil)
		require.Equal(t, http.StatusOK, codeRel)
	})

	// Gate 2: Process crash immediately after writing dispatched -> never re-dispatches or releases.
	t.Run("gate2_crash_after_dispatched_never_redispatches", func(t *testing.T) {
		beforeHits := upstreamHits.Load()
		task := uuid.NewString()
		wire := wireFor("gate2-crash-after-dispatched")
		code, _, raw := doJSON(apiA, secretA, "/__workbench_budget/reserve", map[string]any{
			"task": task, "request": uuid.NewString(), "model": publicModel,
			"legs": []map[string]string{{"stage": "main", "wire": wire}},
		}, nil)
		require.Equal(t, http.StatusOK, code, raw)
		var parsed struct{ Holds []struct{ ID string } }
		require.NoError(t, json.Unmarshal([]byte(raw), &parsed))
		hold := parsed.Holds[0].ID

		// Simulate crash right after writing attempt + dispatched=true in MySQL, with empty Redis store.
		_, err := model.ClaimZTAPIWorkbenchNativeAttempt(task, userA.Id, tokenA.Id, hold, channel.Id, common.HashZTAPIKey(channel.Key), "/v1/responses")
		require.NoError(t, err)

		subCode, subHdr, subBody := doJSON(apiA, secretA, "/__workbench_budget/responses/subscribe", map[string]any{
			"task": task, "hold": hold, "after_seq": 0,
		}, nil)
		require.Equal(t, http.StatusGone, subCode, subBody)
		require.Equal(t, "true", subHdr.Get("X-ZTAPI-Workbench-Dispatched"))
		require.Equal(t, "expired", subHdr.Get("X-ZTAPI-Workbench-Frames"))
		require.Equal(t, model.ZTAPISettlementReserved, subHdr.Get("X-ZTAPI-Workbench-Settlement"))

		// Attempting to re-POST /responses or /release must fail-closed with 409 and zero upstream hit.
		dispCode, _, _ := doJSON(apiA, secretA, "/__workbench_budget/responses", wire, map[string]string{
			"X-ZTAPI-Task": task, "X-ZTAPI-Hold": hold, "X-ZTAPI-Workbench-Stream": "resumable-v1",
		})
		require.Equal(t, http.StatusConflict, dispCode)
		relCode, _, _ := doJSON(apiA, secretA, "/__workbench_budget/release", map[string]string{"task": task, "hold": hold}, nil)
		require.Equal(t, http.StatusConflict, relCode)
		require.Equal(t, beforeHits, upstreamHits.Load(), "must never invoke upstream a second time")
	})

	t.Run("original_heartbeat_before_first_event_and_replays_only_model_frames", func(t *testing.T) {
		upstreamMu.Lock()
		upstreamMode = "pause-before-first-frame"
		releaseFinish = make(chan struct{})
		finish := releaseFinish
		upstreamMu.Unlock()
		t.Cleanup(func() {
			upstreamMu.Lock()
			upstreamMode = ""
			upstreamMu.Unlock()
		})
		task := uuid.NewString()
		wire := wireFor("idle-before-first-event")
		code, _, raw := doJSON(apiA, secretA, "/__workbench_budget/reserve", map[string]any{
			"task": task, "request": uuid.NewString(), "model": publicModel,
			"legs": []map[string]string{{"stage": "main", "wire": wire}},
		}, nil)
		require.Equal(t, http.StatusOK, code, raw)
		var parsed struct{ Holds []struct{ ID string } }
		require.NoError(t, json.Unmarshal([]byte(raw), &parsed))
		hold := parsed.Holds[0].ID
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, apiA.URL+"/__workbench_budget/responses", strings.NewReader(wire))
		require.NoError(t, err)
		req.Header.Set("Authorization", "Bearer "+secretA)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-ZTAPI-Task", task)
		req.Header.Set("X-ZTAPI-Hold", hold)
		req.Header.Set("X-ZTAPI-Workbench-Stream", "resumable-v1")
		before := upstreamHits.Load()
		resp, err := apiA.Client().Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		require.Equal(t, "no", resp.Header.Get("X-Accel-Buffering"))
		buf := bufio.NewReader(resp.Body)
		for range 4 {
			line, err := buf.ReadString('\n')
			require.NoError(t, err)
			require.Equal(t, ": heartbeat\n", line)
			line, err = buf.ReadString('\n')
			require.NoError(t, err)
			require.Equal(t, "\n", line)
		}
		beforeFinish, err := redisStore.ReadAfter(ctx, hold, 0)
		require.NoError(t, err)
		require.Empty(t, beforeFinish.Frames, "a heartbeat is not a replay or billing frame")
		close(finish)
		rest, err := io.ReadAll(buf)
		require.NoError(t, err)
		require.Contains(t, string(rest), "id: 1\nevent: response.created\n")
		require.Contains(t, string(rest), "id: 3\nevent: response.completed\n")
		after, err := redisStore.ReadAfter(ctx, hold, 0)
		require.NoError(t, err)
		require.Len(t, after.Frames, 3)
		require.True(t, after.Frames[2].Terminal)
		require.Equal(t, before+1, upstreamHits.Load())
		var row model.ZTAPIRequestSettlement
		require.NoError(t, db.Where("operation_id = ?", hold).Take(&row).Error)
		require.Equal(t, model.ZTAPISettlementSettled, row.Status)
	})

	t.Run("supplier_http_error_is_not_committed_as_heartbeat_stream", func(t *testing.T) {
		upstreamMu.Lock()
		upstreamMode = "reject-before-sse"
		upstreamMu.Unlock()
		defer func() { upstreamMu.Lock(); upstreamMode = ""; upstreamMu.Unlock() }()
		task := uuid.NewString()
		wire := wireFor("supplier-http-520")
		code, _, raw := doJSON(apiA, secretA, "/__workbench_budget/reserve", map[string]any{
			"task": task, "request": uuid.NewString(), "model": publicModel,
			"legs": []map[string]string{{"stage": "main", "wire": wire}},
		}, nil)
		require.Equal(t, http.StatusOK, code, raw)
		var parsed struct{ Holds []struct{ ID string } }
		require.NoError(t, json.Unmarshal([]byte(raw), &parsed))
		hold := parsed.Holds[0].ID
		code, hdr, raw := doJSON(apiA, secretA, "/__workbench_budget/responses", wire, map[string]string{
			"X-ZTAPI-Task": task, "X-ZTAPI-Hold": hold, "X-ZTAPI-Workbench-Stream": "resumable-v1",
		})
		require.GreaterOrEqual(t, code, 400, raw)
		require.Empty(t, hdr.Get("X-ZTAPI-Workbench-Stream"))
		require.NotContains(t, raw, ": heartbeat")
	})

	// Gate 3 & Gate 6: Mid-stream client disconnect + MySQL settles + terminal frame caught up via read-only /subscribe with heartbeat & cross-user isolation.
	var settledHoldForEviction, settledTaskForEviction string
	t.Run("gate3_and_gate6_disconnect_catchup_terminal_after_settlement_and_isolation", func(t *testing.T) {
		beforeHits := upstreamHits.Load()
		upstreamMu.Lock()
		upstreamMode = "pause-then-complete"
		firstDeltaFlushed = make(chan struct{})
		releaseFinish = make(chan struct{})
		flushedCh := firstDeltaFlushed
		finishCh := releaseFinish
		upstreamMu.Unlock()
		t.Cleanup(func() {
			upstreamMu.Lock()
			upstreamMode = ""
			upstreamMu.Unlock()
		})

		task := uuid.NewString()
		wire := wireFor("gate3-midstream-disconnect")
		code, _, raw := doJSON(apiA, secretA, "/__workbench_budget/reserve", map[string]any{
			"task": task, "request": uuid.NewString(), "model": publicModel,
			"legs": []map[string]string{{"stage": "main", "wire": wire}},
		}, nil)
		require.Equal(t, http.StatusOK, code, raw)
		var parsed struct{ Holds []struct{ ID string } }
		require.NoError(t, json.Unmarshal([]byte(raw), &parsed))
		hold := parsed.Holds[0].ID
		settledHoldForEviction, settledTaskForEviction = hold, task

		postCtx, cancelPost := context.WithCancel(context.Background())
		defer cancelPost()
		postReq, err := http.NewRequestWithContext(postCtx, http.MethodPost, apiA.URL+"/__workbench_budget/responses", strings.NewReader(wire))
		require.NoError(t, err)
		postReq.Header.Set("Content-Type", "application/json")
		postReq.Header.Set("Authorization", "Bearer "+secretA)
		postReq.Header.Set("X-ZTAPI-Task", task)
		postReq.Header.Set("X-ZTAPI-Hold", hold)
		postReq.Header.Set("X-ZTAPI-Workbench-Stream", "resumable-v1")

		postDone := make(chan struct{})
		go func() {
			defer close(postDone)
			resp, dErr := apiA.Client().Do(postReq)
			if dErr != nil {
				return
			}
			defer resp.Body.Close()
			buf := make([]byte, 256)
			for {
				n, rErr := resp.Body.Read(buf)
				if n > 0 && strings.Contains(string(buf[:n]), "part-A") {
					// Sever client TCP connection mid-stream while upstream is still paused!
					cancelPost()
					return
				}
				if rErr != nil {
					return
				}
			}
		}()

		select {
		case <-flushedCh:
		case <-time.After(5 * time.Second):
			t.Fatal("upstream did not flush initial frames")
		}
		<-postDone

		// Cross-user subscribe & cancel must be rejected (zero cross-user stream hijack).
		crossCode, _, _ := doJSON(apiA, secretB, "/__workbench_budget/responses/subscribe", map[string]any{
			"task": task, "hold": hold, "after_seq": 0,
		}, nil)
		require.Equal(t, http.StatusNotFound, crossCode)
		crossCancel, _, _ := doJSON(apiA, secretB, "/__workbench_budget/responses/cancel", map[string]any{
			"task": task, "hold": hold,
		}, nil)
		require.Equal(t, http.StatusNotFound, crossCancel)

		// Release upstream completion 120ms after subscriber connects so subscriber observes at least one heartbeat.
		go func() {
			time.Sleep(120 * time.Millisecond)
			close(finishCh)
		}()

		subCode, subHdr, subStream := doJSON(apiA, secretA, "/__workbench_budget/responses/subscribe", map[string]any{
			"task": task, "hold": hold, "after_seq": 2,
		}, nil)
		require.Equal(t, http.StatusOK, subCode, subStream)
		require.Equal(t, "no", subHdr.Get("X-Accel-Buffering"))
		require.Equal(t, hold, subHdr.Get("X-ZTAPI-Budget-Hold"))
		require.Equal(t, "resumable-v1", subHdr.Get("X-ZTAPI-Workbench-Stream"))
		require.Contains(t, subStream, ": heartbeat\n\n", "subscriber must emit keepalive heartbeats during upstream silence")
		require.NotContains(t, subStream, "id: 1\n", "frames <= after_seq must not replay")
		require.NotContains(t, subStream, "id: 2\n", "frames <= after_seq must not replay")
		require.Contains(t, subStream, "id: 3\nevent: response.output_text.delta\n")
		require.Contains(t, subStream, "part-B")
		require.Contains(t, subStream, "id: 4\nevent: response.completed\n")
		require.Contains(t, subStream, `"call_id":"call_rc41b_1"`)

		// Verify authoritative single dispatch & single settlement in MySQL.
		require.Equal(t, beforeHits+1, upstreamHits.Load())
		var row model.ZTAPIRequestSettlement
		require.NoError(t, db.Where("operation_id = ?", hold).Take(&row).Error)
		require.Equal(t, model.ZTAPISettlementSettled, row.Status)
		require.True(t, row.Dispatched)
		require.Equal(t, 1, row.FinalAttempt)
		require.Greater(t, row.ChargedQuota, int64(0))

		var ledger []model.BalanceLedger
		require.NoError(t, db.Where("request_id = ?", hold).Order("id").Find(&ledger).Error)
		require.Len(t, ledger, 2, "must have strictly 1 reservation and 1 settlement adjustment")
	})

	// Gate 4: Redis frames evicted after settlement -> falls back to MySQL settled status without re-dispatch.
	t.Run("gate4_redis_eviction_falls_back_to_mysql_settlement_without_redispatch", func(t *testing.T) {
		beforeHits := upstreamHits.Load()
		metaKey := "ztapi:wb:stream:v1:{" + settledHoldForEviction + "}:meta"
		framesKey := "ztapi:wb:stream:v1:{" + settledHoldForEviction + "}:frames"
		respState.deleteKey(framesKey)
		respState.deleteKey(metaKey)

		subCode, subHdr, subBody := doJSON(apiA, secretA, "/__workbench_budget/responses/subscribe", map[string]any{
			"task": settledTaskForEviction, "hold": settledHoldForEviction, "after_seq": 1,
		}, nil)
		require.Equal(t, http.StatusGone, subCode, subBody)
		require.Equal(t, model.ZTAPISettlementSettled, subHdr.Get("X-ZTAPI-Workbench-Settlement"))
		require.Equal(t, "true", subHdr.Get("X-ZTAPI-Workbench-Dispatched"))
		require.Equal(t, "expired", subHdr.Get("X-ZTAPI-Workbench-Frames"))
		require.Contains(t, subBody, `"status":"settled"`)
		require.Contains(t, subBody, `"frames_expired":true`)
		require.Equal(t, beforeHits, upstreamHits.Load())
	})

	// Gate 5: Blue-green dual-container switch/rollback, DrainOnly drain behavior, and explicit /cancel stopping detached upstream.
	t.Run("gate5_blue_green_rollback_drain_only_and_explicit_cancel", func(t *testing.T) {
		// 1) Manifest advertises stream_resume on RC41-B container, and omits it when rolled back via env switch.
		resp1, err := apiA.Client().Get(apiA.URL + "/.well-known/ztapi-workbench")
		require.NoError(t, err)
		raw1, _ := io.ReadAll(resp1.Body)
		_ = resp1.Body.Close()
		require.Contains(t, string(raw1), `"stream":"provisional-v1"`)
		require.Contains(t, string(raw1), `"stream_resume":"readonly-v1"`)

		t.Setenv("ZTAPI_WORKBENCH_DISABLE_STREAM_RESUME", "true")
		apiRollback := buildPilotServer(t, false)
		resp2, err := apiRollback.Client().Get(apiRollback.URL + "/.well-known/ztapi-workbench")
		require.NoError(t, err)
		raw2, _ := io.ReadAll(resp2.Body)
		_ = resp2.Body.Close()
		require.Contains(t, string(raw2), `"stream":"provisional-v1"`)
		require.NotContains(t, string(raw2), `"stream_resume"`)
		t.Setenv("ZTAPI_WORKBENCH_DISABLE_STREAM_RESUME", "")

		// Legacy provisional-v1 request still works seamlessly on RC41-B container.
		taskLegacy := uuid.NewString()
		wireLegacy := wireFor("gate5-legacy-provisional")
		code, _, raw := doJSON(apiA, secretA, "/__workbench_budget/reserve", map[string]any{
			"task": taskLegacy, "request": uuid.NewString(), "model": publicModel,
			"legs": []map[string]string{{"stage": "main", "wire": wireLegacy}},
		}, nil)
		require.Equal(t, http.StatusOK, code, raw)
		var parsedLegacy struct{ Holds []struct{ ID string } }
		require.NoError(t, json.Unmarshal([]byte(raw), &parsedLegacy))
		legacyHold := parsedLegacy.Holds[0].ID

		lCode, lHdr, lStream := doJSON(apiA, secretA, "/__workbench_budget/responses", wireLegacy, map[string]string{
			"X-ZTAPI-Task": taskLegacy, "X-ZTAPI-Hold": legacyHold, "X-ZTAPI-Workbench-Stream": "provisional-v1",
		})
		require.Equal(t, http.StatusOK, lCode)
		require.Equal(t, "provisional-v1", lHdr.Get("X-ZTAPI-Workbench-Stream"))
		require.Contains(t, lStream, "event: response.completed\n")

		// 2) DrainOnly container rejects new /reserve and /responses with 503, while allowing /subscribe & /cancel to drain!
		apiDrain := buildPilotServer(t, true)
		drainResCode, _, _ := doJSON(apiDrain, secretA, "/__workbench_budget/reserve", map[string]any{"task": taskLegacy}, nil)
		require.Equal(t, http.StatusServiceUnavailable, drainResCode)
		drainDispCode, _, _ := doJSON(apiDrain, secretA, "/__workbench_budget/responses", wireLegacy, nil)
		require.Equal(t, http.StatusServiceUnavailable, drainDispCode)

		// 3) Explicit /cancel across containers (sent to apiDrain while running on apiA!) terminates detached upstream prompt execution!
		upstreamMu.Lock()
		upstreamMode = "wait-for-cancel"
		firstDeltaFlushed = make(chan struct{})
		upstreamCancelled = make(chan struct{})
		flushedCh := firstDeltaFlushed
		cancelCh := upstreamCancelled
		upstreamMu.Unlock()
		t.Cleanup(func() {
			upstreamMu.Lock()
			upstreamMode = ""
			upstreamMu.Unlock()
		})

		taskCancel := uuid.NewString()
		wireCancel := wireFor("gate5-explicit-cancel")
		cCode, _, cRaw := doJSON(apiA, secretA, "/__workbench_budget/reserve", map[string]any{
			"task": taskCancel, "request": uuid.NewString(), "model": publicModel,
			"legs": []map[string]string{{"stage": "main", "wire": wireCancel}},
		}, nil)
		require.Equal(t, http.StatusOK, cCode, cRaw)
		var parsedCancel struct{ Holds []struct{ ID string } }
		require.NoError(t, json.Unmarshal([]byte(cRaw), &parsedCancel))
		cancelHold := parsedCancel.Holds[0].ID

		postCtx, cancelPost := context.WithCancel(context.Background())
		defer cancelPost()
		reqCancelRun, err := http.NewRequestWithContext(postCtx, http.MethodPost, apiA.URL+"/__workbench_budget/responses", strings.NewReader(wireCancel))
		require.NoError(t, err)
		reqCancelRun.Header.Set("Content-Type", "application/json")
		reqCancelRun.Header.Set("Authorization", "Bearer "+secretA)
		reqCancelRun.Header.Set("X-ZTAPI-Task", taskCancel)
		reqCancelRun.Header.Set("X-ZTAPI-Hold", cancelHold)
		reqCancelRun.Header.Set("X-ZTAPI-Workbench-Stream", "resumable-v1")

		runExited := make(chan struct{})
		go func() {
			defer close(runExited)
			resp, dErr := apiA.Client().Do(reqCancelRun)
			if dErr == nil {
				_, _ = io.ReadAll(resp.Body)
				_ = resp.Body.Close()
			}
		}()

		select {
		case <-flushedCh:
		case <-time.After(5 * time.Second):
			t.Fatal("upstream did not enter wait-for-cancel")
		}
		// Disconnect client POST first to prove upstream stays detached until explicit /cancel arrives!
		cancelPost()
		select {
		case <-cancelCh:
			t.Fatal("detached upstream must not cancel merely from downstream TCP disconnect")
		case <-time.After(80 * time.Millisecond):
		}

		// Now call explicit /cancel on the draining peer container (cross-instance cancel via Redis store!).
		stopCode, _, stopBody := doJSON(apiDrain, secretA, "/__workbench_budget/responses/cancel", map[string]string{
			"task": taskCancel, "hold": cancelHold,
		}, nil)
		require.Equal(t, http.StatusOK, stopCode, stopBody)
		require.Contains(t, stopBody, `"cancelled":true`)

		select {
		case <-cancelCh:
		case <-time.After(3 * time.Second):
			t.Fatal("explicit /cancel did not abort detached upstream request")
		}
		select {
		case <-runExited:
		case <-time.After(3 * time.Second):
			t.Fatal("relay handler did not exit after cancel")
		}
	})
}
