package router

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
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
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// Check the configured supplier identity before forwarding to a local fixture.
type workbenchPinnedLoopback struct {
	target *url.URL
	local  partialImageLoopbackTransport
	origin string
	path   string
}

func (f workbenchPinnedLoopback) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Method != http.MethodPost || req.URL.String() != f.origin+f.path {
		f.local.blocked.Add(1)
		return nil, errors.New("unexpected workbench loopback test destination")
	}
	copyReq := req.Clone(req.Context())
	copyURL := *req.URL
	copyURL.Scheme, copyURL.Host = f.target.Scheme, f.target.Host
	copyReq.URL, copyReq.Host = &copyURL, f.target.Host
	resp, err := f.local.RoundTrip(copyReq)
	if resp != nil {
		// Preserve the virtual supplier identity while all HTTP stays on loopback.
		resp.Request = req
	}
	return resp, err
}

func TestZTAPIWorkbenchNativeRelayLoopback(t *testing.T) {
	t.Run("native", func(t *testing.T) { testZTAPIWorkbenchRelayLoopback(t, "gpt-5.5", "/v1/responses", "") })
	t.Run("claude", func(t *testing.T) {
		testZTAPIWorkbenchRelayLoopback(t, "claude-sonnet-5", "/v1/chat/completions", "")
	})
	t.Run("acceptance-native", func(t *testing.T) { testZTAPIWorkbenchRelayLoopback(t, "gpt-5.5", "/v1/responses", "acceptance") })
	t.Run("acceptance-yunxin-hub", func(t *testing.T) {
		testZTAPIWorkbenchRelayLoopback(t, "gpt-6.1-sol", "/hub/v1/responses", "acceptance")
	})
	t.Run("acceptance-claude", func(t *testing.T) {
		testZTAPIWorkbenchRelayLoopback(t, "claude-sonnet-5", "/v1/chat/completions", "acceptance")
	})
	t.Run("acceptance-xcloud-glm53", func(t *testing.T) {
		testZTAPIWorkbenchRelayLoopback(t, "glm-5.3", "/v1/responses", "acceptance")
	})
	t.Run("first-party-native", func(t *testing.T) {
		testZTAPIWorkbenchRelayLoopback(t, "gpt-5.5", "/v1/responses", "first-party")
	})
	t.Run("first-party-claude", func(t *testing.T) {
		testZTAPIWorkbenchRelayLoopback(t, "claude-sonnet-5", "/v1/chat/completions", "first-party")
	})
	t.Run("first-party-xcloud-fable-receipt", func(t *testing.T) {
		testZTAPIWorkbenchRelayLoopback(t, "claude-fable-5", "/v1/chat/completions", "first-party-xcloud-receipt")
	})
}

func TestZTAPIWorkbenchMessagesPilotLoopback(t *testing.T) {
	t.Run("native", func(t *testing.T) {
		testZTAPIWorkbenchRelayLoopback(t, "claude-sonnet-5", "/v1/messages", "pilot-messages")
	})
	t.Run("chat-conversion", func(t *testing.T) {
		testZTAPIWorkbenchRelayLoopback(t, "claude-sonnet-5", "/v1/chat/completions", "pilot-messages-chat")
	})
	t.Run("chat-conversion-pinned-hub", func(t *testing.T) {
		testZTAPIWorkbenchRelayLoopback(t, "claude-opus-5-5", "/hub/v1/chat/completions", "pilot-messages-chat")
	})
}

func TestZTAPIWorkbenchKimiResponsesWalletLoopback(t *testing.T) {
	t.Setenv(workbenchPilotConfigEnv, "")
	testZTAPIWorkbenchRelayLoopback(t, "kimi-k2.7-code", "/hub/v1/chat/completions", "joint-kimi-text")
}

func TestZTAPIWorkbenchRouteUnavailableReleasesAdoptedHold(t *testing.T) {
	t.Setenv(workbenchPilotConfigEnv, "")
	for _, mode := range []string{"route-unavailable:acceptance", "provisional:route-unavailable:acceptance"} {
		t.Run(mode, func(t *testing.T) {
			testZTAPIWorkbenchRelayLoopback(t, "gpt-6.1-sol", "/hub/v1/responses", mode)
		})
	}
}

func TestZTAPIWorkbenchRC35DeepSeekProjectLoopback(t *testing.T) {
	t.Setenv(workbenchPilotConfigEnv, "")
	for _, mode := range []string{"joint-deepseek-text", "joint-deepseek-wallet"} {
		t.Run(mode, func(t *testing.T) {
			testZTAPIWorkbenchRelayLoopback(t, model.ZTAPIWorkbenchDeepSeekSource, model.ZTAPIWorkbenchHubResponsesPath, mode)
		})
	}
}

func TestZTAPIWorkbenchRC35DeepSeekUpstream4xx(t *testing.T) {
	t.Setenv(workbenchPilotConfigEnv, "")
	testZTAPIWorkbenchRelayLoopback(t, model.ZTAPIWorkbenchDeepSeekSource, model.ZTAPIWorkbenchHubResponsesPath, "joint-deepseek-4xx")
}

func TestZTAPIWorkbenchRC36DeepSeekReasoningContinuation(t *testing.T) {
	t.Setenv(workbenchPilotConfigEnv, "")
	testZTAPIWorkbenchRelayLoopback(t, model.ZTAPIWorkbenchDeepSeekSource, model.ZTAPIWorkbenchHubResponsesPath, "joint-deepseek-reasoning")
}

func TestZTAPIWorkbenchOpusBetaLoopback(t *testing.T) {
	for _, mode := range []string{"opus-beta", "opus-beta-all-active-users"} {
		t.Run(mode, func(t *testing.T) {
			testZTAPIWorkbenchRelayLoopback(t, "claude-opus-5-5", "/hub/v1/chat/completions", mode)
		})
	}
}

func TestZTAPIWorkbenchProvisionalStreamLoopback(t *testing.T) {
	for _, tc := range []struct{ name, source, path, mode string }{
		{"responses", "gpt-5.5", "/v1/responses", ""},
		{"messages-native", "claude-sonnet-5", "/v1/messages", "pilot-messages"},
		{"joint-sonnet-image-old-tariff", model.ZTAPIWorkbenchNativeSonnetSource, "/v1/messages", "joint-sonnet-image-old-tariff"},
		{"joint-sonnet-image-guarded", model.ZTAPIWorkbenchNativeSonnetSource, "/v1/messages", "joint-sonnet-image-guarded"},
		{"joint-gpt-image", "gpt-6.1-sol", "/hub/v1/responses", "joint-gpt-image"},
		{"joint-gpt-image-single", "gpt-6.1-sol", "/hub/v1/responses", "joint-gpt-image-single"},
		{"messages-mapped", "claude-opus-5-5", "/hub/v1/chat/completions", "opus-beta-all-active-users"},
		{"responses-stop", "gpt-5.5", "/v1/responses", "stop:"},
	} {
		t.Run(tc.name, func(t *testing.T) { testZTAPIWorkbenchRelayLoopback(t, tc.source, tc.path, "provisional:"+tc.mode) })
	}
}

func TestZTAPIWorkbenchOfficialClaudeWithChatConversion(t *testing.T) {
	if os.Getenv("ZTAPI_WORKBENCH_CLAUDE_PROOF_SCRIPT") == "" {
		t.Skip("official Windows SDK fixture is not installed")
	}
	testZTAPIWorkbenchRelayLoopback(t, "claude-sonnet-5", "/v1/chat/completions", "pilot-messages-sdk")
}

func TestZTAPIRc10NativeTaskProof(t *testing.T) {
	for _, tc := range []struct{ source, path string }{
		{"claude-sonnet-5", "/v1/chat/completions"},
		{"claude-fable-5", "/v1/chat/completions"},
		{"glm-5.3", "/v1/responses"},
	} {
		t.Run(tc.source, func(t *testing.T) {
			testZTAPIWorkbenchRelayLoopback(t, tc.source, tc.path, "rc10-proof")
		})
	}
}

func TestZTAPIRc10FirstPartyNativeTaskProof(t *testing.T) {
	for _, tc := range []struct{ source, path string }{
		{"claude-sonnet-5", "/v1/chat/completions"},
		{"claude-fable-5", "/v1/chat/completions"},
		{"glm-5.3", "/v1/responses"},
	} {
		t.Run(tc.source, func(t *testing.T) {
			if tc.source == "claude-fable-5" {
				for _, scenario := range []string{"short", "long"} {
					t.Run(scenario, func(t *testing.T) {
						testZTAPIWorkbenchRelayLoopback(t, tc.source, tc.path, "rc10-first-party-proof-"+scenario)
					})
				}
				return
			}
			testZTAPIWorkbenchRelayLoopback(t, tc.source, tc.path, "rc10-first-party-proof")
		})
	}
}

func TestZTAPIWorkbenchFablePilotHardCap(t *testing.T) {
	t.Run("wallet-config", verifyWorkbenchFablePilotUsesZTAPIWalletLimit)
	for _, mode := range []string{"pilot-count", "pilot-cash", "pilot-missing", "pilot-expired"} {
		t.Run(mode, func(t *testing.T) {
			testZTAPIWorkbenchRelayLoopback(t, "claude-fable-5", "/v1/chat/completions", mode)
		})
	}
}

func TestZTAPIWorkbenchHighWaterReservationAndSettlement(t *testing.T) {
	t.Run("funded-fable-reservation-over-one-unit", func(t *testing.T) {
		testZTAPIWorkbenchRelayLoopback(t, "claude-fable-5", "/v1/chat/completions", "wide-acceptance")
	})
}

