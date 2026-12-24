package relay

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/claude"
	rc "github.com/QuantumNous/new-api/relay/common"
	mode "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/openaicompat"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const messagesStart = `{"type":"message_start","message":{"id":"msg_fixture","role":"assistant","usage":{"input_tokens":13,"output_tokens":1,"cache_read_input_tokens":5,"cache_creation_input_tokens":38,"cache_creation":{"ephemeral_5m_input_tokens":7,"ephemeral_1h_input_tokens":31}}}}`
const messagesEnd = `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4}}`
const messagesStop = `{"type":"message_stop"}`

func messagesFrames(events ...string) string {
	var b strings.Builder
	for _, e := range events {
		fmt.Fprintf(&b, "event: %s\ndata: %s\n\n", gjson.Get(e, "type").String(), e)
	}
	return b.String()
}

func messagesText() string {
	return messagesFrames(messagesStart,
		`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"one"}}`,
		`{"type":"ping"}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"two"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"opaque"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"OK"}}`,
		`{"type":"content_block_stop","index":1}`)
}

func messagesContext(t *testing.T, stream bool, channel int, models ...string) (*gin.Context, *rc.RelayInfo, *httptest.ResponseRecorder) {
	_, i, _ := guardClaudeRequest(t, "claude-sonnet-5-5", "{}")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	i.IsStream = stream
	i.SetEstimatePromptTokens(500)
	common.SetContextKey(c, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://www.xcloudtoken.com")
	s := i.ZTAPIPublicationSnapshot
	if channel == 14 {
		s.AllowedChannelIDs = []int{14}
		s.SourceModel = "claude-opus-5-5"
		if len(models) > 0 {
			s.SourceModel = models[0]
		}
		s.PublicName = types.ZTAPIQianxingPublicName(s.SourceModel)
		s.PricePolicy = ""
		s.QianxingCostSourceID = 5001
		i.OriginModelName = s.PublicName
		common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, "https://fast.qianxing.pro")
	}
	common.SetContextKey(c, constant.ContextKeyChannelId, channel)
	common.SetContextKey(c, constant.ContextKeyChannelKey, "offline-fixture")
	common.SetContextKey(c, constant.ContextKeyOriginalModel, s.SourceModel)
	body := fmt.Sprintf(`{"model":%q,"input":"hello","instructions":"brief","temperature":0.5,"top_p":0.5,"reasoning":{"effort":"medium"},"max_output_tokens":192,"stream":%t}`, s.PublicName, stream)
	if channel == 14 && stream {
		body = strings.Replace(body, `"reasoning":{"effort":"medium"}`, `"reasoning_effort":"medium"`, 1)
	}
	c.Request = httptest.NewRequest("POST", "/v1/responses", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")
	i.RequestURLPath = c.Request.URL.Path
	i.RelayMode = mode.RelayModeResponses
	i.RelayFormat = types.RelayFormatOpenAIResponses
	r, err := helper.GetAndValidateRequest(c, i.RelayFormat)
	require.NoError(t, err)
	i.Request = r
	i.InitChannelMeta(c)
	return c, i, rec
}

func TestResponsesClaudeMessagesTransport(t *testing.T) {
	for _, target := range []struct {
		channel int
		source  string
	}{{4, ""}, {14, "claude-opus-5-5"}, {14, "claude-opus-5-6"}, {14, "claude-sonnet-5-6"}} {
		channel := target.channel
		for _, stream := range []bool{true, false} {
			t.Run(fmt.Sprintf("%d/%s/%v", channel, target.source, stream), func(t *testing.T) {
				c, i, rec := messagesContext(t, stream, channel, target.source)
				source := i.ZTAPIPublicationSnapshot.SourceModel
				calls := 0
				xcloudChatTransport(t, func(r *http.Request) (*http.Response, error) {
					calls++
					require.Equal(t, "POST", r.Method)
					require.Equal(t, i.ChannelBaseUrl+"/v1/messages", r.URL.String())
					require.Equal(t, "offline-fixture", r.Header.Get("x-api-key"))
					if channel == 4 {
						require.Empty(t, r.Header.Get("Authorization"))
					} else {
						require.Equal(t, "Bearer offline-fixture", r.Header.Get("Authorization"))
					}
					raw, err := io.ReadAll(r.Body)
					require.NoError(t, err)
					w := gjson.ParseBytes(raw)
					require.True(t, w.Get("stream").Bool())
					require.Equal(t, source, w.Get("model").String())
					require.Equal(t, "brief", w.Get("system.0.text").String())
					require.Equal(t, "adaptive", w.Get("thinking.type").String())
					require.Equal(t, "summarized", w.Get("thinking.display").String())
					require.Equal(t, "medium", w.Get("output_config.effort").String())
					for _, key := range []string{"temperature", "top_p", "top_k", "thinking.budget_tokens", "stream_options"} {
						require.False(t, w.Get(key).Exists(), key)
					}
					return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream; charset=utf-8"}}, Body: io.NopCloser(strings.NewReader(messagesText() + messagesFrames(messagesEnd, messagesStop)))}, nil
				})
				if channel == 4 {
					db := setupZTAPIImageBillingChain(t, c, i, 20000, -1)
					require.NoError(t, db.Create(&model.Channel{Id: 4, Name: "offline", Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled}).Error)
					require.NoError(t, model.MigrateZTAPIXcloudSampleMargin(db))
					common.SetContextKey(c, constant.ContextKeyChannelId, 4)
					common.SetContextKey(c, constant.ContextKeyChannelKey, "offline-fixture")
					common.SetContextKey(c, constant.ContextKeyOriginalModel, source)
					require.NoError(t, model.ObserveXcloudSamplePoll(db, source, 4, fmt.Sprintf("%x", sha256.Sum256([]byte("offline-fixture"))), time.Now()))
					price, err := helper.ModelPriceHelper(c, i, 500, i.Request.GetTokenCountMeta())
					require.NoError(t, err)
					require.Nil(t, service.PreConsumeBilling(c, price.QuotaToPreConsume, i))
					require.Nil(t, ResponsesHelper(c, i))
					var row model.ZTAPIRequestSettlement
					require.NoError(t, db.Where("request_id = ?", i.RequestId).Take(&row).Error)
					require.Equal(t, model.ZTAPISettlementSettled, row.Status)
					_, expected, err := model.ZTAPIFrozenGuardQuote(i.ZTAPIPublicationSnapshot, 4, map[string]int64{"input_tokens": 13, "output_tokens": 4, "cache_read": 5, "cache_write_5m": 7, "cache_write_1h": 31})
					require.NoError(t, err)
					require.EqualValues(t, expected, row.ChargedQuota)
					var wallet model.User
					var ledger model.BalanceLedger
					require.NoError(t, db.First(&wallet, i.UserId).Error)
					require.NoError(t, db.Where("user_id = ?", i.UserId).Last(&ledger).Error)
					require.EqualValues(t, 20000-expected, wallet.Quota)
					require.EqualValues(t, wallet.Quota, ledger.BalanceAfter)
				} else {
					req := i.Request.(*dto.OpenAIResponsesRequest)
					require.NoError(t, helper.ModelMappedHelper(c, i, req))
					require.True(t, selectXcloudNativeClaudeMessages(i))
					u, apiErr := responsesViaClaudeMessages(c, i, req)
					require.Nil(t, apiErr)
					require.Equal(t, "anthropic", u.UsageSemantic)
					require.Equal(t, 13, u.PromptTokens)
					require.Equal(t, 4, u.CompletionTokens)
				}
				require.Equal(t, 1, calls)
				require.NotNil(t, i.ZTAPIResponsesReceiptDrain)
				require.Equal(t, string(types.RelayFormatClaude), i.ZTAPIMetering.UpstreamProtocol)
				require.Equal(t, types.RelayFormat(types.RelayFormatOpenAIResponses), i.RelayFormat)
				require.Equal(t, stream, i.IsStream)
				raw := rec.Body.String()
				require.NotContains(t, raw, "opaque")
				require.NotContains(t, raw, "[DONE]")
				response := gjson.Parse(raw)
				if stream {
					require.Equal(t, 2, strings.Count(raw, "event: response.reasoning_summary_text.delta"))
					frames := strings.Split(strings.TrimSpace(raw), "\n\n")
					for n, f := range frames {
						a, b, ok := strings.Cut(f, "\ndata: ")
						require.True(t, ok)
						event := gjson.Parse(b)
						require.Equal(t, "event: "+event.Get("type").String(), a)
						require.EqualValues(t, n, event.Get("sequence_number").Int())
						response = event.Get("response")
					}
					require.True(t, strings.HasPrefix(frames[0], "event: response.created"))
					require.True(t, strings.HasPrefix(frames[1], "event: response.in_progress"))
				} else {
					require.True(t, gjson.Valid(raw))
					require.Contains(t, rec.Header().Get("Content-Type"), "application/json")
				}
				require.Equal(t, "completed", response.Get("status").String())
				require.Equal(t, "onetwo", response.Get("output.0.summary.0.text").String())
				require.Equal(t, "OK", response.Get("output.1.content.0.text").String())
				require.EqualValues(t, 56, response.Get("usage.input_tokens").Int())
				require.EqualValues(t, 5, response.Get("usage.input_tokens_details.cached_tokens").Int())
				require.EqualValues(t, 60, response.Get("usage.total_tokens").Int())
			})
		}
	}
}

func TestResponsesClaudeMessagesScope(t *testing.T) {
	for _, ch := range []int{4, 14} {
		for _, mutate := range []func(*rc.RelayInfo){
			func(i *rc.RelayInfo) { i.ChannelId = 2; i.ChannelBaseUrl = "https://example.test" },
			func(i *rc.RelayInfo) { i.ChannelBaseUrl += ".invalid" },
			func(i *rc.RelayInfo) { i.RelayMode = mode.RelayModeResponsesCompact },
			func(i *rc.RelayInfo) { i.Request.(*dto.OpenAIResponsesRequest).PreviousResponseID = "resp_older" },
			func(i *rc.RelayInfo) { i.ZTAPIPublicationSnapshot.AllowedChannelIDs = []int{4, 14} },
		} {
			_, i, _ := messagesContext(t, true, ch)
			mutate(i)
			require.False(t, selectXcloudNativeClaudeMessages(i))
		}
	}
	for _, name := range []string{"kimi-k3", "glm-5", "glm-5.1", "gpt-6.2-sol"} {
		_, i, _ := messagesContext(t, true, 14)
		i.ZTAPIPublicationSnapshot.SourceModel = name
		i.UpstreamModelName = name
		require.False(t, selectXcloudNativeClaudeMessages(i))
	}
}

func TestResponsesClaudeMessagesReserve(t *testing.T) {
	for _, override := range []bool{false, true} {
		c, i, _ := messagesContext(t, false, 4)
		b := &nativeGuardBalance{held: 500, available: 500}
		i.Billing = b
		long := strings.Repeat("extra system context ", 16000)
		if override {
			common.SetContextKey(c, constant.ContextKeyChannelParamOverride, map[string]any{"system": long})
		} else {
			common.SetContextKey(c, constant.ContextKeyChannelSetting, dto.ChannelSettings{SystemPrompt: long, SystemPromptOverride: true})
		}
		xcloudChatTransport(t, func(*http.Request) (*http.Response, error) { t.Fatal("unexpected dispatch"); return nil, nil })
		e := ResponsesHelper(c, i)
		require.NotNil(t, e)
		require.Equal(t, 403, e.StatusCode)
		require.Greater(t, b.target, 500)
	}
}

func TestResponsesClaudeMessagesTools(t *testing.T) {
	c, i, rec := messagesContext(t, false, 14)
	req := i.Request.(*dto.OpenAIResponsesRequest)
	req.Model = i.UpstreamModelName
	req.Tools = []byte(`[{"type":"namespace","name":"files","tools":[{"type":"function","name":"read","parameters":{"type":"object","properties":{}}}]},{"type":"custom","name":"edit"}]`)
	req.Input = []byte(`[{"role":"user","content":"help"},{"type":"function_call","call_id":"old","namespace":"files","name":"read","arguments":"{}"},{"type":"function_call_output","call_id":"old","output":"ok"}]`)
	conversion, err := openaicompat.ResponsesRequestToChatCompletionsRequest(req)
	require.NoError(t, err)
	chat := *conversion.Request
	alias := openaicompat.ResponsesChatToolName("files", "read")
	for _, tc := range []struct{ model, effort, kind, level, display string }{
		{"claude-opus-5-5", "medium", "adaptive", "medium", "summarized"},
		{"claude-fable-5-1", "xhigh", "adaptive", "max", "summarized"},
		{"claude-opus-4-6", "low", "adaptive", "low", ""},
		{"claude-opus-4-8", "none", "disabled", "", ""},
		{"claude-haiku-4-5-20251001", "high", "", "", ""},
	} {
		chat.Model, chat.ReasoningEffort = tc.model, tc.effort
		wire, err := claude.ResponsesToMessages(c, chat)
		require.NoError(t, err)
		data, err := common.Marshal(wire)
		require.NoError(t, err)
		w := gjson.ParseBytes(data)
		require.Equal(t, tc.kind, w.Get("thinking.type").String())
		require.Equal(t, tc.display, w.Get("thinking.display").String())
		require.Equal(t, tc.level, w.Get("output_config.effort").String())
		require.Contains(t, string(data), alias)
		require.Contains(t, string(data), `"tool_use_id":"old"`)
	}
	i.FinalRequestRelayFormat = types.RelayFormatClaude
	raw := messagesFrames(messagesStart,
		fmt.Sprintf(`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"c0","name":%q,"input":{}}}`, alias),
		`{"type":"content_block_stop","index":0}`,
		`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"c1","name":"edit","input":{}}}`,
		fmt.Sprintf(`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":%q}}`, fmt.Sprintf(`{"%s":"patch"}`, openaicompat.CustomToolInputArgument)),
		`{"type":"content_block_stop","index":1}`,
		strings.Replace(messagesEnd, "end_turn", "tool_use", 1), messagesStop)
	_, apiErr := claude.ClaudeMessagesToResponsesNonStreamHandler(c, i, &http.Response{Body: io.NopCloser(strings.NewReader(raw))}, conversion)
	require.Nil(t, apiErr)
	out := gjson.Get(rec.Body.String(), "output")
	require.Equal(t, "files", out.Get("0.namespace").String())
	require.Equal(t, "read", out.Get("0.name").String())
	require.Equal(t, "{}", out.Get("0.arguments").String())
	require.Equal(t, "c0", out.Get("0.call_id").String())
	require.Equal(t, "custom_tool_call", out.Get("1.type").String())
	require.Equal(t, "patch", out.Get("1.input").String())
}

func TestResponsesClaudeMessagesTerminal(t *testing.T) {
	trunc := strings.Replace(messagesEnd, "end_turn", "max_tokens", 1)
	for _, tc := range []struct {
		name, body      string
		receipt, failed bool
	}{
		{"verified-truncation", messagesFrames(messagesStart, trunc, messagesStop), true, false},
		{"zero-output", messagesFrames(messagesStart, strings.Replace(trunc, ":4", ":0", 1), messagesStop), true, true},
		{"missing-stop", messagesText() + messagesFrames(messagesEnd), true, true},
		{"provisional-only", messagesText(), false, true},
		{"invalid-quantity", messagesText() + messagesFrames(strings.Replace(messagesEnd, ":4", ":-2", 1), messagesStop), false, true},
		{"unknown-ttl", strings.Replace(messagesText(), `"ephemeral_1h_input_tokens"`, `"ephemeral_12h_input_tokens"`, 1) + messagesFrames(messagesEnd, messagesStop), false, true},
		{"redacted-only", messagesFrames(messagesStart, `{"type":"content_block_start","index":0,"content_block":{"type":"redacted_thinking","data":"opaque"}}`, `{"type":"content_block_stop","index":0}`, messagesEnd, messagesStop), true, true},
		{"error", messagesText() + messagesFrames(`{"type":"error","error":{"type":"overloaded_error"}}`), false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, i, rec := messagesContext(t, true, 14)
			i.FinalRequestRelayFormat = types.RelayFormatClaude
			u, apiErr := claude.ClaudeMessagesToResponsesStreamHandler(c, i, &http.Response{Body: io.NopCloser(strings.NewReader(tc.body))}, &openaicompat.ResponsesChatConversion{})
			require.Equal(t, tc.receipt, u != nil)
			require.Equal(t, tc.failed, apiErr != nil)
			raw := rec.Body.String()
			require.NotContains(t, raw, "event: response.completed")
			if tc.failed {
				require.Equal(t, 1, strings.Count(raw, "event: response.failed"))
			} else {
				require.Contains(t, raw, "event: response.incomplete")
				require.Contains(t, raw, "max_output_tokens")
			}
		})
	}
}

