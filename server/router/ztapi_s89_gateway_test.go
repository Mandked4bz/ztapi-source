//go:build s89offline

package router

import (
	"context"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type s89Paused struct {
	*httptest.ResponseRecorder
	attempted bool
}

func (w *s89Paused) Write(p []byte) (int, error) { w.attempted = true; return 0, io.ErrClosedPipe }

func TestS89Workbench(t *testing.T) {
	const png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="
	for _, src := range []string{"gemini-4-hydrogen", "gemini-helium", "gemini-4-neon"} {
		for _, route := range []struct{ path, wire string }{
			{"chat/completions", `"max_tokens":1024,"messages":[{"role":"user","content":[{"type":"text","text":"color?"},{"type":"image_url","image_url":{"url":"data:image/png;base64,%s"}}]},{"role":"assistant","content":"","tool_calls":[{"id":"call_s89","type":"function","function":{"name":"read_color","arguments":"{}"}}]},{"role":"tool","tool_call_id":"call_s89","content":"done"}]`},
			{"responses", `"max_output_tokens":1024,"input":[{"role":"user","content":[{"type":"input_text","text":"color?"},{"type":"input_image","image_url":"data:image/png;base64,%s"}]},{"type":"function_call","call_id":"call_s89","name":"read_color","arguments":"{}"},{"type":"function_call_output","call_id":"call_s89","output":"done"}]`},
			{"messages", `"max_tokens":1024,"messages":[{"role":"user","content":[{"type":"text","text":"color?"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"%s"}}]},{"role":"assistant","content":[{"type":"tool_use","id":"call_s89","name":"read_color","input":{}}]},{"role":"user","content":[{"type":"tool_result","tool_use_id":"call_s89","content":"done"}]}]`},
		} {
			wire := fmt.Sprintf(`{"model":"zt-%s","stream":true,`+route.wire+`}`, src, png)
			if route.path == "responses" {
				wire = strings.Replace(wire, `"input":`, `"store":false,"tools":[{"type":"function","name":"read_color","parameters":{"type":"object"}}],"input":`, 1)
			} else {
				wire = strings.Replace(wire, `"messages":`, `"tools":[{"name":"read_color","input_schema":{"type":"object"}}],"messages":`, 1)
				wire = strings.ReplaceAll(wire, "read_color", "mcp__ztapi_read_color")
			}

			if route.path == "chat/completions" {
				continue
			}
			t.Run(src+"/"+route.path, func(t *testing.T) {
				t.Setenv("ZTAPI_PROFIT_PUBLICATION_HMAC", strings.Repeat("4c", 32))
				t.Setenv("ZTAPI_WORKBENCH_SINGLE_UPLOAD", "true")
				v := m2MediaRoute{"zt-" + src, src, src, model.ZTAPIProviderGoogle, route.path, "chat-completions", types.QianxingGeminiOrigin, "/v1/chat/completions", 15, 12288}
				f := newSeededM2Fixture(t, v, setupZTAPIAuthRouterTestDB, false, model.SeedOfflineGemini)
				redisTest := os.Getenv("S89_TEST_REPLAY") == "1"
				var initialCatalog string
				if redisTest {
					useWorkbenchRedisFixture(t)
					t.Cleanup(service.SetWorkbenchStreamStoreForTest(service.NewRedisWorkbenchStreamStore(common.RDB)))
					info, err := common.RDB.Info(context.Background(), "server").Result()
					require.NoError(t, err)
					require.Contains(t, info, "redis_version:7.4.")
					for i := 0; i < 2; i++ {
						r := f.accountRequest("GET", "/api/workbench/models", "")
						require.Equal(t, 200, r.Code)
						require.Contains(t, r.Body.String(), v.public)
						if i == 0 {
							initialCatalog = r.Body.String()
						} else {
							require.JSONEq(t, initialCatalog, r.Body.String())
						}
					}
				}
				key := f.accountRequest("POST", "/api/workbench/keys", fmt.Sprintf(`{"name":%q,"status":1,"expired_time":%d,"remain_quota":%d,"model_limits_enabled":true,"model_limits":%q}`, "workbench-r37-"+uuid.NewString(), time.Now().Add(10*time.Minute).Unix(), f.limit, v.public))
				require.Equal(t, 200, key.Code)
				var minted struct{ Data struct{ Key string } }
				require.NoError(t, common.Unmarshal(key.Body.Bytes(), &minted))
				require.True(t, common.IsValidZTAPIWorkbenchKey(minted.Data.Key))
				client := service.GetHttpClient()
				var calls atomic.Int32
				client.Transport = rc39TestTransport(func(req *http.Request) (*http.Response, error) {
					seq := calls.Add(1)
					body, e := io.ReadAll(req.Body)
					if e != nil || req.URL.String() != v.origin+v.path || !strings.Contains(string(body), png) || strings.Count(string(body), "call_s89") != 2*int((seq-1)%2) || req.Header.Get("X-ZTAPI-Workbench-Proof") != "" {
						return nil, fmt.Errorf("outbound contract drift")
					}
					b := struct{ Model string }{src}
					chunk := fmt.Sprintf(`{"id":"chatcmpl-fixture","model":%q,"object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":"blue"},"finish_reason":null}]}`, b.Model)
					final := fmt.Sprintf(`{"id":"chatcmpl-fixture","model":%q,"object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":1142,"completion_tokens":29,"total_tokens":1171,"prompt_tokens_details":{"text_tokens":53,"image_tokens":1089,"audio_tokens":0},"completion_tokens_details":{"text_tokens":9,"reasoning_tokens":20},"billing_usage":{"gemini_usage_metadata":{"promptTokenCount":1142,"candidatesTokenCount":9,"thoughtsTokenCount":20,"totalTokenCount":1171,"toolUsePromptTokenCount":0,"cachedContentTokenCount":0}}}}`, b.Model)
					if seq%2 == 1 {
						name := "read_color"
						if strings.Contains(string(body), "mcp__ztapi_read_color") {
							name = "mcp__ztapi_read_color"
						}
						chunk = fmt.Sprintf(`{"id":"chatcmpl-fixture","model":%q,"object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"type":"function","id":"call_s89","function":{"name":%q,"arguments":"{}"}}]},"finish_reason":null}]}`, b.Model, name)
						final = strings.Replace(final, `"finish_reason":"stop"`, `"finish_reason":"tool_calls"`, 1)
					}
					out := "data: " + chunk + "\n\ndata: " + final + "\n\ndata: [DONE]\n\n"

					return &http.Response{Request: req, StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}, "X-Oneapi-Request-Id": {fmt.Sprintf("20270101010203000000000000012345678%04d", seq)}}, Body: io.NopCloser(strings.NewReader(out))}, nil
				})
				for _, fused := range []bool{false, true} {
					task := uuid.NewString()
					for turn := 0; turn < 2; turn++ {
						wire := s89WireTurn(t, wire, turn)
						attempt, step := uuid.NewString(), uuid.NewString()
						hold, token := "", ""
						pause := false
						post := func(path, body string) *httptest.ResponseRecorder {
							req := httptest.NewRequest("POST", "/__workbench_budget"+path, strings.NewReader(body))
							req.Header.Set("Authorization", "Bearer "+minted.Data.Key)
							req.Header.Set("Content-Type", "application/json")
							if fused {
								req.Header.Set("X-ZTAPI-Workbench-Fused", "single-v1")
								req.Header.Set("X-ZTAPI-Workbench-Proof", strings.Repeat("a", 64))
							}
							if !strings.HasSuffix(path, "/subscribe") {
								req.Header.Set("X-ZTAPI-Task", task)
							}
							if path == "/"+v.client {
								req.Header.Set("X-ZTAPI-Hold", hold)
								req.Header.Set("X-ZTAPI-Workbench-Stream", "resumable-v1")
								if fused {
									req.Header.Set("X-ZTAPI-Workbench-Attempt", attempt)
									req.Header.Set("X-ZTAPI-Workbench-Step", step)
									req.Header.Set("X-ZTAPI-Workbench-Stage", "main")
								}
							}
							rec := httptest.NewRecorder()
							if pause {
								short := &s89Paused{ResponseRecorder: rec}
								f.engine.ServeHTTP(short, req)
								require.True(t, short.attempted)
							} else {
								f.engine.ServeHTTP(rec, req)
							}
							return rec
						}
						if fused {
							hold = uuid.NewSHA1(uuid.NameSpaceOID, []byte(fmt.Sprintf("workbench-native-v1/%d/%s/%s/0", f.userID, task, attempt))).String()
						} else {
							path := "/reserve"
							if v.client == "messages" {
								path = "/messages/reserve"
							}
							res := post(path, fmt.Sprintf(`{"task":%q,"request":%q,"model":%q,"legs":[{"stage":"main","wire":%q}]}`, task, attempt, v.public, wire))
							require.Equal(t, 200, res.Code, res.Body.String())
							var payload struct{ Holds []struct{ ID string } }
							require.NoError(t, common.Unmarshal(res.Body.Bytes(), &payload))
							require.Len(t, payload.Holds, 1)
							hold = payload.Holds[0].ID
							token = res.Header().Get("X-ZTAPI-Workbench-Resume-Token")
						}
						before := calls.Load()
						res := post("/"+v.client, wire)
						require.Equal(t, 200, res.Code, res.Body.String())
						var row model.ZTAPIRequestSettlement
						require.NoError(t, f.db.Where("operation_id = ?", hold).Take(&row).Error)
						require.Equal(t, "settled", row.Status, row.MissingDimensionsJSON)
						require.Contains(t, res.Body.String(), []string{"call_s89", "blue"}[turn])
						sub := fmt.Sprintf(`{"task":%q,"hold":%q,"after_seq":1}`, task, hold)
						if !fused {
							sub = fmt.Sprintf(`{"task":%q,"hold":%q,"after_seq":1,"resume_token":%q}`, task, hold, token)
						}
						if redisTest {
							frames, err := common.RDB.LLen(context.Background(), "ztapi:wb:stream:v1:{"+hold+"}:frames").Result()
							require.NoError(t, err)
							require.Greater(t, frames, int64(1))
						}
						pause = true
						post("/"+v.client+"/subscribe", strings.Replace(sub, `"after_seq":1`, `"after_seq":0`, 1))
						pause = false
						for i := 0; i < 2; i++ {
							re := post("/"+v.client+"/subscribe", sub)
							require.Equal(t, 200, re.Code, re.Body.String())
							end := "response.completed"
							if v.client == "messages" {
								end = "message_stop"
							}
							require.Contains(t, re.Body.String(), "event: "+end)
						}
						require.Equal(t, before+1, calls.Load())
						var sum int64
						require.NoError(t, f.db.Model(&model.BalanceLedger{}).Select("SUM(delta)").Where("request_id = ?", row.RequestID).Scan(&sum).Error)
						require.Positive(t, row.ChargedQuota)
						require.Equal(t, -row.ChargedQuota, sum)
					}
				}
				if redisTest {
					after := f.accountRequest("GET", "/api/workbench/models", "")
					require.Equal(t, 200, after.Code)
					require.JSONEq(t, initialCatalog, after.Body.String())
				}
			})
		}
	}
}

func s89WireTurn(t *testing.T, wire string, turn int) string {
	if turn != 0 {
		return wire
	}
	var data map[string]any
	require.NoError(t, common.Unmarshal([]byte(wire), &data))
	for _, key := range []string{"input", "messages"} {
		if v, ok := data[key].([]any); ok {
			data[key] = v[:1]
		}
	}
	raw, err := common.Marshal(data)
	require.NoError(t, err)
	return string(raw)
}