func useWorkbenchRedisFixture(t *testing.T) {
	t.Helper()
	raw := os.Getenv("ZTAPI_REDIS_TEST_URL")
	if raw == "" {
		if os.Getenv("ZTAPI_REQUIRE_REDIS_INTEGRATION") == "true" {
			t.Fatal("a dedicated Redis integration service is required")
		}
		t.Skip("dedicated Redis integration service not configured")
	}
	opts, err := redis.ParseURL(raw)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(opts.Addr, "127.0.0.1:"))
	require.Equal(t, 13, opts.DB)
	require.NotEmpty(t, opts.Password)
	cache := redis.NewClient(opts)
	oldClient, oldEnabled := common.RDB, common.RedisEnabled
	t.Cleanup(func() {
		common.RDB, common.RedisEnabled = oldClient, oldEnabled
		require.NoError(t, cache.Close())
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	require.NoError(t, cache.Ping(ctx).Err())
	common.RDB, common.RedisEnabled = cache, true
}

func testZTAPIWorkbenchRelayLoopback(t *testing.T, source, upstreamPath, mode string) {
	resumeMode := ""
	if variant, rest, ok := strings.Cut(mode, ":"); ok && strings.HasPrefix(variant, "rc47-") {
		resumeMode, mode = strings.TrimPrefix(variant, "rc47-"), rest
		t.Setenv("ZTAPI_WORKBENCH_DISABLE_STREAM_RESUME", "")
	}
	wideTask := mode == "wide-acceptance"
	if wideTask {
		mode = "acceptance"
	}
	streamMode := resumeMode != "" || strings.HasPrefix(mode, "provisional:")
	mode = strings.TrimPrefix(mode, "provisional:")
	streamStop := streamMode && strings.HasPrefix(mode, "stop:")
	mode = strings.TrimPrefix(mode, "stop:")
	routeUnavailable := strings.HasPrefix(mode, "route-unavailable:")
	mode = strings.TrimPrefix(mode, "route-unavailable:")
	oldSonnetTariff := mode == "joint-sonnet-image-old-tariff"
	guardedSonnet := mode == "joint-sonnet-image-guarded"
	jointSonnet := oldSonnetTariff || guardedSonnet
	singleGPTProbe := mode == "joint-gpt-image-single"
	jointGPT := mode == "joint-gpt-image" || singleGPTProbe
	jointProbe := guardedSonnet || jointGPT
	jointVision := jointSonnet || jointGPT
	jointKimi := mode == "joint-kimi-text"
	deepSeekPilot := mode == "joint-deepseek-text"
	deepSeek4xx := mode == "joint-deepseek-4xx"
	deepSeekReasoning := mode == "joint-deepseek-reasoning"
	jointDeepSeek := deepSeekPilot || mode == "joint-deepseek-wallet" || deepSeek4xx || deepSeekReasoning
	jointExecution := jointVision || jointKimi || jointDeepSeek
	const deepSeekItems = `{"type":"reasoning", "id":"rs_first", "status":"completed", "summary":[], "encrypted_content":"opaque-fixture", "content":[{"type":"reasoning_text","text":"  first <&>\nline  "},{"type":"reasoning_text","text":"second"}]},
{"type":"function_call","id":"fc_a","call_id":"call_a","name":"stage_edit","arguments":"{}","status":"completed"},
{"type":"reasoning","id":"rs_next","summary":[{"type":"summary_text","text":"separate summary"}],"encrypted_content":null,"content":[{"type":"reasoning_text","text":"\u4e2d after pending call"}]},
{"type":"function_call","id":"fc_b","call_id":"call_b","name":"run_test","arguments":"{}","status":"completed"}`
	const deepSeekInput = `[{"role":"user","content":"synthetic native tool continuation"},` + deepSeekItems +
		`,{"type":"function_call_output","call_id":"call_a","output":"first result"},{"type":"function_call_output","call_id":"call_b","output":"second result"}]`
	const kimiHistory = `{"role":"user","content":"r36-tool-fixture"},{"type":"function_call","call_id":"call_r36_fixture","name":"read_fixture","arguments":"{}"},{"type":"function_call_output","call_id":"call_r36_fixture","output":"r36 local fixture contents"}`
	kimiWire := func(public string) string {
		return fmt.Sprintf(`{"model":%q,"input":[%s],"tools":[{"type":"function","name":"read_fixture","parameters":{"type":"object"}}],"stream":true,"store":false,"max_output_tokens":1024}`, public, kimiHistory)
	}
	const fixtureImage = "UklGRhoAAABXRUJQVlA4TA4AAAAvAUAAAAcQEf0PRET/Aw=="
	probeWire := func(modelID string, messages bool) string {
		if messages {
			return fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":[{"type":"text","text":"rc35-stream-fixture"},{"type":"image","source":{"type":"base64","media_type":"image/webp","data":%q}}]}],"stream":true,"max_tokens":64}`, modelID, fixtureImage)
		}
		return fmt.Sprintf(`{"model":%q,"input":[{"role":"user","content":[{"type":"input_text","text":"rc35-stream-fixture"},{"type":"input_image","image_url":%q,"detail":"low"}]}],"max_output_tokens":%d,"stream":true,"store":false}`, modelID, "data:image/webp;base64,"+fixtureImage, model.ZTAPIReasoningOutputFloor)
	}
	allowTerminal := make(chan struct{})
	upstreamEntered := make(chan struct{})
	upstreamStopped := make(chan struct{})
	var allowTerminalOnce sync.Once
	proceed := func() { allowTerminalOnce.Do(func() { close(allowTerminal) }) }
	sdkProof := mode == "pilot-messages-sdk"
	platformBeta := mode == "opus-beta-all-active-users"
	opusBeta := mode == "opus-beta" || platformBeta
	convertedMessages := mode == "pilot-messages-chat" || sdkProof || opusBeta
	messages := mode == "pilot-messages" || convertedMessages || jointSonnet
	firstPartyProof := strings.HasPrefix(mode, "rc10-first-party-proof")
	proofScenario := strings.TrimPrefix(mode, "rc10-first-party-proof-")
	if proofScenario == mode {
		proofScenario = ""
	}
	xcloudNativeProof := firstPartyProof && source == "claude-fable-5" && proofScenario == "long"
	firstPartyReceipt := mode == "first-party-xcloud-receipt"
	xcloudReceipt := xcloudNativeProof || firstPartyReceipt || wideTask
	supplierID := func(hit int32) string {
		if xcloudReceipt {
			return fmt.Sprintf("%027dAaB9CcDdE8Ff", hit)
		}
		return fmt.Sprintf("resp_r36_loopback_%d", hit)
	}
	deepSeekCompletion := func(hit int32) string {
		output := "[]"
		if hit == 1 {
			output = "[" + strings.ReplaceAll(deepSeekItems, "\n", "") + "]"
		}
		return fmt.Sprintf(`{"type":"response.completed","response":{"id":%q,"model":%q,"status":"completed","output":%s,"usage":{"input_tokens":12,"output_tokens":3,"total_tokens":15}}}`,
			supplierID(hit), model.ZTAPIWorkbenchDeepSeekSource, output)
	}
	rc10Proof := firstPartyProof || mode == "rc10-proof"
	pilotMode := ""
	if strings.HasPrefix(mode, "pilot-") {
		pilotMode = mode
	}
	if firstPartyProof || pilotMode != "" || firstPartyReceipt || opusBeta || jointExecution {
		mode = "first-party"
	} else if rc10Proof {
		mode = "acceptance"
	}
	accountFlow := mode != ""
	t.Setenv("ZTAPI_HEALTH_ENABLED", "false")
	t.Setenv("ZTAPI_HOSTED_SEARCH_ENABLED", "0")
	translate := common.TranslateMessage
	require.NoError(t, i18n.Init())
	t.Cleanup(func() { common.TranslateMessage = translate })
	initializeRouterRelayTestColumnNames(t)
	db := setupZTAPIAuthRouterTestDB(t)
	if routeUnavailable {
		oldEnabled := common.RedisEnabled
		common.RedisEnabled = false
		t.Cleanup(func() { common.RedisEnabled = oldEnabled })
	} else if source == "gpt-6.1-sol" {
		useWorkbenchRedisFixture(t)
	}
	oldRate, oldBatch, oldQuota := setting.ModelRequestRateLimitEnabled, common.BatchUpdateEnabled, common.QuotaPerUnit
	setting.ModelRequestRateLimitEnabled, common.BatchUpdateEnabled, common.QuotaPerUnit = false, false, 500000
	t.Cleanup(func() {
		setting.ModelRequestRateLimitEnabled, common.BatchUpdateEnabled, common.QuotaPerUnit = oldRate, oldBatch, oldQuota
		model.InvalidateZTAPIAliasCache()
	})
	ratio_setting.InitRatioSettings()
	service.InitTokenEncoders()
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.BalanceLedger{}, &model.BillingRefundPending{},
		&model.ZTAPIRequestSettlement{}, &model.ZTAPIRequestAttempt{}, &model.ZTAPISettlementFinalizationIntent{}, &model.ZTAPIWorkbenchTask{},
		&model.ZTAPIModelConfig{}, &model.ZTAPIModelPriceSource{}, &model.ZTAPIModelPublicationSnapshot{}, &model.ZTAPIHealthState{}, &model.ZTAPIHealthEvent{}))
	require.NoError(t, model.MigrateZTAPISupplierRefund(db))
	require.NoError(t, model.MigrateZTAPIAttemptBilling(db))
	require.NoError(t, model.MigrateZTAPISettlementLogOutbox(db))
	require.NoError(t, model.MigrateLogDBZTAPISettlementLogs(db))
	require.NoError(t, model.MigrateZTAPIFinanceAlerts(db))
	public := "zt-" + source
	supplierModel, upstreamPrefix, channelID := source, "", 47
	if jointSonnet {
		public, channelID = model.ZTAPIWorkbenchNativeSonnetModel, model.ZTAPIWorkbenchNativeSonnetChannel
	}
	if upstreamPath == "/hub/v1/responses" {
		supplierModel, upstreamPrefix, channelID = "gpt-6.1-sol-hc", "/hub", 2
	}
	if jointDeepSeek {
		supplierModel = source
	}
	if jointKimi {
		upstreamPrefix, channelID = "/hub", 2
	} else if upstreamPath == "/hub/v1/chat/completions" {
		public, supplierModel, upstreamPrefix, channelID = "zt-claude-opus-5.5", "claude-opus-5-5-hc", "/hub", 2
	}
	if source == "glm-5.3" {
		channelID = 8
	}
	chat := strings.HasSuffix(upstreamPath, "/chat/completions")
	var hits, blocked atomic.Int32
	var proofChildren atomic.Int32
	proofChildOverlap := make(chan struct{})
	type outboundSize struct{ Bytes, MaxOutput int }
	var measured sync.Map
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit := hits.Add(1)
		b, err := io.ReadAll(r.Body)
		var request struct {
			Model          string
			MaxOutput      int `json:"max_output_tokens"`
			MaxTokens      int `json:"max_tokens"`
			MaxCompletions int `json:"max_completion_tokens"`
		}
		if err != nil || r.Method != "POST" || r.URL.Path != upstreamPath || json.Unmarshal(b, &request) != nil || request.Model != supplierModel {
			t.Errorf("unexpected loopback request: %s %s: %v", r.Method, r.URL.Path, err)
			w.WriteHeader(400)
			return
		}
		id := supplierID(hit)
		measured.Store(id, outboundSize{len(b), max(request.MaxOutput, request.MaxTokens, request.MaxCompletions)})
		w.Header().Set("Content-Type", "text/event-stream")
		if xcloudReceipt {
			w.Header().Set(common.RequestIdKey, id)
		} else {
			w.Header().Set("X-Request-ID", id)
		}
		if firstPartyReceipt {
			id = fmt.Sprintf("chatcmpl_fixture_%d", hit)
		}
		wire := string(b)
		if jointDeepSeek && (!strings.Contains(wire, `"name":"stage_edit"`) ||
			!strings.Contains(wire, `"name":"run_test"`) || hit == 2 && !strings.Contains(wire, `"type":"function_call_output"`)) {
			t.Error("DeepSeek supplier payload lost project tools or their results")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if deepSeek4xx && hit == 2 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"type":"invalid_request_error","code":"invalid_value","param":"input[3].call_id","message":"private fixture prompt and key","request_body":"private fixture payload"}}`)
			return
		}
		if deepSeekReasoning && hit == 2 {
			var outbound struct{ Input json.RawMessage }
			if err := common.Unmarshal(b, &outbound); err != nil || string(outbound.Input) != deepSeekInput {
				t.Error("native outbound input was changed or reordered")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
		}
		if jointProbe && (!strings.Contains(wire, fixtureImage) || guardedSonnet && r.Header.Get("x-api-key") != "synthetic-not-a-provider-key") {
			t.Error("image missing or unexpected native authorization")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if streamMode {
			if !strings.Contains(wire, "rc35-stream-fixture") || r.Header.Get("X-ZTAPI-Workbench-Stream") != "" ||
				r.Header.Get("X-ZTAPI-Workbench-Resume-Token") != "" {
				t.Error("unexpected supplier payload or forwarded internal transport header")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if resumeMode != "" && hit == 1 {
				close(upstreamEntered)
				defer close(upstreamStopped)
			}
			if resumeMode == "preheaders" {
				select {
				case <-allowTerminal:
				case <-r.Context().Done():
					return
				}
			}
			switch {
			case convertedMessages:
				for _, text := range []string{"fixture-part-one", "fixture-part-two", "fixture-part-three"} {
					_, _ = fmt.Fprintf(w, "data: {\"id\":%q,\"object\":\"chat.completion.chunk\",\"model\":%q,\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":%q}}]}\n\n", id, supplierModel, text)
				}
			case messages:
				_, _ = fmt.Fprintf(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"type\":\"message\",\"id\":%q,\"role\":\"assistant\",\"model\":%q,\"content\":[],\"usage\":{\"input_tokens\":12,\"output_tokens\":0}}}\n\n", id, supplierModel)
				_, _ = io.WriteString(w, "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\nevent: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"fixture-part-one\"}}\n\n")
			default:
				_, _ = fmt.Fprintf(w, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":%q,\"model\":%q,\"status\":\"in_progress\"}}\n\n", id, supplierModel)
				_, _ = io.WriteString(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"fixture-part-one\"}\n\n")
			}
			w.(http.Flusher).Flush()
			select {
			case <-allowTerminal:
			case <-r.Context().Done():
				return
			case <-time.After(8 * time.Second):
				t.Error("client did not receive provisional text before the supplier terminal")
				return
			}
			if resumeMode == "truncated" {
				return
			}
			switch {
			case convertedMessages:
				_, _ = fmt.Fprintf(w, "data: {\"id\":%q,\"object\":\"chat.completion.chunk\",\"model\":%q,\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":12,\"completion_tokens\":3,\"total_tokens\":15}}\n\ndata: [DONE]\n\n", id, supplierModel)
			case messages:
				_, _ = io.WriteString(w, "event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":3}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
			default:
				_, _ = fmt.Fprintf(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":%q,\"model\":%q,\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":12,\"output_tokens\":3,\"total_tokens\":15}}}\n\n", id, supplierModel)
			}
			return
		}
		if convertedMessages {
			var shape struct {
				Options struct {
					IncludeUsage bool `json:"include_usage"`
				} `json:"stream_options"`
				Tools []struct {
					Function struct{ Name string } `json:"function"`
				} `json:"tools"`
			}
			decodeErr := json.Unmarshal(b, &shape)
			var named bool
			for _, tool := range shape.Tools {
				named = named || tool.Function.Name == "mcp__ztapi_project__read_file"
			}
			child := sdkProof && (hit == 2 || hit == 3)
			if decodeErr != nil || !shape.Options.IncludeUsage || !strings.Contains(wire, `"cache_control":{"type":"ephemeral"}`) || (child && len(shape.Tools) != 0) || (!child && !named) || (!sdkProof && len(shape.Tools) != 1) {
				t.Error("converted request lost the local function or usage receipt")
				w.WriteHeader(400)
				return
			}
			frame := func(choices, usage string) {
				_, _ = fmt.Fprintf(w, "data: {\"id\":%q,\"object\":\"chat.completion.chunk\",\"model\":%q,\"choices\":%s%s}\n\n", id, source, choices, usage)
			}
			finish := "stop"
			if sdkProof {
				switch {
				case child:
					finding := "implementation verified"
					if strings.Contains(wire, "implementation branch") {
						if !strings.Contains(wire, "sealed implementation sample") || strings.Contains(wire, "sealed test sample") {
							t.Error("implementation branch received incorrect data")
						}
					} else {
						finding = "test verified"
						if !strings.Contains(wire, "test branch") || !strings.Contains(wire, "sealed test sample") || strings.Contains(wire, "sealed implementation sample") {
							t.Error("test branch received incorrect data")
						}
					}
					if proofChildren.Add(1) == 2 {
						close(proofChildOverlap)
					}
					select {
					case <-proofChildOverlap:
					case <-time.After(12 * time.Second):
						t.Error("child dispatches did not overlap at the supplier fixture")
						return
					}
					frame(fmt.Sprintf(`[{"index":0,"delta":{"role":"assistant","content":%q}}]`, finding), "")
				case hit == 1:
					arguments := `{"tasks":[{"question":"implementation branch","paths":["calc.mjs"]},{"question":"test branch","paths":["calc.test.mjs"]}]}`
					frame(fmt.Sprintf(`[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_qa_1","type":"function","function":{"name":"mcp__ztapi_project__investigate_in_parallel","arguments":%q}}]}}]`, arguments), "")
					finish = "tool_calls"
				case hit == 4:
					if !(strings.Contains(wire, `"role":"tool"`) && strings.Contains(wire, `"tool_call_id":"call_qa_1"`) &&
						strings.Contains(wire, "implementation verified") && strings.Contains(wire, "test verified")) {
						t.Error("main request lost parallel findings")
					}
					frame(`[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_qa_4","type":"function","function":{"name":"mcp__ztapi_project__read_file","arguments":"{\"path\":\"long.mjs\"}"}}]}}]`, "")
					finish = "tool_calls"
				case hit == 5:
					if !strings.Contains(wire, "CRITICAL: Respond with TEXT ONLY") || !strings.Contains(wire, "implementation verified") || !strings.Contains(wire, "test verified") {
						t.Error("native compaction did not receive the expected task history")
					}
					frame(`[{"index":0,"delta":{"role":"assistant","content":"<analysis>Keep two verified findings.</analysis>\n<summary>Fixture checkpoint: both parallel findings were verified.</summary>"}}]`, "")
				case hit == 6:
					if !strings.Contains(wire, "Fixture checkpoint: both parallel findings were verified.") || strings.Contains(wire, `"tool_call_id":"call_qa_1"`) {
						t.Error("task continuation did not replace the completed investigation with the summary")
					}
					frame(`[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_qa_6","type":"function","function":{"name":"mcp__ztapi_project__list_files","arguments":"{}"}}]}}]`, "")
					finish = "tool_calls"
				case hit == 7:
					if !strings.Contains(wire, "Fixture checkpoint: both parallel findings were verified.") || !strings.Contains(wire, `"tool_call_id":"call_qa_6"`) {
						t.Error("task continuation lost the summary or the result of a later tool")
					}
					frame(`[{"index":0,"delta":{"role":"assistant","content":"both findings received"}}]`, "")
				default:
					t.Error("unexpected engine dispatch")
					return
				}
			} else if strings.Contains(wire, "request local tool") {
				frame(`[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_qa_1","type":"function","function":{"name":"mcp__ztapi_project__read_file","arguments":"{\"path\":\"calc.mjs\"}"}}]}}]`, "")
				finish = "tool_calls"
			} else {
				if strings.Contains(wire, "result fixture") && !(strings.Contains(wire, `"role":"tool"`) && strings.Contains(wire, `"tool_call_id":"call_qa_1"`)) {
					t.Error("converted request lost tool history")
				}
				frame(`[{"index":0,"delta":{"role":"assistant","content":"result received"}}]`, "")
			}
			frame(fmt.Sprintf(`[{"index":0,"delta":{},"finish_reason":%q}]`, finish), "")
			if !strings.Contains(wire, "missing-usage") {
				frame(`[]`, `,"usage":{"prompt_tokens":12,"completion_tokens":3,"total_tokens":15}`)
			}
			if strings.Contains(wire, "bad-done") {
				_, _ = io.WriteString(w, "data: [DONE]not-a-terminal\n\n")
			} else if !strings.Contains(wire, "truncate") {
				_, _ = io.WriteString(w, "data: [DONE]\n\n")
			}
			return
		}
		if messages {
			_, _ = fmt.Fprintf(w, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"type\":\"message\",\"id\":%q,\"role\":\"assistant\",\"model\":%q,\"content\":[],\"usage\":{\"input_tokens\":12,\"output_tokens\":0}}}\n\n", id, source)
			if strings.Contains(wire, "truncate") {
				return
			}
			_, _ = io.WriteString(w, "event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\nevent: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"fixture\"}}\n\nevent: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\nevent: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":3}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
			return
		}
		if strings.Contains(wire, "r37-flow-fixture") || strings.Contains(wire, "r37-child-fixture") ||
			strings.Contains(wire, "This is a small synthetic addition bug.") || strings.Contains(wire, "r37-short-child-") ||
			strings.Contains(wire, "This is a long synthetic addition task.") {
			writeR37FlowFixture(t, w, b, id, supplierModel, strings.TrimPrefix(upstreamPath, upstreamPrefix))
			return
		}
		if strings.Contains(wire, "r36-tool-fixture") {
			if !strings.Contains(wire, `"name":"read_fixture"`) || !strings.Contains(wire, `"tools"`) {
				t.Errorf("missing synthetic tool declaration")
				w.WriteHeader(400)
				return
			}
			if !strings.Contains(wire, "r36 local fixture contents") {
				if chat {
					_, _ = fmt.Fprintf(w, "data: {\"id\":%q,\"object\":\"chat.completion.chunk\",\"model\":%q,\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"tool_calls\":[{\"index\":0,\"id\":\"call_r36_fixture\",\"type\":\"function\",\"function\":{\"name\":\"read_fixture\",\"arguments\":\"{}\"}}]}}]}\n\ndata: {\"id\":%q,\"object\":\"chat.completion.chunk\",\"model\":%q,\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}],\"usage\":{\"prompt_tokens\":12,\"completion_tokens\":3,\"total_tokens\":15}}\n\ndata: [DONE]\n\n", id, source, id, source)
				} else {
					_, _ = io.WriteString(w, "event: response.function_call_arguments.done\ndata: {\"type\":\"response.function_call_arguments.done\",\"arguments\":\"{}\",\"name\":\"read_fixture\",\"item_id\":\"fc_fixture\",\"output_index\":0}\n\n")
					_, _ = fmt.Fprintf(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":%q,\"model\":%q,\"status\":\"completed\",\"output\":[{\"type\":\"function_call\",\"id\":\"fc_fixture\",\"call_id\":\"call_r36_fixture\",\"name\":\"read_fixture\",\"arguments\":\"{}\",\"status\":\"completed\"}],\"usage\":{\"input_tokens\":12,\"output_tokens\":3,\"total_tokens\":15}}}\n\n", id, source)
				}
				return
			}
			wantHistory := `"type":"function_call_output"`
			if chat {
				wantHistory = `"role":"tool"`
			}
			if !strings.Contains(wire, wantHistory) || !strings.Contains(wire, "call_r36_fixture") {
				t.Errorf("unexpected synthetic tool history")
				w.WriteHeader(400)
				return
			}
			if jointKimi {
				_, _ = fmt.Fprintf(w, "data: {\"id\":%q,\"object\":\"chat.completion.chunk\",\"model\":%q,\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"tool_calls\":[{\"index\":0,\"id\":\"call_r36_next\",\"type\":\"function\",\"function\":{\"name\":\"read_fixture\",\"arguments\":\"{}\"}}]}}]}\n\ndata: {\"id\":%q,\"object\":\"chat.completion.chunk\",\"model\":%q,\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"tool_calls\"}],\"usage\":{\"prompt_tokens\":12,\"completion_tokens\":3,\"total_tokens\":15}}\n\ndata: [DONE]\n\n", id, source, id, source)
				return
			}
		}
		if chat {
			_, _ = fmt.Fprintf(w, "data: {\"id\":%q,\"object\":\"chat.completion.chunk\",\"model\":%q,\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"test\"}}]}\n\n", id, source)
			w.(http.Flusher).Flush()
			if strings.Contains(string(b), "truncate") {
				panic(http.ErrAbortHandler)
			}
			_, _ = fmt.Fprintf(w, "data: {\"id\":%q,\"object\":\"chat.completion.chunk\",\"model\":%q,\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":12,\"completion_tokens\":3,\"total_tokens\":15}}\n\ndata: [DONE]\n\n", id, source)
			return
		}
		_, _ = fmt.Fprintf(w, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":%q,\"model\":%q,\"status\":\"in_progress\"}}\n\n", id, source)
		_, _ = io.WriteString(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"test\"}\n\n")
		w.(http.Flusher).Flush()
		if strings.Contains(string(b), "truncate") {
			panic(http.ErrAbortHandler)
		}
		if deepSeekReasoning {
			_, _ = fmt.Fprintf(w, "event: response.completed\ndata: %s\n\n", deepSeekCompletion(hit))
		} else {
			_, _ = fmt.Fprintf(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":%q,\"model\":%q,\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":12,\"output_tokens\":3,\"total_tokens\":15}}}\n\n", id, source)
		}
	}))
	t.Cleanup(upstream.Close)
	t.Cleanup(proceed)
	if service.GetHttpClient() == nil {
		service.InitHttpClient()
	}
	httpClient := service.GetHttpClient()
	oldTransport := httpClient.Transport
	transport := &http.Transport{Proxy: nil}
	guard := partialImageLoopbackTransport{url: upstream.URL, base: transport, blocked: &blocked}
	httpClient.Transport = guard
	if source == "glm-5.3" || xcloudReceipt || opusBeta || guardedSonnet || jointKimi || jointDeepSeek {
		target, err := url.Parse(upstream.URL)
		require.NoError(t, err)
		origin := "https://www.xcloudtoken.com"
		if opusBeta || jointKimi || jointDeepSeek {
			origin = strings.TrimSuffix(model.ZTAPIWorkbenchOpusBetaOrigin, "/hub")
		}
		httpClient.Transport = workbenchPinnedLoopback{target: target, local: guard, origin: origin, path: upstreamPath}
	}
	t.Cleanup(func() { httpClient.Transport = oldTransport; transport.CloseIdleConnections() })
	user := model.User{Username: "r36-native", AffCode: "r36-native", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, Group: "default", Quota: 1000000}
	if accountFlow {
		var err error
		user.Password, err = service.HashZTAPIPassword("synthetic-password")
		require.NoError(t, err)
	}
	require.NoError(t, db.Create(&user).Error)
	secret, hash, prefix, err := common.GenerateZTAPIWorkbenchKey()
	require.NoError(t, err)
	key := model.Token{UserId: user.Id, KeyHash: hash, KeyPrefix: prefix, Status: common.TokenStatusEnabled, RemainQuota: user.Quota,
		Group: "default", ExpiredTime: time.Now().Add(10 * time.Minute).Unix(), ModelLimitsEnabled: true, ModelLimits: public, WorkbenchOnly: true}
	initialKeyQuota := user.Quota
	if accountFlow {
		initialKeyQuota = min(user.Quota, 500000)
		if wideTask {
			initialKeyQuota = user.Quota
		}
		key.Name, key.Group, key.RemainQuota = "workbench-r37-"+uuid.NewString(), "", initialKeyQuota
	}
	require.NoError(t, db.Create(&key).Error)
	baseURL := upstream.URL + upstreamPrefix
	if source == "glm-5.3" || xcloudReceipt || guardedSonnet {
		baseURL = "https://www.xcloudtoken.com"
	}
	if opusBeta || jointKimi || jointDeepSeek {
		baseURL = model.ZTAPIWorkbenchOpusBetaOrigin
	}
	channel := model.Channel{Id: channelID, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Name: "r36-loopback-only", Key: "synthetic-not-a-provider-key", BaseURL: &baseURL, Models: source, Group: "default"}
	if messages && !convertedMessages && !jointSonnet {
		channel.Type = constant.ChannelTypeAnthropic
	}
	if supplierModel != source {
		mapping, err := json.Marshal(map[string]string{source: supplierModel})
		require.NoError(t, err)
		value := string(mapping)
		channel.ModelMapping = &value
	}
	require.NoError(t, db.Create(&channel).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: source, ChannelId: channel.Id, Enabled: true, Weight: 1}).Error)
	var extraChannels []int
	if mode == "first-party" && source == "claude-sonnet-5" {
		fallback := "https://fallback.invalid"
		require.NoError(t, db.Create(&model.Channel{Id: 48, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled,
			Name: "unexpected-fallback", Key: "synthetic-fallback", BaseURL: &fallback, Models: source, Group: "default"}).Error)
		require.NoError(t, db.Create(&model.Ability{Group: "default", Model: source, ChannelId: 48, Enabled: true, Weight: 1000}).Error)
		extraChannels = []int{48}
	}
	seedWorkbenchRouterPublicTariff(t, db, channel.Id, source, public, guardedSonnet, extraChannels...)
	if guardedSonnet {
		require.NoError(t, model.MigrateZTAPIXcloudSampleMargin(db))
		require.NoError(t, model.ObserveXcloudSamplePoll(db, source, channel.Id, common.HashZTAPIKey(channel.Key), time.Now()))
	}
	if source == "claude-fable-5" {
		pub, err := model.GetZTAPIRuntimePublication(public)
		require.NoError(t, err)
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		common.SetContextKey(ctx, constant.ContextKeyUsingGroup, "default")
		middleware.PinZTAPIWorkbenchPublication(ctx, public, pub.Version, pub.SnapshotID, channel.Id)
		snapshot, err := middleware.LoadZTAPIWorkbenchPublication(ctx, public)
		require.NoError(t, err)
		quote, err := service.ZTAPIWorkbenchQuote(snapshot, 2*44373+512, 2048)
		require.NoError(t, err)
		require.Greater(t, quote, int64(500000))
		t.Logf("Fable first denied wire: 44373 bytes, output cap 2048, reserve quota %d, task and key cap %d", quote, 500000)
	}
	if len(extraChannels) > 0 {
		pub, err := model.GetZTAPIRuntimePublication(public)
		require.NoError(t, err)
		require.ElementsMatch(t, []int{47, 48}, pub.AllowedChannelIDs)
		t.Cleanup(func() {
			pub, err := model.GetZTAPIRuntimePublication(public)
			require.NoError(t, err)
			require.ElementsMatch(t, []int{47, 48}, pub.AllowedChannelIDs, "workbench must not modify the ordinary publication")
		})
	}

	engine := gin.New()
	engine.Use(middleware.RequestId(), middleware.I18n(), middleware.BodyStorageCleanup())
	var betaDrain *gin.Engine
	var pilotConfig *workbenchFablePilotCap
	if accountFlow {
		var fixtureWalletMu sync.Mutex
		var drained int64
		engine.POST("/fixture-wallet/:action", func(c *gin.Context) {
			fixtureWalletMu.Lock()
			defer fixtureWalletMu.Unlock()
			var current model.User
			if err := db.First(&current, user.Id).Error; err != nil {
				c.Status(http.StatusInternalServerError)
				return
			}
			action := c.Param("action")
			var delta int64
			switch {
			case action == "drain" && drained == 0 && current.Quota > 0:
				drained = int64(current.Quota)
				delta = -drained
			case action == "restore" && drained > 0 && current.Quota == 0:
				delta, drained = drained, 0
			default:
				c.Status(http.StatusConflict)
				return
			}
			if _, _, err := model.AdjustUserBalance(model.BalanceAdjustment{UserID: user.Id, Delta: delta, Reason: "isolated budget fixture",
				IdempotencyKey: "r37-wallet-fixture-" + action, SourceType: model.BalanceLedgerSourceAdmin}); err != nil {
				c.Status(http.StatusInternalServerError)
				return
			}
			c.Status(http.StatusNoContent)
		})
		pub, err := model.GetZTAPIRuntimePublication(public)
		require.NoError(t, err)
		config := WorkbenchAcceptanceConfig{
			TaskLimitQuota: 500000, UserIDs: []int{user.Id}, Models: []WorkbenchAcceptanceModel{
				{Model: public, Version: pub.Version, SnapshotID: pub.SnapshotID, ChannelID: channel.Id},
			},
		}
		if wideTask {
			config.TaskLimitQuota = math.MaxInt32
		}
		if mode == "first-party" {
			config.Models[0].UpstreamOrigin = baseURL
			config.Models[0].CredentialSHA256 = common.HashZTAPIKey(channel.Key)
			if source == "claude-fable-5" && pilotMode != "pilot-missing" {
				pilotConfig = &workbenchFablePilotCap{
					BatchID: uuid.NewString(), ExpiresAt: time.Now().Add(10 * time.Minute).Unix(),
					BudgetBasis: "ztapi_wallet", MaxRequests: 14, BudgetNanoU: 3_000_000_000,
				}
				if pilotMode == "pilot-cash" {
					pilotConfig.BudgetNanoU = 1_000_000
				}
				if pilotMode == "pilot-expired" {
					pilotConfig.ExpiresAt = time.Now().Add(-time.Second).Unix()
				}
				require.NoError(t, db.AutoMigrate(&model.ZTAPIWorkbenchPilotSpend{}))
			}
			pilot := workbenchPilotConfig{WorkbenchAcceptanceConfig: config, DispatchEnabled: true, FableCap: pilotConfig}
			if jointKimi {
				require.NoError(t, db.AutoMigrate(&model.ZTAPIWorkbenchPilotSpend{}))
				pilot.Models[0].Execution = &model.ZTAPIWorkbenchExecution{Role: "project", ClientProtocol: "responses", UpstreamProtocol: "chat-completions",
					SourceModel: source, UpstreamModel: supplierModel, PriceSourceID: pub.PriceSourceID, PriceSourceVersion: pub.PriceSourceVersion,
					ReceiptSHA256: common.HashZTAPIKey("synthetic Kimi text accounting")}
				pilot.JointExecution, pilot.TaskLimitQuota = true, 25000
				pilot.WalletCap = &workbenchFablePilotCap{BatchID: uuid.NewString(), ExpiresAt: time.Now().Add(5 * time.Minute).Unix(),
					BudgetBasis: "ztapi_wallet", MaxRequests: 1, BudgetNanoU: 50_000_000,
					MeteringBodies: map[string]string{public: common.HashZTAPIKey(kimiWire(public))}}
			}
			if jointDeepSeek {
				require.NoError(t, db.AutoMigrate(&model.ZTAPIWorkbenchPilotSpend{}))
				pilot.Models[0].Execution = &model.ZTAPIWorkbenchExecution{Role: "project", ClientProtocol: "responses", UpstreamProtocol: "responses",
					SourceModel: source, UpstreamModel: supplierModel, PriceSourceID: pub.PriceSourceID, PriceSourceVersion: pub.PriceSourceVersion,
					ReceiptSHA256: common.HashZTAPIKey("synthetic DeepSeek text accounting")}
				pilot.JointExecution = true
				if deepSeekPilot {
					pilot.TaskLimitQuota = 250000
					pilot.WalletCap = &workbenchFablePilotCap{BatchID: uuid.NewString(), ExpiresAt: time.Now().Add(5 * time.Minute).Unix(),
						BudgetBasis: "ztapi_wallet", MaxRequests: 12, BudgetNanoU: 500_000_000}
				}
			}
			if jointVision {
				protocol := workbenchMessagesProtocol
				if jointGPT {
					protocol = workbenchResponsesProtocol
				}
				pilot.Models[0].Execution = &model.ZTAPIWorkbenchExecution{Role: "project", ClientProtocol: protocol, UpstreamProtocol: protocol,
					SourceModel: source, UpstreamModel: supplierModel, PriceSourceID: pub.PriceSourceID, PriceSourceVersion: pub.PriceSourceVersion,
					ReceiptSHA256: common.HashZTAPIKey("synthetic text receipt"), ImageInputs: model.ZTAPIWorkbenchInlineImageInputs,
					MaxInputTokensPerImage: 4784, ImageReceiptSHA256: common.HashZTAPIKey("synthetic image receipt")}
				pilot.JointExecution = true
				if jointProbe {
					require.NoError(t, db.AutoMigrate(&model.ZTAPIWorkbenchPilotSpend{}))
					pin := pilot.Models[0].Execution
					pin.ImageReceiptSHA256 = ""
					pin.ImageProbeBodySHA256 = common.HashZTAPIKey(probeWire(public, jointSonnet))
					peer := WorkbenchAcceptanceModel{Model: "zt-gpt-6.1-sol", ChannelID: 2, UpstreamOrigin: "https://not-dispatched.invalid/hub", Version: 1, SnapshotID: 1,
						CredentialSHA256: common.HashZTAPIKey("synthetic peer"), Execution: &model.ZTAPIWorkbenchExecution{Role: "project", ClientProtocol: "responses", UpstreamProtocol: "responses",
							SourceModel: "gpt-6.1-sol", UpstreamModel: "gpt-6.1-sol-hc", PriceSourceID: 1, PriceSourceVersion: 1,
							ReceiptSHA256: common.HashZTAPIKey("synthetic peer accounting"), ImageInputs: model.ZTAPIWorkbenchInlineImageInputs, MaxInputTokensPerImage: 4784}}
					if jointGPT {
						peer.Model, peer.ChannelID, peer.UpstreamOrigin = model.ZTAPIWorkbenchNativeSonnetModel, model.ZTAPIWorkbenchNativeSonnetChannel, "https://not-dispatched.invalid"
						peer.Execution.ClientProtocol, peer.Execution.UpstreamProtocol = "messages", "messages"
						peer.Execution.SourceModel, peer.Execution.UpstreamModel = model.ZTAPIWorkbenchNativeSonnetSource, model.ZTAPIWorkbenchNativeSonnetSource
					}
					peer.Execution.ImageProbeBodySHA256 = common.HashZTAPIKey(probeWire(peer.Model, jointGPT))
					pilot.Models = append(pilot.Models, peer)
					pilot.TaskLimitQuota = 50000
					pilot.WalletCap = &workbenchFablePilotCap{BatchID: uuid.NewString(), ExpiresAt: time.Now().Add(5 * time.Minute).Unix(),
						BudgetBasis: "ztapi_wallet", MaxRequests: 2, BudgetNanoU: 100_000_000}
					if singleGPTProbe {
						pilot.Models = pilot.Models[:1]
						pilot.WalletCap.MaxRequests = 1
					}
				}
			}
			if messages && !opusBeta && !jointSonnet {
				pilot.WalletCap = &workbenchFablePilotCap{BatchID: uuid.NewString(), ExpiresAt: time.Now().Add(10 * time.Minute).Unix(),
					BudgetBasis: "ztapi_wallet", MaxRequests: 2, BudgetNanoU: 3_000_000_000}
				if convertedMessages {
					pilot.WalletCap.UpstreamProtocol = "chat-completions"
					pilot.WalletCap.MaxRequests = 5
					if upstreamPrefix == "/hub" {
						pilot.WalletCap.UpstreamModel = supplierModel
					}
					if sdkProof {
						pilot.WalletCap.MaxRequests = 7
					}
				}
				require.NoError(t, db.AutoMigrate(&model.ZTAPIWorkbenchPilotSpend{}))
			}
			pilot.OpusBeta = opusBeta || jointExecution
			if resumeMode != "" {
				drain := pilot
				drain.DispatchEnabled, drain.DrainOnly = false, true
				drain.WalletCap = nil
				betaDrain = gin.New()
				betaDrain.Use(middleware.RequestId(), middleware.I18n(), middleware.BodyStorageCleanup())
				require.NoError(t, mountWorkbenchPilotConfig(betaDrain, drain))
			}
			if platformBeta {
				pilot.AllActiveUsers = true
				pilot.UserIDs = nil
			}
			encoded, err := common.Marshal(pilot)
			require.NoError(t, err)
			configPath := filepath.Join(t.TempDir(), "pilot.json")
			require.NoError(t, os.WriteFile(configPath, encoded, 0600))
			if !jointExecution {
				t.Setenv(workbenchPilotConfigEnv, configPath)
			}
			master := common.IsMasterNode
			common.IsMasterNode = false
			t.Cleanup(func() { common.IsMasterNode = master })
			t.Setenv("FRONTEND_BASE_URL", "https://frontend.invalid")
			SetRouter(engine, ThemeAssets{})
			if jointExecution {
				require.NoError(t, MountZTAPIWorkbenchOpusBeta(engine, configPath))
			}
			if opusBeta {
				for _, route := range engine.Routes() {
					require.NotEqual(t, "/__workbench_budget/messages", route.Path)
				}
				require.Error(t, MountZTAPIWorkbenchDedicatedPilot(gin.New(), configPath, user.Id, public))
				require.NoError(t, MountZTAPIWorkbenchOpusBeta(engine, configPath))
				if platformBeta {
					bad := pilot
					bad.UserIDs = []int{user.Id}
					require.Error(t, mountWorkbenchPilotConfig(gin.New(), bad), "all accounts must not override a list")
					bad = pilot
					bad.AllActiveUsers = false
					require.Error(t, mountWorkbenchPilotConfig(gin.New(), bad), "omitting a list is not an opt-in")
					bad = pilot
					bad.OpusBeta = false
					require.Error(t, mountWorkbenchPilotConfig(gin.New(), bad), "older pilots may not admit all accounts")
					bad = pilot
					bad.WalletCap = &workbenchFablePilotCap{}
					require.Error(t, mountWorkbenchPilotConfig(gin.New(), bad), "all accounts cannot share a pilot budget")
				}
				drain := pilot
				drain.DispatchEnabled, drain.DrainOnly = false, true
				data, err := common.Marshal(drain)
				require.NoError(t, err)
				drainPath := filepath.Join(t.TempDir(), "drain.json")
				require.NoError(t, os.WriteFile(drainPath, data, 0600))
				betaDrain = gin.New()
				betaDrain.Use(middleware.RequestId(), middleware.I18n(), middleware.BodyStorageCleanup())
				require.NoError(t, MountZTAPIWorkbenchOpusBeta(betaDrain, drainPath))
			}
			if pilotMode == "pilot-missing" || pilotMode == "pilot-expired" {
				for _, route := range engine.Routes() {
					require.NotEqual(t, "/__workbench_budget/responses", route.Path)
				}
				require.Zero(t, hits.Load())
				return
			}
		} else {
			require.NoError(t, MountZTAPIWorkbenchAcceptance(engine, config))
		}
	} else {
		MountZTAPIWorkbenchRoutes(engine, 500000)
	}
	api := httptest.NewServer(engine)
	t.Cleanup(api.Close)
	apiOrigin := api.URL
	if firstPartyProof {
		if locations := os.Getenv("R37_QA_NGINX_LOCATIONS"); locations != "" {
			apiOrigin = workbenchNginxFixture(t, api, locations)
		}
	}
	capability, err := api.Client().Get(apiOrigin + "/.well-known/ztapi-workbench")
	require.NoError(t, err)
	manifest, err := io.ReadAll(io.LimitReader(capability.Body, 4096))
	require.NoError(t, err)
	require.NoError(t, capability.Body.Close())
	require.Equal(t, http.StatusOK, capability.StatusCode, "%s", manifest)
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(manifest, &fields), "%s: %q", capability.Header.Get("Content-Type"), manifest)
	if raw, ok := fields["generation_controls"]; ok {
		var extension struct {
			Version   int
			Responses map[string][]string
			Messages  map[string][]string
		}
		require.NoError(t, json.Unmarshal(raw, &extension))
		require.Equal(t, 1, extension.Version)
		require.NotNil(t, extension.Responses)
		require.NotNil(t, extension.Messages)
		delete(fields, "generation_controls")
	}
	advertised := make(map[string]string, len(fields))
	for name, raw := range fields {
		var value string
		require.NoError(t, json.Unmarshal(raw, &value), name)
		advertised[name] = value
	}
	if apiOrigin != api.URL {
		require.Equal(t, "no-store", capability.Header.Get("Cache-Control"))
	}
	wantCapabilities := map[string]string{"protocol": "ztapi-workbench-first-party-v1", "budget": "wire-bound-v1", "dispatch": "enabled", "stream": "provisional-v1"}
	if mode == "acceptance" {
		wantCapabilities["mode"] = "acceptance"
	} else if mode == "first-party" {
		wantCapabilities["account_routes"] = "workbench-v1"
	}
	if messages || jointExecution {
		wantCapabilities["messages"] = "wire-bound-v1"
	}
	if jointExecution {
		wantCapabilities["responses"] = "wire-bound-v1"
	}
	if mode != "acceptance" && (!messages || jointExecution) && workbenchStreamResumeEnabled() {
		wantCapabilities["stream_resume"] = "readonly-v1"
	}
	if mode != "acceptance" && workbenchRC41CBudgetAffinityEnabled() {
		if model.ZTAPIWorkbenchParentBudgetReady() {
			wantCapabilities["parent_budget"] = "wire-bound-v1"
		}
		wantCapabilities["channel_affinity"] = "within-pin-v1"
	}
	if mode != "acceptance" && workbenchRC45ZkSyncEnabled() {
		wantCapabilities["zk_sync"] = "slot-v1"
	}
	if mode == "first-party" && (messages || jointExecution) && workbenchStreamResumeEnabled() {
		wantCapabilities["messages_stream_resume"] = "readonly-v1"
	}
	require.Equal(t, wantCapabilities, advertised)
	if resumeMode != "" {
		testRC47MessagesResume(t, api, betaDrain, db, public, secret, resumeMode, &hits, upstreamEntered, upstreamStopped, proceed)
		require.Zero(t, blocked.Load())
		return
	}
	if opusBeta {
		const catalogPath = "/api/workbench/models"
		seedZTAPIRouterUser(t, "workbench-beta-unlisted", "synthetic-password")
		login := func(username string) string {
			t.Helper()
			rec := performZTAPIRouterRequest(engine, "POST", "/api/auth/login",
				fmt.Sprintf(`{"username":%q,"password":"synthetic-password"}`, username), "", "127.0.0.1:1100")
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var response ztAPIRealRouterResponse
			require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &response))
			require.NotEmpty(t, response.Data.AccessToken)
			return "Bearer " + response.Data.AccessToken
		}
		access, outside := login(user.Username), login("workbench-beta-unlisted")
		rec := performZTAPIRouterRequest(engine, "GET", catalogPath, "", access, "127.0.0.1:1100")
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), "ztapi-workbench-messages-v1")
		require.Contains(t, rec.Body.String(), public)
		rec = performZTAPIRouterRequest(engine, "GET", catalogPath, "", outside, "127.0.0.1:1100")
		if platformBeta {
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.Contains(t, rec.Body.String(), public)
			var unlisted model.User
			require.NoError(t, db.Where("username = ?", "workbench-beta-unlisted").Take(&unlisted).Error)
			require.NoError(t, db.Model(&unlisted).Update("quota", 13).Error)
			getSelf := performZTAPIRouterRequest(engine, "GET", "/api/workbench/self", "", outside, "127.0.0.1:1100")
			require.Equal(t, http.StatusOK, getSelf.Code)
			require.JSONEq(t, fmt.Sprintf(`{"success":true,"message":"","data":{"id":%d,"quota":13}}`, unlisted.Id), getSelf.Body.String())
			keyPath := fmt.Sprintf("/api/workbench/keys/%d", key.Id)
			for _, method := range []string{http.MethodGet, http.MethodDelete} {
				rec = performZTAPIRouterRequest(engine, method, keyPath, "", outside, "127.0.0.1:1100")
				require.Equal(t, http.StatusForbidden, rec.Code)
			}
			keyPolicy := fmt.Sprintf(`{"name":%q,"status":1,"expired_time":%d,"remain_quota":14,"model_limits_enabled":true,"model_limits":%q}`,
				"workbench-r37-"+uuid.NewString(), time.Now().Add(5*time.Minute).Unix(), public)
			rec = performZTAPIRouterRequest(engine, "POST", "/api/workbench/keys", keyPolicy, outside, "127.0.0.1:1100")
			require.Equal(t, http.StatusForbidden, rec.Code)
			withinWallet := strings.Replace(keyPolicy, `"remain_quota":14`, `"remain_quota":12`, 1)
			rec = performZTAPIRouterRequest(engine, "POST", "/api/workbench/keys", withinWallet, outside, "127.0.0.1:1100")
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			var ownKey model.Token
			require.NoError(t, db.Where("user_id = ? AND workbench_only = ?", unlisted.Id, true).Take(&ownKey).Error)
			require.Equal(t, 12, ownKey.RemainQuota)
			ownKeyPath := fmt.Sprintf("/api/workbench/keys/%d", ownKey.Id)
			rec = performZTAPIRouterRequest(engine, "DELETE", ownKeyPath, "", access, "127.0.0.1:1100")
			require.Equal(t, http.StatusForbidden, rec.Code)
			rec = performZTAPIRouterRequest(engine, "DELETE", ownKeyPath, "", outside, "127.0.0.1:1100")
			require.Equal(t, http.StatusOK, rec.Code)
			require.NoError(t, db.Model(&unlisted).Updates(map[string]any{"group": "no-project-models", "quota": 1000}).Error)
			rec = performZTAPIRouterRequest(engine, "GET", catalogPath, "", outside, "127.0.0.1:1100")
			require.Equal(t, http.StatusOK, rec.Code)
			require.JSONEq(t, fmt.Sprintf(`{"success":true,"data":[],"catalog":[],"market":[{"model_name":%q,"modality":"text","signal":"unavailable","supports_vision":true}]}`, public), rec.Body.String())
			rec = performZTAPIRouterRequest(engine, "POST", "/api/workbench/keys", keyPolicy, outside, "127.0.0.1:1100")
			require.Equal(t, http.StatusForbidden, rec.Code)
			require.NoError(t, db.Model(&unlisted).Update("status", common.UserStatusDisabled).Error)
			rec = performZTAPIRouterRequest(engine, "GET", catalogPath, "", outside, "127.0.0.1:1100")
			require.Equal(t, http.StatusUnauthorized, rec.Code)
			require.NoError(t, db.Model(&unlisted).Updates(map[string]any{"status": common.UserStatusEnabled, "role": common.RoleAdminUser}).Error)
			rec = performZTAPIRouterRequest(engine, "GET", catalogPath, "", outside, "127.0.0.1:1100")
			require.Equal(t, http.StatusForbidden, rec.Code)
		} else {
			require.Equal(t, http.StatusForbidden, rec.Code)
		}
		require.Zero(t, hits.Load())
	}
	post := func(path, task, hold, body string) (int, http.Header, string) {
		t.Helper()
		req, e := http.NewRequest("POST", apiOrigin+path, strings.NewReader(body))
		require.NoError(t, e)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+secret)
		req.Header.Set("X-ZTAPI-Task", task)
		req.Header.Set("X-ZTAPI-Hold", hold)
		if jointDeepSeek && path == "/__workbench_budget/responses" {
			req.Header.Set("X-ZTAPI-Workbench-Stream", "provisional-v1")
		}
		r, e := api.Client().Do(req)
		require.NoError(t, e)
		defer r.Body.Close()
		data, e := io.ReadAll(r.Body)
		require.NoError(t, e)
		return r.StatusCode, r.Header, string(data)
	}
	if jointDeepSeek {
		task := uuid.NewString()
		for i, fixture := range []string{"initial.json", "tool-history.json"} {
			data, err := os.ReadFile(filepath.Join("testdata", "rc35-deepseek-project", fixture))
			require.NoError(t, err)
			wire := string(data)
			if i == 0 {
				require.Equal(t, "0e45748d5af6d0b41ee7fb0e39e74e69f6696bae3f0c9fb1be19352fb89aa175", common.HashZTAPIKey(wire))
			} else if deepSeekReasoning {
				wire = fmt.Sprintf(`{"model":%q,"input":%s,"tools":[{"type":"function","name":"stage_edit","parameters":{"type":"object"}},{"type":"function","name":"run_test","parameters":{"type":"object"}}],"stream":true,"store":false,"max_output_tokens":1024}`, public, deepSeekInput)
			} else if deepSeek4xx {
				// Keep the original input bytes through the first tool result.
				var req struct{ Input json.RawMessage }
				require.NoError(t, json.Unmarshal(data, &req))
				var items []json.RawMessage
				require.NoError(t, json.Unmarshal(req.Input, &items))
				require.Greater(t, len(items), 4)
				first := []string{string(items[0]), string(items[1]), string(items[2]), string(items[3])}
				wire = strings.Replace(wire, string(req.Input), "["+strings.Join(first, ",")+"]", 1)
				require.Equal(t, "840ae987b47e04c569fe0175de64979973115a7f2a73ef788267ca773a359bf1", common.HashZTAPIKey(wire))
			}
			payload, err := json.Marshal(map[string]any{"task": task, "request": uuid.NewString(), "model": public,
				"legs": []map[string]string{{"stage": "main", "wire": wire}}})
			require.NoError(t, err)
			status, _, raw := post("/__workbench_budget/reserve", task, "", string(payload))
			require.Equal(t, http.StatusOK, status, raw)
			var proof struct{ Holds []struct{ ID string } }
			require.NoError(t, json.Unmarshal([]byte(raw), &proof))
			require.Len(t, proof.Holds, 1)
			hold := proof.Holds[0].ID
			if deepSeekReasoning && i == 1 {
				var frozen model.ZTAPIRequestSettlement
				require.NoError(t, db.Where("operation_id = ?", hold).Take(&frozen).Error)
				require.Equal(t, common.HashZTAPIKey(wire), frozen.WorkbenchBodySHA256)
				require.Equal(t, 2*len(wire)+512, frozen.WorkbenchOutboundMax)
				require.Equal(t, 1024, frozen.WorkbenchOutputMax)
				var price relaycommon.ZTAPIPublicationSnapshot
				require.NoError(t, common.Unmarshal([]byte(frozen.PriceSnapshotJSON), &price))
				quote, err := service.ZTAPIWorkbenchQuote(&price, 2*len(wire)+512, 1024)
				require.NoError(t, err)
				require.Equal(t, quote, frozen.ReservedQuota)
				for _, tc := range []struct{ name, old, replacement, field, code string }{
					{"summary is not reasoning", `"type":"reasoning_text"`, `"type":"summary_text"`, "input.reasoning.content", "invalid_parts"},
					{"unknown item key", `"summary":[]`, `"summary":[],"unexpected-credential=SECRET_DO_NOT_ECHO":"fixture"`, "input.reasoning", "unknown_field"},
					{"unexpected role beside valid reasoning", `"id":"rs_first", "status":"completed", "summary":[]`, `"id":"rs_first","role":"assistant"`, "input.reasoning", "unknown_field"},
					{"unknown content key", `"type":"reasoning_text"`, `"type":"reasoning_text","source":"fixture"`, "input.reasoning.content", "invalid_parts"},
					{"duplicate item key", `"summary":[]`, `"summary":[],"summary":[]`, "wire", "invalid_json"},
					{"wrong case key", `"summary":[]`, `"Summary":[]`, "input.reasoning", "unknown_field"},
					{"summary only", `[{"type":"reasoning_text","text":"\u4e2d after pending call"}]`, `[]`, "input.reasoning.content", "invalid_parts"},
					{"non-string content", `"text":"second"`, `"text":null`, "input.reasoning.content", "invalid_parts"},
					{"null summary", `"summary":[]`, `"summary":null`, "input.reasoning.summary", "invalid_parts"},
					{"null status", `"status":"completed"`, `"status":null`, "input.reasoning.status", "invalid_value"},
					{"invalid item state", `"status":"completed"`, `"status":"in_progress"`, "input.reasoning.status", "invalid_value"},
					{"malformed id", `"id":"rs_first"`, `"id":"BAD ID / SECRET_DO_NOT_ECHO"`, "input.reasoning.id", "invalid_value"},
					{"encrypted content object", `"encrypted_content":"opaque-fixture"`, `"encrypted_content":{"key":"SECRET_DO_NOT_ECHO"}`, "input.reasoning.encrypted_content", "invalid_type"},
					{"encrypted content outside reasoning", `"type":"function_call","id":"fc_a"`, `"type":"function_call","id":"fc_a","encrypted_content":null`, "input", "unknown_field"},
					{"unmatched result", `"call_id":"call_b","output"`, `"call_id":"call_foreign","output"`, "input", "invalid_history"},
					{"over wire cap", "first <&>", strings.Repeat("x", service.ZTAPIWorkbenchMaxWire), "wire", "too_large"},
				} {
					t.Run(tc.name, func(t *testing.T) {
						bad := strings.Replace(wire, tc.old, tc.replacement, 1)
						require.NotEqual(t, wire, bad)
						payload, err := common.Marshal(map[string]any{"task": task, "request": uuid.NewString(), "model": public,
							"legs": []map[string]string{{"stage": "main", "wire": bad}}})
						require.NoError(t, err)
						status, _, raw := post("/__workbench_budget/reserve", task, "", string(payload))
						require.Equal(t, http.StatusBadRequest, status, raw)
						require.JSONEq(t, fmt.Sprintf(`{"error":{"field":%q,"code":%q}}`, tc.field, tc.code), raw)
						require.EqualValues(t, 1, hits.Load())
					})
				}
				changed := strings.Replace(wire, "first <&>", "other <&>", 1)
				status, _, _ := post("/__workbench_budget/responses", task, hold, changed)
				require.Equal(t, http.StatusConflict, status)
				require.EqualValues(t, 1, hits.Load(), "different same-length reasoning must not dispatch")
				changed = strings.Replace(wire, "opaque-fixture", "tamper-fixture", 1)
				require.Len(t, changed, len(wire))
				status, _, _ = post("/__workbench_budget/responses", task, hold, changed)
				require.Equal(t, http.StatusConflict, status)
				require.EqualValues(t, 1, hits.Load(), "changed reasoning metadata must not dispatch")
			}
			status, headers, stream := post("/__workbench_budget/responses", task, hold, wire)
			if deepSeek4xx && i == 1 {
				require.Equal(t, http.StatusBadRequest, status)
				require.Empty(t, stream)
				require.Empty(t, headers.Get("X-ZTAPI-Budget-Hold"))
				require.Empty(t, headers.Get("Content-Type"))
				var row model.ZTAPIRequestSettlement
				require.NoError(t, db.Where("operation_id = ?", hold).Take(&row).Error)
				require.True(t, row.Dispatched)
				require.Equal(t, model.ZTAPISettlementPending, row.Status)
				require.Zero(t, row.ChargedQuota)
				var attempts []model.ZTAPIRequestAttempt
				require.NoError(t, db.Where("settlement_id = ?", row.ID).Find(&attempts).Error)
				require.Len(t, attempts, 1)
				require.Equal(t, http.StatusBadRequest, attempts[0].HTTPStatus)
				var metadata string
				require.NoError(t, db.Model(&model.ZTAPIRequestAttempt{}).Where("id = ?", attempts[0].ID).Pluck("workbench_upstream_error", &metadata).Error)
				require.JSONEq(t, `{"status":400,"category":"structured_error","type":"invalid_request_error","code":"invalid_value","param":"input[3].call_id"}`, metadata)
				require.Equal(t, &model.ZTAPIWorkbenchUpstreamError{Status: 400, Category: "structured_error", Type: "invalid_request_error", Code: "invalid_value", Param: "input[3].call_id"}, attempts[0].WorkbenchUpstreamError)
				_, err = model.ReleaseZTAPIDispatchedRejectedSettlement(hold)
				require.NoError(t, err)
				var entries []model.BalanceLedger
				require.NoError(t, db.Where("request_id = ? AND user_id = ?", hold, user.Id).Order("id").Find(&entries).Error)
				require.Len(t, entries, 2)
				require.Zero(t, entries[0].Delta+entries[1].Delta)
				status, _, _ = post("/__workbench_budget/responses", task, hold, wire)
				require.Equal(t, http.StatusConflict, status)
				continue
			}
			require.Equal(t, http.StatusOK, status, "after %d loopback upstream sends: %s", hits.Load(), stream)
			require.Equal(t, hold, headers.Get("X-ZTAPI-Budget-Hold"))
			require.Contains(t, stream, "event: response.output_text.delta")
			require.Equal(t, 1, strings.Count(stream, "event: response.completed\n"))
			if deepSeekReasoning {
				require.Contains(t, stream, "event: response.completed\ndata: "+deepSeekCompletion(int32(i+1))+"\n\n")
			}
			var row model.ZTAPIRequestSettlement
			require.NoError(t, db.Where("operation_id = ?", hold).Take(&row).Error)
			require.Equal(t, common.HashZTAPIKey(wire), row.WorkbenchBodySHA256)
			require.Equal(t, model.ZTAPISettlementSettled, row.Status)
			require.True(t, row.Dispatched)
			require.Positive(t, row.ChargedQuota)
			require.Equal(t, 1, row.FinalAttempt)
			var attempts []model.ZTAPIRequestAttempt
			require.NoError(t, db.Where("settlement_id = ?", row.ID).Find(&attempts).Error)
			require.Len(t, attempts, 1)
			require.Equal(t, channel.Id, attempts[0].ChannelID)
			require.Equal(t, upstreamPath, attempts[0].Protocol)
			var entries []model.BalanceLedger
			require.NoError(t, db.Where("request_id = ? AND user_id = ?", hold, user.Id).Order("id").Find(&entries).Error)
			require.Len(t, entries, 2)
			require.Equal(t, -row.ChargedQuota, entries[0].Delta+entries[1].Delta)
			status, _, _ = post("/__workbench_budget/responses", task, hold, wire)
			require.Equal(t, http.StatusConflict, status)
		}
		require.EqualValues(t, 2, hits.Load())
		require.Zero(t, blocked.Load())
		return
	}
	if streamMode && !routeUnavailable {
		path, reservePath, terminal := "/__workbench_budget/responses", "/__workbench_budget/reserve", "response.completed"
		wire := fmt.Sprintf(`{"model":%q,"input":[{"role":"user","content":"rc35-stream-fixture"}],"stream":true,"store":false,"max_output_tokens":1024}`, public)
		if messages {
			path, reservePath, terminal = "/__workbench_budget/messages", "/__workbench_budget/messages/reserve", "message_stop"
			wire = fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"rc35-stream-fixture"}],"stream":true,"max_tokens":1024}`, public)
		}
		if jointVision {
			wire = probeWire(public, messages)
		}
		task := uuid.NewString()
		payload := fmt.Sprintf(`{"task":%q,"request":%q,"model":%q,"legs":[{"stage":"main","wire":%q}]}`, task, uuid.NewString(), public, wire)
		status, _, raw := post(reservePath, task, "", payload)
		require.Equal(t, http.StatusOK, status, raw)
		var proof struct{ Holds []struct{ ID string } }
		require.NoError(t, json.Unmarshal([]byte(raw), &proof))
		require.Len(t, proof.Holds, 1)
		hold := proof.Holds[0].ID
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, "POST", apiOrigin+path, strings.NewReader(wire))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+secret)
		req.Header.Set("X-ZTAPI-Task", task)
		req.Header.Set("X-ZTAPI-Hold", hold)
		req.Header.Set("X-ZTAPI-Workbench-Stream", "provisional-v1")
		r, err := api.Client().Do(req)
		require.NoError(t, err)
		defer r.Body.Close()
		if oldSonnetTariff {
			body, err := io.ReadAll(r.Body)
			require.NoError(t, err)
			require.Equal(t, http.StatusInternalServerError, r.StatusCode, "%s", body)
			require.Zero(t, hits.Load())
			var row model.ZTAPIRequestSettlement
			require.NoError(t, db.Where("operation_id = ?", hold).Take(&row).Error)
			require.False(t, row.Dispatched)
			require.Zero(t, row.ChargedQuota)
			status, _, _ = post("/__workbench_budget/release", task, hold, fmt.Sprintf(`{"task":%q,"hold":%q}`, task, hold))
			require.Equal(t, http.StatusOK, status)
			require.NoError(t, db.Where("operation_id = ?", hold).Take(&row).Error)
			require.Equal(t, model.ZTAPISettlementReleased, row.Status)
			return
		}
		require.Equal(t, http.StatusOK, r.StatusCode)
		require.Equal(t, hold, r.Header.Get("X-ZTAPI-Budget-Hold"))
		stream := bufio.NewReader(r.Body)
		for {
			line, err := stream.ReadString('\n')
			require.NoError(t, err)
			require.NotContains(t, line, "event: "+terminal)
			if strings.Contains(line, "fixture-part-one") {
				break
			}
		}
		var row model.ZTAPIRequestSettlement
		require.NoError(t, db.Where("operation_id = ?", hold).Take(&row).Error)
		require.Equal(t, model.ZTAPISettlementReserved, row.Status)
		require.True(t, row.Dispatched)
		require.Zero(t, row.ChargedQuota)
		if streamStop {
			cancel()
			r.Body.Close()
			require.Eventually(t, func() bool {
				return db.Where("operation_id = ?", hold).Take(&row).Error == nil && row.Status == model.ZTAPISettlementPending
			}, 4*time.Second, 30*time.Millisecond)
			require.Zero(t, row.ChargedQuota)
			status, _, _ = post("/__workbench_budget/release", task, hold, fmt.Sprintf(`{"task":%q,"hold":%q}`, task, hold))
			require.Equal(t, http.StatusConflict, status)
			status, _, _ = post(path, task, hold, wire)
			require.Equal(t, http.StatusConflict, status)
			require.EqualValues(t, 1, hits.Load())
			var entries []model.BalanceLedger
			require.NoError(t, db.Where("request_id = ? AND user_id = ?", row.RequestID, row.UserID).Find(&entries).Error)
			require.Len(t, entries, 1)
			require.Equal(t, -row.ReservedQuota, entries[0].Delta)
			return
		}
		proceed()
		body, err := io.ReadAll(stream)
		require.NoError(t, err)
		require.Equal(t, 1, strings.Count(string(body), "event: "+terminal+"\n"))
		require.NoError(t, db.Where("operation_id = ?", hold).Take(&row).Error)
		require.Equal(t, model.ZTAPISettlementSettled, row.Status)
		require.Equal(t, 1, row.FinalAttempt)
		require.Positive(t, row.ChargedQuota)
		var ledger []model.BalanceLedger
		require.NoError(t, db.Where("request_id = ? AND user_id = ?", row.RequestID, row.UserID).Order("id").Find(&ledger).Error)
		require.Len(t, ledger, 2)
		require.Equal(t, -row.ChargedQuota, ledger[0].Delta+ledger[1].Delta)
		status, _, _ = post(path, task, hold, wire)
		require.Equal(t, http.StatusConflict, status)
		require.EqualValues(t, 1, hits.Load())
		return
	}
	if sdkProof {
		script := os.Getenv("ZTAPI_WORKBENCH_CLAUDE_PROOF_SCRIPT")
		require.True(t, filepath.IsAbs(script))
		longWalletWait := os.Getenv("ZTAPI_PROOF_LONG_WALLET_WAIT") == "1"
		deadline := time.Minute
		if longWalletWait {
			deadline = 2 * time.Minute
		}
		ctx, cancel := context.WithTimeout(context.Background(), deadline)
		defer cancel()
		cmd := exec.CommandContext(ctx, "node", script)
		cmd.Env = []string{"ZTAPI_FIXTURE_ORIGIN=" + api.URL, "ZTAPI_FIXTURE_TOKEN=" + secret, "ZTAPI_FIXTURE_MODEL=" + public}
		containerProof := os.Getenv("ZTAPI_APPCONTAINER_PROOF")
		if containerProof != "" {
			cmd.Env = append(cmd.Env, "ZTAPI_APPCONTAINER_PROOF="+containerProof)
		}
		if longWalletWait {
			require.NotEmpty(t, containerProof)
			cmd.Env = append(cmd.Env, "ZTAPI_PROOF_LONG_WALLET_WAIT=1")
		}
		for _, name := range []string{"SystemRoot", "WINDIR", "PATH", "PATHEXT", "COMSPEC", "LOCALAPPDATA", "OS", "PROCESSOR_ARCHITECTURE"} {
			cmd.Env = append(cmd.Env, name+"="+os.Getenv(name))
		}
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", output)
		require.Contains(t, string(output), `"parallelVerified":true`)
		require.Contains(t, string(output), `"walletResumeVerified":true`)
		require.Contains(t, string(output), `"compactionVerified":true`)
		if containerProof != "" {
			require.Contains(t, string(output), `"engineAppContainerVerified":true`)
		}
		if longWalletWait {
			require.Contains(t, string(output), `"longWalletWaitVerified":true`)
			t.Logf("Long wallet wait proof: %s", output)
		}
		require.EqualValues(t, 7, hits.Load())
		require.EqualValues(t, 2, proofChildren.Load())
		require.Zero(t, blocked.Load())
		var rows []model.ZTAPIRequestSettlement
		require.NoError(t, db.Where("user_id = ?", user.Id).Find(&rows).Error)
		require.Len(t, rows, 7)
		stages := make(map[string]int)
		for _, row := range rows {
			require.Equal(t, rows[0].WorkbenchTaskID, row.WorkbenchTaskID)
			stages[row.WorkbenchStage]++
			require.Equal(t, model.ZTAPISettlementSettled, row.Status)
			require.Positive(t, row.ChargedQuota)
			require.Equal(t, 1, row.FinalAttempt)
			var ledger []model.BalanceLedger
			require.NoError(t, db.Where("request_id = ? AND user_id = ?", row.RequestID, user.Id).Order("id").Find(&ledger).Error)
			require.Len(t, ledger, 2)
			require.Equal(t, model.BalanceLedgerSourceUsageReservation, ledger[0].SourceType)
			require.Equal(t, model.BalanceLedgerSourceUsageSettlement, ledger[1].SourceType)
			require.Equal(t, -row.ChargedQuota, ledger[0].Delta+ledger[1].Delta)
		}
		require.Equal(t, map[string]int{"main": 5, "child": 2}, stages)
		return
	}
	if messages {
		const path = "/__workbench_budget/messages"
		wire := fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"fixture"}],"stream":true,"max_tokens":1024}`, public)
		if convertedMessages {
			wire = fmt.Sprintf(`{"model":%q,"system":[{"type":"text","text":"Only use the staged file","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":"request local tool"}],"tools":[{"name":"mcp__ztapi_project__read_file","description":"Read a fixture","input_schema":{"type":"object"}}],"stream":true,"max_tokens":1024}`, public)
		}
		reserve := func(task, wire string) string {
			payload := fmt.Sprintf(`{"task":%q,"request":%q,"model":%q,"legs":[{"stage":"main","wire":%q}]}`, task, uuid.NewString(), public, wire)
			status, _, raw := post(path+"/reserve", task, "", payload)
			require.Equal(t, http.StatusOK, status, raw)
			var proof struct{ Holds []struct{ ID string } }
			require.NoError(t, json.Unmarshal([]byte(raw), &proof))
			require.Len(t, proof.Holds, 1)
			return proof.Holds[0].ID
		}
		task := uuid.NewString()
		hold := reserve(task, wire)
		status, _, _ := post(path, task, hold, strings.Replace(wire, "1024", "1023", 1))
		require.Equal(t, http.StatusConflict, status)
		require.Zero(t, hits.Load())
		status, headers, raw := post(path, task, hold, wire)
		require.Equal(t, http.StatusOK, status, raw)
		require.Equal(t, hold, headers.Get("X-ZTAPI-Budget-Hold"))
		require.Contains(t, raw, "event: message_stop")
		var row model.ZTAPIRequestSettlement
		require.NoError(t, db.Where("operation_id = ?", hold).Take(&row).Error)
		require.Equal(t, model.ZTAPISettlementSettled, row.Status)
		require.Positive(t, row.ChargedQuota)
		var attempt model.ZTAPIRequestAttempt
		require.NoError(t, db.Where("settlement_id = ?", row.ID).Take(&attempt).Error)
		require.Equal(t, channelID, attempt.ChannelID)
		require.Equal(t, upstreamPath, attempt.Protocol)
		status, _, _ = post(path, task, hold, wire)
		require.Equal(t, http.StatusConflict, status)
		require.EqualValues(t, 1, hits.Load())
		truncated := strings.Replace(wire, "fixture", "truncate", 1)
		if convertedMessages {
			require.Contains(t, raw, `"type":"tool_use"`)
			require.Contains(t, raw, `"id":"call_qa_1"`)
			withResult := strings.Replace(wire, `"content":"request local tool"}]`, `"content":"run fixture"},`+
				`{"role":"assistant","content":[{"type":"tool_use","id":"call_qa_1","name":"mcp__ztapi_project__read_file","input":{"path":"calc.mjs"}}]},`+
				`{"role":"user","content":[{"type":"tool_result","tool_use_id":"call_qa_1","content":[{"type":"text","text":"result fixture"}]}]}]`, 1)
			status, _, raw = post(path, task, reserve(task, withResult), withResult)
			require.Equal(t, http.StatusOK, status, raw)
			require.Contains(t, raw, "result received")
			unmetered := strings.Replace(wire, "request local tool", "missing-usage", 1)
			missing := reserve(task, unmetered)
			status, _, _ = post(path, task, missing, unmetered)
			require.Equal(t, http.StatusBadGateway, status)
			badDone := strings.Replace(wire, "request local tool", "bad-done", 1)
			status, _, _ = post(path, task, reserve(task, badDone), badDone)
			require.Equal(t, http.StatusBadGateway, status)
			truncated = strings.Replace(wire, "request local tool", "truncate", 1)
		}
		dropped := reserve(task, truncated)
		status, _, _ = post(path, task, dropped, truncated)
		require.Equal(t, http.StatusBadGateway, status)
		if convertedMessages {
			var unconfirmed model.ZTAPIRequestSettlement
			require.NoError(t, db.Where("operation_id = ?", dropped).Take(&unconfirmed).Error)
			require.Equal(t, model.ZTAPISettlementPending, unconfirmed.Status)
			require.Zero(t, unconfirmed.ChargedQuota)
		}
		status, _, _ = post(path, task, dropped, truncated)
		require.Equal(t, http.StatusConflict, status)
		next := reserve(task, wire)
		status, _, _ = post(path, task, next, wire)
		if opusBeta {
			require.Equal(t, http.StatusOK, status)
			require.EqualValues(t, 6, hits.Load())
			require.Zero(t, blocked.Load())
			var admitted model.ZTAPIWorkbenchTask
			require.NoError(t, db.Where("id = ?", task).Take(&admitted).Error)
			require.Empty(t, admitted.PilotBatchID)
			require.EqualValues(t, 500000, admitted.LimitQuota)
			unused := reserve(task, wire)
			drained := httptest.NewServer(betaDrain)
			defer drained.Close()
			apiOrigin = drained.URL
			rec := performZTAPIRouterRequest(betaDrain, "GET", "/.well-known/ztapi-workbench", "", "", "127.0.0.1:1100")
			require.Contains(t, rec.Body.String(), `"dispatch":"locked"`)
			status, _, _ = post(path, task, unused, wire)
			require.Equal(t, http.StatusServiceUnavailable, status)
			status, _, _ = post("/__workbench_budget/release", task, unused, fmt.Sprintf(`{"task":%q,"hold":%q}`, task, unused))
			require.Equal(t, http.StatusOK, status)
			require.EqualValues(t, 6, hits.Load())
			return
		}
		require.Equal(t, http.StatusTooManyRequests, status)
		if convertedMessages {
			require.EqualValues(t, 5, hits.Load())
		} else {
			require.EqualValues(t, 2, hits.Load())
		}
		require.Zero(t, blocked.Load())
		return
	}
	var debit, exactQuota int64
	reserve := func(task, request, body string) (int, string) {
		reserveBody := fmt.Sprintf(`{"task":%q,"request":%q,"model":%q,"legs":[{"stage":"main","wire":%q}]}`, task, request, public, body)
		status, _, raw := post("/__workbench_budget/reserve", task, request, reserveBody)
		if status != 200 {
			return status, raw
		}
		var proof struct{ Holds []struct{ ID string } }
		require.NoError(t, json.Unmarshal([]byte(raw), &proof))
		require.Len(t, proof.Holds, 1)
		return status, proof.Holds[0].ID
	}
	if routeUnavailable {
		const endpoint = "/__workbench_budget/responses"
		task := uuid.NewString()
		wire := fmt.Sprintf(`{"model":%q,"input":"exact synthetic wire","stream":true,"store":false,"max_output_tokens":1024}`, public)
		status, hold := reserve(task, uuid.NewString(), wire)
		require.Equal(t, http.StatusOK, status, hold)
		var row model.ZTAPIRequestSettlement
		require.NoError(t, db.Where("operation_id = ?", hold).Take(&row).Error)
		require.Equal(t, model.ZTAPISettlementReserved, row.Status)
		var reservedUser model.User
		require.NoError(t, db.First(&reservedUser, user.Id).Error)
		status, headers, _ := post(endpoint, task, hold, strings.Replace(wire, "exact", "wrong", 1))
		require.Equal(t, http.StatusConflict, status)
		require.Empty(t, headers.Get("X-ZTAPI-Workbench-Dispatched"))
		status, headers, _ = post(endpoint, task, hold, wire)
		require.Equal(t, http.StatusServiceUnavailable, status)
		require.Equal(t, hold, headers.Get("X-ZTAPI-Budget-Hold"))
		require.Equal(t, "false", headers.Get("X-ZTAPI-Workbench-Dispatched"))
		require.Equal(t, "route-unavailable", headers.Get("X-ZTAPI-Workbench-Error"))
		status, headers, _ = post(endpoint, task, hold, wire)
		require.Equal(t, http.StatusConflict, status)
		require.Empty(t, headers.Get("X-ZTAPI-Workbench-Dispatched"))
		require.NoError(t, db.Where("operation_id = ?", hold).Take(&row).Error)
		require.Equal(t, model.ZTAPISettlementReleased, row.Status)
		require.False(t, row.Dispatched)
		var attempts, refunds int64
		require.NoError(t, db.Model(&model.ZTAPIRequestAttempt{}).Where("settlement_id = ?", row.ID).Count(&attempts).Error)
		require.Zero(t, attempts)
		require.NoError(t, db.Model(&model.BalanceLedger{}).Where("request_id = ? AND source_type = ?", row.RequestID, model.BalanceLedgerSourceBillingRefund).Count(&refunds).Error)
		require.EqualValues(t, 1, refunds)
		var refundedUser model.User
		require.NoError(t, db.First(&refundedUser, user.Id).Error)
		require.EqualValues(t, int64(reservedUser.Quota)+row.ReservedQuota, refundedUser.Quota)
		require.Zero(t, hits.Load())
		require.Zero(t, blocked.Load())
		return
	}
	if jointKimi {
		const endpoint = "/__workbench_budget/responses"
		task := uuid.NewString()
		wire := kimiWire(public)
		tampered := strings.Replace(wire, "r36-tool-fixture", "tampered", 1)
		status, _, _ := post(endpoint, task, uuid.NewString(), wire)
		require.Equal(t, http.StatusConflict, status)
		status, _ = reserve(task, uuid.NewString(), strings.Replace(wire, `"type":"function"`, `"type":"web_search"`, 1))
		require.Equal(t, http.StatusBadRequest, status)
		status, _ = reserve(task, uuid.NewString(), tampered)
		require.Equal(t, http.StatusBadRequest, status)
		require.NoError(t, db.Model(&user).Update("quota", 0).Error)
		status, _ = reserve(task, uuid.NewString(), wire)
		require.Equal(t, http.StatusPaymentRequired, status)
		require.NoError(t, db.Model(&user).Update("quota", 1000000).Error)
		require.Zero(t, hits.Load())
		request := uuid.NewString()
		code, hold := reserve(task, request, wire)
		require.Equal(t, http.StatusOK, code, hold)
		code, replay := reserve(task, request, wire)
		require.Equal(t, http.StatusOK, code, replay)
		require.Equal(t, hold, replay)
		var row model.ZTAPIRequestSettlement
		require.NoError(t, db.Where("operation_id = ?", hold).Take(&row).Error)
		require.Equal(t, model.ZTAPISettlementReserved, row.Status)
		require.False(t, row.Dispatched)
		status, _, _ = post(endpoint, task, hold, tampered)
		require.Equal(t, http.StatusConflict, status)
		require.Zero(t, hits.Load())
		status, _, raw := post(endpoint, task, hold, wire)
		require.Equal(t, http.StatusOK, status, raw)
		require.Contains(t, raw, `"call_id":"call_r36_next"`)
		require.Contains(t, raw, "event: response.completed")
		status, _, _ = post(endpoint, task, hold, wire)
		require.Equal(t, http.StatusConflict, status)
		require.EqualValues(t, 1, hits.Load())
		require.NoError(t, db.First(&row, row.ID).Error)
		require.Equal(t, model.ZTAPISettlementSettled, row.Status)
		require.Positive(t, row.ChargedQuota)
		require.LessOrEqual(t, row.ChargedQuota, row.InitialReservedQuota)
		var attempts []model.ZTAPIRequestAttempt
		require.NoError(t, db.Find(&attempts).Error)
		require.Len(t, attempts, 1)
		require.Equal(t, row.ID, attempts[0].SettlementID)
		require.Equal(t, 2, attempts[0].ChannelID)
		require.Equal(t, upstreamPath, attempts[0].Protocol)
		require.Equal(t, supplierID(1), attempts[0].UpstreamRequestID)
		var ledger []model.BalanceLedger
		require.NoError(t, db.Where("request_id = ?", hold).Find(&ledger).Error)
		require.Len(t, ledger, 2)
		require.ElementsMatch(t, []string{model.BalanceLedgerSourceUsageReservation, model.BalanceLedgerSourceUsageSettlement}, []string{ledger[0].SourceType, ledger[1].SourceType})
		require.NoError(t, db.First(&user, user.Id).Error)
		require.NoError(t, db.First(&key, key.Id).Error)
		require.EqualValues(t, 1000000-row.ChargedQuota, user.Quota)
		require.EqualValues(t, int64(initialKeyQuota)-row.ChargedQuota, key.RemainQuota)
		require.Zero(t, blocked.Load())
		return
	}
	if pilotMode != "" {
		const path = "/__workbench_budget/responses"
		body := fmt.Sprintf(`{"model":%q,"input":[{"role":"user","content":"cap fixture"}],"stream":true,"store":false,"max_output_tokens":1024}`, public)
		want := 14
		if pilotMode == "pilot-cash" {
			before := user.Quota
			code, raw := reserve(uuid.NewString(), uuid.NewString(), body)
			require.Equal(t, http.StatusPaymentRequired, code, raw)
			var fresh model.User
			require.NoError(t, db.First(&fresh, user.Id).Error)
			require.Equal(t, before, fresh.Quota)
			require.Zero(t, hits.Load())
			var attempts int64
			require.NoError(t, db.Model(&model.ZTAPIRequestAttempt{}).Count(&attempts).Error)
			require.Zero(t, attempts)
			return
		}
		for i := 0; i < want-1; i++ {
			task, request := uuid.NewString(), uuid.NewString()
			wire := body
			if i == 0 {
				wire = strings.Replace(body, "cap fixture", "cap fixture truncate", 1)
			}
			code, hold := reserve(task, request, wire)
			require.Equal(t, 200, code, hold)
			code, _, raw := post(path, task, hold, wire)
			if i == 0 {
				require.Equal(t, http.StatusBadGateway, code, raw)
				code, _, _ = post(path, task, hold, wire)
				require.Equal(t, 409, code)
			} else {
				require.Equal(t, 200, code, raw)
			}
		}
		type pilotBid struct{ task, hold string }
		var bids []pilotBid
		for range 3 {
			task := uuid.NewString()
			code, hold := reserve(task, uuid.NewString(), body)
			require.Equal(t, 200, code, hold)
			bids = append(bids, pilotBid{task, hold})
		}
		codes := make(chan int, len(bids))
		for _, bid := range bids {
			go func() {
				req, err := http.NewRequest("POST", apiOrigin+path, strings.NewReader(body))
				if err != nil {
					codes <- 0
					return
				}
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer "+secret)
				req.Header.Set("X-ZTAPI-Task", bid.task)
				req.Header.Set("X-ZTAPI-Hold", bid.hold)
				resp, err := api.Client().Do(req)
				if err != nil {
					codes <- 0
					return
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				_ = resp.Body.Close()
				codes <- resp.StatusCode
			}()
		}
		require.ElementsMatch(t, []int{http.StatusOK, http.StatusTooManyRequests, http.StatusTooManyRequests},
			[]int{<-codes, <-codes, <-codes})
		// Remount the pilot from the same configuration: its limits survive a restart.
		restarted := gin.New()
		restarted.Use(middleware.RequestId(), middleware.I18n(), middleware.BodyStorageCleanup())
		SetRouter(restarted, ThemeAssets{})
		api := httptest.NewServer(restarted)
		defer api.Close()
		apiOrigin = api.URL
		task, request := uuid.NewString(), uuid.NewString()
		code, hold := reserve(task, request, body)
		require.Equal(t, 200, code, hold)
		code, headers, raw := post(path, task, hold, body)
		require.Equal(t, http.StatusTooManyRequests, code, raw)
		require.Equal(t, "pilot-limit", headers.Get("X-ZTAPI-Workbench-Error"))
		require.EqualValues(t, want, hits.Load())
		require.Zero(t, blocked.Load())
		var row model.ZTAPIRequestSettlement
		require.NoError(t, db.Where("operation_id = ?", hold).Take(&row).Error)
		require.False(t, row.Dispatched)
		var attempts int64
		require.NoError(t, db.Model(&model.ZTAPIRequestAttempt{}).Count(&attempts).Error)
		require.EqualValues(t, want, attempts)
		var batch model.ZTAPIWorkbenchPilotSpend
		require.NoError(t, db.Where("id = ?", pilotConfig.BatchID).Take(&batch).Error)
		var claims []struct {
			SettlementID uint  `json:"settlement_id"`
			ReserveQuota int64 `json:"reserve_quota"`
		}
		require.NoError(t, json.Unmarshal([]byte(batch.ClaimsJSON), &claims))
		require.Len(t, claims, want)
		for _, claim := range claims {
			var settlement model.ZTAPIRequestSettlement
			require.NoError(t, db.First(&settlement, claim.SettlementID).Error)
			require.Equal(t, settlement.ReservedQuota, claim.ReserveQuota)
			var attempt model.ZTAPIRequestAttempt
			require.NoError(t, db.Where("settlement_id = ?", claim.SettlementID).Take(&attempt).Error)
			require.Equal(t, channel.Id, attempt.ChannelID)
		}
		var fresh model.User
		require.NoError(t, db.First(&fresh, user.Id).Error)
		limit, ok := model.ZTAPIWorkbenchPilotWalletQuota(pilotConfig.BudgetNanoU)
		require.True(t, ok)
		require.LessOrEqual(t, int64(user.Quota-fresh.Quota), limit)
		t.Logf("upstream hits=%d, platform wallet debit including holds=%d quota", want, user.Quota-fresh.Quota)
		return
	}
	if wideTask {
		task, request := uuid.NewString(), uuid.NewString()
		wire := fmt.Sprintf(`{"model":%q,"input":[{"role":"user","content":%q}],"stream":true,"store":false,"max_output_tokens":2048}`, public, strings.Repeat("x", 44373))
		code, hold := reserve(task, request, wire)
		require.Equal(t, 200, code, hold)
		var row model.ZTAPIRequestSettlement
		require.NoError(t, db.Where("operation_id = ?", hold).Take(&row).Error)
		// The actual wire includes the JSON envelope in addition to the prompt bytes.
		require.EqualValues(t, 880992, row.ReservedQuota)
		require.False(t, row.Dispatched)
		code, second := reserve(task, request, wire)
		require.Equal(t, 200, code)
		require.Equal(t, hold, second)
		before := hits.Load()
		status, response, raw := post("/__workbench_budget/responses", task, hold, wire)
		require.Equal(t, 200, status, raw)
		require.Equal(t, hold, response.Get("X-ZTAPI-Budget-Hold"))
		require.NoError(t, db.First(&row, row.ID).Error)
		require.Equal(t, model.ZTAPISettlementSettled, row.Status)
		require.True(t, row.Dispatched)
		require.Positive(t, row.ChargedQuota)
		require.Less(t, row.ChargedQuota, row.ReservedQuota)
		status, _, _ = post("/__workbench_budget/responses", task, hold, wire)
		require.Equal(t, 409, status)
		require.Equal(t, before+1, hits.Load())
		var owner model.User
		var savedKey model.Token
		require.NoError(t, db.First(&owner, user.Id).Error)
		require.NoError(t, db.First(&savedKey, key.Id).Error)
		require.EqualValues(t, row.ChargedQuota, user.Quota-owner.Quota)
		require.EqualValues(t, row.ChargedQuota, initialKeyQuota-savedKey.RemainQuota)
		var ledger []model.BalanceLedger
		require.NoError(t, db.Where("request_id = ?", hold).Order("id").Find(&ledger).Error)
		require.Len(t, ledger, 2)
		require.EqualValues(t, -row.ReservedQuota, ledger[0].Delta)
		require.EqualValues(t, row.ReservedQuota-row.ChargedQuota, ledger[1].Delta)
		return
	}
	if source == "claude-fable-5" {
		t.Run("reject-oversized-reservation-with-funded-wallet", func(t *testing.T) {
			var beforeUser, afterUser model.User
			var beforeKey, afterKey model.Token
			require.NoError(t, db.First(&beforeUser, user.Id).Error)
			require.NoError(t, db.First(&beforeKey, key.Id).Error)
			require.Greater(t, beforeUser.Quota, 878745)
			require.Equal(t, 500000, beforeKey.RemainQuota)
			task, request := uuid.NewString(), uuid.NewString()
			body := fmt.Sprintf(`{"model":%q,"input":[{"role":"user","content":%q}],"stream":true,"store":false,"max_output_tokens":2048}`, public, strings.Repeat("x", 44373))
			beforeHits := hits.Load()
			var beforeLedger, afterLedger, rows int64
			require.NoError(t, db.Model(&model.BalanceLedger{}).Count(&beforeLedger).Error)
			for range 2 {
				reserveBody := fmt.Sprintf(`{"task":%q,"request":%q,"model":%q,"legs":[{"stage":"main","wire":%q}]}`, task, request, public, body)
				code, headers, raw := post("/__workbench_budget/reserve", task, request, reserveBody)
				require.Equal(t, http.StatusPaymentRequired, code, raw)
				require.Equal(t, "task-limit", headers.Get("X-ZTAPI-Workbench-Error"))
			}
			require.NoError(t, db.First(&afterUser, user.Id).Error)
			require.NoError(t, db.First(&afterKey, key.Id).Error)
			require.Equal(t, beforeUser.Quota, afterUser.Quota)
			require.Equal(t, beforeKey.RemainQuota, afterKey.RemainQuota)
			require.NoError(t, db.Model(&model.ZTAPIRequestSettlement{}).Where("workbench_task_id = ?", task).Count(&rows).Error)
			require.Zero(t, rows)
			require.NoError(t, db.Model(&model.BalanceLedger{}).Count(&afterLedger).Error)
			require.Equal(t, beforeLedger, afterLedger)
			require.Equal(t, beforeHits, hits.Load())
		})
	}
	const relayPath = "/__workbench_budget/responses"
	snapshotReleased := false
	validationInputs := []string{"complete", "truncate"}
	if proofScenario != "" {
		// The proof is its own purchase-authorized batch, not shared with smoke-check traffic.
		validationInputs = nil
	}
	for _, input := range validationInputs {
		task, request := uuid.NewString(), uuid.NewString()
		body := fmt.Sprintf(`{"model":%q,"input":[{"role":"user","content":%q}],"stream":true,"store":false,"max_output_tokens":1024}`, public, input)
		code, hold := reserve(task, request, body)
		require.Equal(t, 200, code, hold)
		code, duplicate := reserve(task, request, body)
		require.Equal(t, 200, code, duplicate)
		require.Equal(t, hold, duplicate)
		code, _ = reserve(task, request, strings.Replace(body, input, "changed", 1))
		require.Equal(t, 409, code)
		status, _, _ := post(relayPath, task, hold, strings.Replace(body, input, "changed", 1))
		require.Equal(t, 409, status)
		if upstreamPrefix == "" {
			want := model.ErrZTAPISettlementInvalid
			if pilotConfig != nil {
				// A claim without the bound pilot batch fails before protocol validation.
				want = model.ErrZTAPISettlementConflict
			}
			_, err := model.ClaimZTAPIWorkbenchNativeAttempt(task, user.Id, key.Id, hold, channel.Id,
				common.HashZTAPIKey(channel.Key), "/hub/v1/responses")
			require.ErrorIs(t, err, want)
		}
		before := hits.Load()
		status, headers, raw := post(relayPath, task, hold, body)
		var row model.ZTAPIRequestSettlement
		require.NoError(t, db.Where("operation_id = ?", hold).Take(&row).Error)
		if input == "complete" {
			require.Equal(t, 200, status, raw)
			require.Equal(t, hold, headers.Get("X-ZTAPI-Budget-Hold"))
			require.Contains(t, raw, "event: response.completed")
			require.Equal(t, model.ZTAPISettlementSettled, row.Status)
			require.Positive(t, row.ChargedQuota)
			exactQuota = row.InitialReservedQuota
			debit += row.ChargedQuota
		} else {
			require.Equal(t, 502, status, raw)
			require.Empty(t, headers.Get("X-ZTAPI-Budget-Hold"))
			require.Equal(t, model.ZTAPISettlementPending, row.Status)
			require.Zero(t, row.ChargedQuota)
			debit += row.ReservedQuota
		}
		status, _, _ = post(relayPath, task, hold, body)
		require.Equal(t, 409, status)
		require.Equal(t, before+1, hits.Load())
		var attempts, reservations, settlements int64
		require.NoError(t, db.Model(&model.ZTAPIRequestAttempt{}).Where("settlement_id = ?", row.ID).Count(&attempts).Error)
		require.NoError(t, db.Model(&model.BalanceLedger{}).Where("request_id = ? AND source_type = ?", hold, model.BalanceLedgerSourceUsageReservation).Count(&reservations).Error)
		require.NoError(t, db.Model(&model.BalanceLedger{}).Where("request_id = ? AND source_type = ?", hold, model.BalanceLedgerSourceUsageSettlement).Count(&settlements).Error)
		require.EqualValues(t, 1, attempts)
		require.EqualValues(t, 1, reservations)
		if input == "complete" {
			require.EqualValues(t, 1, settlements)
			var attempt model.ZTAPIRequestAttempt
			require.NoError(t, db.Where("settlement_id = ?", row.ID).Take(&attempt).Error)
			require.Equal(t, channel.Id, attempt.ChannelID)
			require.Equal(t, upstreamPath, attempt.Protocol)
			require.Equal(t, supplierID(1), attempt.UpstreamRequestID)
			if xcloudReceipt {
				require.NotEqual(t, attempt.UpstreamRequestID, headers.Get(common.RequestIdKey))
			}
			require.Equal(t, 200, attempt.HTTPStatus)
			if accountFlow {
				t.Run("reconcile-snapshot", func(t *testing.T) {
					code, releasedHold := reserve(task, uuid.NewString(), body)
					require.Equal(t, 200, code, releasedHold)
					code, _, release := post("/__workbench_budget/release", task, releasedHold, fmt.Sprintf(`{"task":%q,"hold":%q}`, task, releasedHold))
					require.Equal(t, 200, code, release)
					require.Contains(t, release, `"released":true`)
					snapshotReleased = true
					snapshotDir := filepath.Join(t.TempDir(), "r37-acceptance-router-fixture")
					require.NoError(t, os.Mkdir(snapshotDir, 0700))
					snapshot := filepath.Join(snapshotDir, "acceptance.db")
					require.NoError(t, db.Exec("VACUUM INTO ?", filepath.ToSlash(snapshot)).Error)
					identity := map[string]any{"channelId": channel.Id, "supplier": "synthetic", "group": "default", "model": supplierModel, "unit": "fixture-credits"}
					receipt := map[string]any{"upstreamRequestId": attempt.UpstreamRequestID, "billId": "fixture-bill-1", "status": "actual", "charged": "0.00003",
						"usage": map[string]int{"input_tokens": 12, "output_tokens": 3, "cache_read": 0, "cache_write": 0, "cache_write_5m": 0, "cache_write_1h": 0}}
					for key, value := range identity {
						receipt[key] = value
					}
					raw, err := json.Marshal(map[string]any{"route": identity, "receipts": []any{receipt}})
					require.NoError(t, err)
					receiptFile := filepath.Join(snapshotDir, "synthetic-receipt.json")
					require.NoError(t, os.WriteFile(receiptFile, raw, 0600))
					auditor := os.Getenv("R37_RC10_TASK_AUDITOR")
					if xcloudNativeProof {
						require.NotEmpty(t, auditor, "RC18 requires the single-receipt snapshot audit too")
					}
					if auditor == "" {
						t.Skip("requires the desktop acceptance receipt auditor")
					}
					cmd := exec.Command("node", "--no-warnings", auditor, snapshot, task, receiptFile)
					output, err := cmd.CombinedOutput()
					if err != nil {
						var tables []string
						require.NoError(t, db.Raw("SELECT name FROM sqlite_schema WHERE type='table'").Scan(&tables).Error)
						t.Logf("fixture tables: %v", tables)
					}
					require.NoError(t, err, "%s", output)
					var audit struct {
						Reconciled          bool
						GatewayChargedQuota int64
						Rows                []struct{ RequestID, Status string }
					}
					require.NoError(t, json.Unmarshal(output, &audit))
					require.True(t, audit.Reconciled)
					require.Equal(t, row.ChargedQuota, audit.GatewayChargedQuota)
					require.Len(t, audit.Rows, 2)
					require.Equal(t, "matched", audit.Rows[0].Status)
					require.Equal(t, releasedHold, audit.Rows[1].RequestID)
					require.Equal(t, "released_undispatched", audit.Rows[1].Status)
				})
			}
		} else {
			require.Zero(t, settlements)
		}
	}
	wantRows := len(validationInputs)
	if snapshotReleased {
		wantRows++
	}
	if !chat {
		task := uuid.NewString()
		tooSmall := fmt.Sprintf(`{"model":%q,"input":[{"role":"user","content":"output-floor"}],"stream":true,"store":false,"max_output_tokens":8}`, public)
		code, hold := reserve(task, uuid.NewString(), tooSmall)
		require.Equal(t, 200, code, hold)
		status, _, raw := post(relayPath, task, hold, tooSmall)
		require.Equal(t, 402, status, raw)
		var unclaimed model.ZTAPIRequestSettlement
		require.NoError(t, db.Where("operation_id = ?", hold).Take(&unclaimed).Error)
		require.False(t, unclaimed.Dispatched)
		status, _, raw = post("/__workbench_budget/release", task, hold, fmt.Sprintf(`{"task":%q,"hold":%q}`, task, hold))
		require.Equal(t, 200, status, raw)
		wantRows++
	}
	wantHits := int32(len(validationInputs))
	require.Equal(t, wantHits, hits.Load())
	node, err := exec.LookPath("node")
	require.NoError(t, err, "R36 client/server probe requires Node")
	if probePath := os.Getenv("R37_BUDGET_CONTRACT_PROBE"); probePath != "" && proofScenario == "" {
		probe := exec.Command(node, "--no-warnings", probePath)
		probe.Env = append(probe.Environ(), "R36_LOOPBACK_ORIGIN="+apiOrigin, "R36_LOOPBACK_KEY="+secret, "R36_LOOPBACK_MODEL="+public)
		proof, err := probe.CombinedOutput()
		require.NoError(t, err, "%s", proof)
		var paired []string
		require.NoError(t, json.Unmarshal(proof, &paired))
		require.Len(t, paired, 4)
		for _, hold := range paired {
			var row model.ZTAPIRequestSettlement
			require.NoError(t, db.Where("operation_id = ?", hold).Take(&row).Error)
			require.Equal(t, model.ZTAPISettlementSettled, row.Status)
			require.NotEmpty(t, row.WorkbenchBodySHA256)
			require.Equal(t, 1, row.FinalAttempt)
			debit += row.ChargedQuota
		}
		wantRows += len(paired)
		wantHits += int32(len(paired))
	}
	require.Equal(t, wantHits, hits.Load())
	var count int64
	require.NoError(t, db.Model(&model.ZTAPIRequestSettlement{}).Count(&count).Error)
	require.EqualValues(t, wantRows, count)
	require.NoError(t, db.First(&user, user.Id).Error)
	require.NoError(t, db.First(&key, key.Id).Error)
	require.EqualValues(t, 1000000-debit, user.Quota)
	require.EqualValues(t, int64(initialKeyQuota)-debit, key.RemainQuota)
	if proofScenario == "" {
		require.NoError(t, db.Model(&key).Update("remain_quota", exactQuota).Error)
		exactTask, exactRequest := uuid.NewString(), uuid.NewString()
		exactBody := fmt.Sprintf(`{"model":%q,"input":[{"role":"user","content":"complete"}],"stream":true,"store":false,"max_output_tokens":1024}`, public)
		code, exactHold := reserve(exactTask, exactRequest, exactBody)
		require.Equal(t, 200, code, exactHold)
		require.NoError(t, db.First(&key, key.Id).Error)
		require.Zero(t, key.RemainQuota)
		require.Equal(t, common.TokenStatusExhausted, key.Status)
		code, replay := reserve(exactTask, exactRequest, exactBody)
		require.Equal(t, 200, code, replay)
		require.Equal(t, exactHold, replay)
		code, _ = reserve(exactTask, uuid.NewString(), exactBody)
		require.Equal(t, 402, code)
		code, _, raw := post(relayPath, exactTask, exactHold, exactBody)
		require.Equal(t, 200, code, raw)
		require.Equal(t, wantHits+1, hits.Load())
	}
	require.Zero(t, blocked.Load())
	if accountFlow && proofScenario == "" {
		t.Run("r37-full-flow", func(t *testing.T) {
			require.NoError(t, db.First(&key, key.Id).Error)
			previousKeyQuota := key.RemainQuota
			require.NoError(t, db.First(&user, user.Id).Error)
			walletBefore := user.Quota
			start := hits.Load()
			script := os.Getenv("R37_NATIVE_QA_FLOW")
			if source == "claude-fable-5" {
				script = os.Getenv("R37_FABLE_QA_FLOW")
			}
			if script == "" {
				t.Skip("requires the desktop native-flow fixture")
			}
			cmd := exec.Command(node, "--no-warnings", script)
			cmd.Env = append(cmd.Environ(), "R36_LOOPBACK_ORIGIN="+apiOrigin, "R36_LOOPBACK_MODEL="+public, "R37_QA_ROUTE_MODE="+mode)
			output, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", output)
			var proof struct {
				Task                    string
				Main, Child, Checkpoint int
				Grants                  []int64
				WalletDebited           int64
			}
			require.NoError(t, json.Unmarshal(output, &proof))
			mainSteps, checkpoints := 7, 1
			if source == "claude-fable-5" {
				// The earlier checkpoint changes when the mock chooses to finish reading.
				mainSteps, checkpoints = 6, 2
			}
			require.Equal(t, mainSteps, proof.Main)
			require.Equal(t, 2, proof.Child)
			require.Equal(t, checkpoints, proof.Checkpoint)
			var rows []model.ZTAPIRequestSettlement
			require.NoError(t, db.Where("workbench_task_id = ?", proof.Task).Find(&rows).Error)
			require.Len(t, rows, proof.Main+proof.Child+proof.Checkpoint)
			require.EqualValues(t, len(rows), hits.Load()-start)
			var total int64
			childCount := 0
			byKey := make(map[int]int64)
			childByKey := make(map[int]int)
			var outbound []outboundSize
			for _, row := range rows {
				require.NotEqual(t, key.Id, row.TokenID)
				require.Equal(t, model.ZTAPISettlementSettled, row.Status)
				require.True(t, row.Dispatched)
				require.Equal(t, 1, row.FinalAttempt)
				require.Positive(t, row.ChargedQuota)
				require.Equal(t, row.ChargedQuota, row.TokenChargedQuota)
				require.LessOrEqual(t, row.ChargedQuota, row.ReservedQuota)
				var attempt model.ZTAPIRequestAttempt
				require.NoError(t, db.Where("settlement_id = ?", row.ID).Take(&attempt).Error)
				measurement, ok := measured.Load(attempt.UpstreamRequestID)
				require.True(t, ok, "wire size must be bound to the recorded supplier attempt")
				wire := measurement.(outboundSize)
				require.Positive(t, wire.Bytes)
				require.Positive(t, wire.MaxOutput)
				require.LessOrEqual(t, wire.Bytes, row.WorkbenchOutboundMax)
				require.LessOrEqual(t, wire.MaxOutput, row.WorkbenchOutputMax)
				outbound = append(outbound, wire)
				var ledger []model.BalanceLedger
				require.NoError(t, db.Where("request_id = ? AND user_id = ?", row.RequestID, user.Id).Order("id").Find(&ledger).Error)
				require.Len(t, ledger, 2)
				require.Equal(t, model.BalanceLedgerSourceUsageReservation, ledger[0].SourceType)
				require.EqualValues(t, -row.ReservedQuota, ledger[0].Delta)
				require.Equal(t, model.BalanceLedgerSourceUsageSettlement, ledger[1].SourceType)
				require.EqualValues(t, row.ReservedQuota-row.ChargedQuota, ledger[1].Delta)
				if row.WorkbenchStage == "child" {
					childCount++
					childByKey[row.TokenID]++
				}
				total += row.ChargedQuota
				byKey[row.TokenID] += row.ChargedQuota
			}
			require.Equal(t, 2, childCount)
			var taskKeys []model.Token
			require.NoError(t, db.Unscoped().Where("user_id = ? AND id <> ?", user.Id, key.Id).Order("id").Find(&taskKeys).Error)
			require.Len(t, taskKeys, 2, "one key before pause and one after resume")
			require.Len(t, byKey, 2)
			require.Len(t, proof.Grants, 2)
			require.EqualValues(t, min(int64(walletBefore), int64(500000)), proof.Grants[0])
			for i, taskKey := range taskKeys {
				charged := byKey[taskKey.Id]
				require.Positive(t, charged)
				require.Equal(t, 1, childByKey[taskKey.Id])
				require.True(t, taskKey.DeletedAt.Valid, "client must revoke the temporary key")
				require.False(t, taskKey.UnlimitedQuota)
				require.True(t, taskKey.ModelLimitsEnabled)
				require.Equal(t, public, taskKey.ModelLimits)
				require.EqualValues(t, proof.Grants[i]-charged, taskKey.RemainQuota)
				require.EqualValues(t, charged, taskKey.UsedQuota)
			}
			require.Equal(t, total, proof.WalletDebited)
			require.NoError(t, db.First(&key, key.Id).Error)
			require.Equal(t, previousKeyQuota, key.RemainQuota)
			require.NoError(t, db.First(&user, user.Id).Error)
			require.EqualValues(t, int64(walletBefore)-total, user.Quota)
			t.Logf("R37 mock full-flow: main=%d child=%d compaction=%d dispatched=%d charged_quota=%d", proof.Main, proof.Child, proof.Checkpoint, len(rows), total)
			if mode == "acceptance" && source == "claude-sonnet-5" {
				t.Logf("R37 Sonnet supplier-wire measurements (bytes, maximum output tokens): %v", outbound)
			}
		})
	}
	if mode == "acceptance" && source == "claude-sonnet-5" {
		t.Run("r37-short-preflight-refusal", func(t *testing.T) {
			require.NoError(t, db.First(&user, user.Id).Error)
			walletBefore := user.Quota
			start := hits.Load()
			probeNode := node
			if app := os.Getenv("R37_QA_APP_ROOT"); app != "" && os.PathSeparator == '\\' {
				probeNode = filepath.Join(app, "bin", "runtime", "node.exe")
			}
			shortProbe := os.Getenv("R37_SHORT_REFUSAL_PROBE")
			if shortProbe == "" {
				t.Skip("requires the desktop refusal fixture")
			}
			probe := exec.Command(probeNode, shortProbe)
			probe.Env = append(probe.Environ(), "R36_LOOPBACK_ORIGIN="+apiOrigin, "R36_LOOPBACK_MODEL="+public)
			output, err := probe.CombinedOutput()
			require.NoError(t, err, "%s", output)
			var task string
			require.NoError(t, json.Unmarshal(output, &task))
			var row model.ZTAPIRequestSettlement
			require.NoError(t, db.Where("workbench_task_id = ?", task).Take(&row).Error)
			require.Equal(t, model.ZTAPISettlementReleased, row.Status)
			require.False(t, row.Dispatched)
			require.Zero(t, row.ChargedQuota)
			var attempts, reversals int64
			require.NoError(t, db.Model(&model.ZTAPIRequestAttempt{}).Where("settlement_id = ?", row.ID).Count(&attempts).Error)
			require.NoError(t, db.Model(&model.BalanceLedger{}).Where("request_id = ? AND source_type = ? AND delta = ?", row.RequestID, model.BalanceLedgerSourceBillingRefund, row.ReservedQuota).Count(&reversals).Error)
			require.Zero(t, attempts)
			require.EqualValues(t, 1, reversals)
			require.Equal(t, start, hits.Load())
			require.NoError(t, db.First(&user, user.Id).Error)
			require.Equal(t, walletBefore, user.Quota)
		})
	}
	if rc10Proof || mode == "acceptance" && (source == "claude-sonnet-5" || source == "gpt-6.1-sol") {
		for _, scenario := range []struct {
			name, mode  string
			checkpoints int
		}{
			{"r37-short-native-acceptance", "short", 0},
			{"r37-long-native-acceptance", "long", 1},
		} {
			if proofScenario != "" && scenario.mode != proofScenario {
				continue
			}
			t.Run(scenario.name, func(t *testing.T) {
				app := os.Getenv("R37_QA_APP_ROOT")
				if app == "" || os.PathSeparator != '\\' {
					if rc10Proof {
						t.Fatal("requires the sealed Windows candidate and native sandbox")
					}
					t.Skip("requires extracted Windows candidate and native sandbox")
				}
				const password = "r37-local-0123456789abcdef0123456789abcdef"
				hash, err := service.HashZTAPIPassword(password)
				require.NoError(t, err)
				username, quota := "r37-sonnet-qa", 250000
				if source == "gpt-6.1-sol" {
					username = "r37-gpt-qa"
				}
				runner := filepath.Join("..", "..", "verify-r37-sonnet-task.mjs")
				auditor := filepath.Join("..", "..", "reconcile-acceptance.mjs")
				if fixtureRunner, fixtureAuditor := os.Getenv("R37_QA_LEGACY_RUNNER"), os.Getenv("R37_QA_LEGACY_AUDITOR"); fixtureRunner != "" || fixtureAuditor != "" {
					require.True(t, filepath.IsAbs(fixtureRunner) && filepath.IsAbs(fixtureAuditor))
					runner, auditor = fixtureRunner, fixtureAuditor
				}
				if rc10Proof {
					runner, auditor = os.Getenv("R37_RC10_TASK_RUNNER"), os.Getenv("R37_RC10_TASK_AUDITOR")
					if xcloudReceipt {
						runner, auditor = os.Getenv("R37_RC18_TASK_RUNNER"), os.Getenv("R37_RC18_TASK_AUDITOR")
					}
					require.True(t, filepath.IsAbs(runner) && filepath.IsAbs(auditor))
					if source == "claude-fable-5" {
						username, quota = "r37-fable-qa", 500000
					} else if source == "glm-5.3" {
						username = "r37-glm-qa"
					}
				}
				require.NoError(t, db.Model(&user).Updates(map[string]any{"username": username, "password": hash, "quota": quota}).Error)
				state := filepath.Join(t.TempDir(), "r37-acceptance-"+scenario.mode+"-fixture")
				require.NoError(t, os.Mkdir(state, 0700))
				ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
				defer cancel()
				args := []string{runner, app, state, apiOrigin, scenario.mode, public}
				if firstPartyProof {
					args = append(args, "first-party-loopback")
				}
				cmd := exec.CommandContext(ctx, filepath.Join(app, "bin", "runtime", "node.exe"), args...)
				cmd.Stdin = strings.NewReader(password)
				output, err := cmd.CombinedOutput()
				require.NoError(t, err, "%s", output)
				var proof struct {
					TaskID, Status, Model, Protocol   string
					Main, Child, Checkpoint, Tests    int
					TestExitCodes                     []int
					Review, ApprovedWriteback, Logout bool
				}
				require.NoError(t, json.Unmarshal(output, &proof))
				require.Equal(t, "task_passed", proof.Status)
				require.Equal(t, public, proof.Model)
				if firstPartyProof {
					require.Equal(t, "first-party-loopback", proof.Protocol)
				}
				require.True(t, proof.Review && proof.ApprovedWriteback && proof.Logout)
				require.Equal(t, 2, proof.Child)
				require.Equal(t, 1, proof.Tests)
				require.Equal(t, []int{0}, proof.TestExitCodes)
				if rc10Proof && source == "claude-fable-5" && scenario.mode == "long" {
					require.Equal(t, 2, proof.Checkpoint)
				} else {
					require.Equal(t, scenario.checkpoints, proof.Checkpoint)
				}
				var rows []model.ZTAPIRequestSettlement
				require.NoError(t, db.Where("workbench_task_id = ?", proof.TaskID).Order("id").Find(&rows).Error)
				require.Len(t, rows, proof.Main+proof.Child+proof.Checkpoint)
				var outbound []outboundSize
				route := map[string]any{"channelId": channel.Id, "supplier": "synthetic", "group": "default", "model": supplierModel, "unit": "fixture-credits"}
				var receipts []map[string]any
				seenSupplierIDs := make(map[string]bool)
				for _, row := range rows {
					require.Equal(t, model.ZTAPISettlementSettled, row.Status)
					require.Equal(t, public, row.PublicModel)
					var attempts []model.ZTAPIRequestAttempt
					require.NoError(t, db.Where("settlement_id = ?", row.ID).Find(&attempts).Error)
					require.Len(t, attempts, 1)
					attempt := attempts[0]
					require.Equal(t, upstreamPath, attempt.Protocol)
					if xcloudReceipt {
						require.Equal(t, channel.Id, attempt.ChannelID)
						require.NotEmpty(t, attempt.UpstreamRequestID)
						require.False(t, seenSupplierIDs[attempt.UpstreamRequestID], "one supplier receipt per dispatch")
						seenSupplierIDs[attempt.UpstreamRequestID] = true
					}
					measurement, ok := measured.Load(attempt.UpstreamRequestID)
					require.True(t, ok)
					outbound = append(outbound, measurement.(outboundSize))
					receipt := map[string]any{"upstreamRequestId": attempt.UpstreamRequestID, "billId": attempt.UpstreamRequestID,
						"status": "actual", "charged": "0.00003", "usage": map[string]int{"input_tokens": 12, "output_tokens": 3,
							"cache_read": 0, "cache_write": 0, "cache_write_5m": 0, "cache_write_1h": 0}}
					for key, value := range route {
						receipt[key] = value
					}
					receipts = append(receipts, receipt)
				}
				snapshot := filepath.Join(state, "acceptance.db")
				require.NoError(t, db.Exec("VACUUM INTO ?", filepath.ToSlash(snapshot)).Error)
				receiptFile := filepath.Join(state, "synthetic-receipts.json")
				raw, err := json.Marshal(map[string]any{"route": route, "receipts": receipts})
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(receiptFile, raw, 0600))
				verify := exec.CommandContext(ctx, filepath.Join(app, "bin", "runtime", "node.exe"), "--no-warnings",
					auditor, snapshot, proof.TaskID, receiptFile,
					filepath.Join(state, "task-proof.json"), scenario.mode)
				audit, err := verify.CombinedOutput()
				require.NoError(t, err, "%s", audit)
				require.Contains(t, string(audit), `"passed": true`)
				if proofScenario != "" {
					var batch model.ZTAPIWorkbenchPilotSpend
					require.NoError(t, db.Where("id = ?", pilotConfig.BatchID).Take(&batch).Error)
					var claims []struct {
						ReserveQuota int64 `json:"reserve_quota"`
					}
					require.NoError(t, json.Unmarshal([]byte(batch.ClaimsJSON), &claims))
					require.Len(t, claims, len(rows))
					require.EqualValues(t, len(rows), hits.Load())
					var debitQuota int64
					for _, row := range rows {
						require.LessOrEqual(t, row.ChargedQuota, row.ReservedQuota)
						debitQuota += row.ChargedQuota
					}
					limit, ok := model.ZTAPIWorkbenchPilotWalletQuota(pilotConfig.BudgetNanoU)
					require.True(t, ok)
					require.LessOrEqual(t, debitQuota, limit)
					t.Logf("Fable %s cap proof: %d simulated dispatches, %d quota settled", scenario.mode, len(claims), debitQuota)
				}
				t.Logf("R37 %s %s native task wire (bytes, maximum output tokens): %v", public, scenario.mode, outbound)
			})
		}
	}
}