type bridgeObserver struct {
	gin.ResponseWriter
	delivered chan struct{}
	once      sync.Once
}

func (w *bridgeObserver) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	if strings.Contains(string(p), "response.reasoning_summary_text.delta") {
		w.once.Do(func() { close(w.delivered) })
	}
	return n, err
}

func TestResponsesClaudeMessagesDrain(t *testing.T) {
	for _, tc := range []string{"usage", "bytes", "timeout"} {
		t.Run(tc, func(t *testing.T) {
			c, i, _ := messagesContext(t, true, 14)
			i.FinalRequestRelayFormat = types.RelayFormatClaude
			i.ZTAPIResponsesReceiptDrain = &rc.ZTAPIResponsesReceiptDrain{}
			ctx, cancel := context.WithCancel(c.Request.Context())
			defer cancel()
			c.Request = c.Request.WithContext(ctx)
			observed := make(chan struct{})
			c.Writer = &bridgeObserver{ResponseWriter: c.Writer, delivered: observed}
			reader, writer := io.Pipe()
			done := make(chan struct{})
			go func() {
				defer close(done)
				defer writer.Close()
				_, _ = io.WriteString(writer, messagesText())
				select {
				case <-observed:
				case <-time.After(3 * time.Second):
					return
				}
				cancel()
				if tc == "timeout" {
					time.Sleep(rc.ZTAPIResponsesReceiptWindow + 100*time.Millisecond)
				}
				if tc == "bytes" {
					_, _ = io.WriteString(writer, ":"+strings.Repeat("a", rc.ZTAPIResponsesReceiptBytes)+"\n\n")
				}
				_, _ = io.WriteString(writer, messagesFrames(messagesEnd, messagesStop))
			}()
			u, apiErr := claude.ClaudeMessagesToResponsesStreamHandler(c, i, &http.Response{Body: reader}, &openaicompat.ResponsesChatConversion{})
			<-done
			require.ErrorIs(t, ctx.Err(), context.Canceled)
			require.NotNil(t, apiErr)
			if tc == "usage" {
				require.NotNil(t, u)
				require.Equal(t, 4, u.CompletionTokens)
			} else {
				require.Nil(t, u)
			}
		})
	}
}
