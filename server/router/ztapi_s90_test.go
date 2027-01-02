//go:build s89offline && s90offline

package router

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/support"
	b "github.com/QuantumNous/new-api/support/bridgeapi"
	tg "github.com/QuantumNous/new-api/support/telegram"
	"github.com/QuantumNous/new-api/types"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestS90Original(t *testing.T) { s90Flow(t, false) }
func TestS90Wallet(t *testing.T)   { s90Flow(t, true) }
func s90Flow(t *testing.T, wallet bool) {
	port, e := strconv.Atoi(os.Getenv("S90_ISOLATED_REDIS_PORT"))
	require.NoError(t, e)
	require.Greater(t, port, 1024)
	t.Setenv("TELEGRAM_AI_ENABLED", "true")
	t.Setenv("ZTAPI_HEALTH_ENABLED", "false")
	t.Setenv("ZTAPI_UPSTREAM_MASTER_KEY", strings.Repeat("synthetic", 5))
	t.Setenv("ZTAPI_PROFIT_PUBLICATION_HMAC", strings.Repeat("4c", 32))
	old := common.TranslateMessage
	t.Cleanup(func() { common.TranslateMessage = old })
	require.NoError(t, i18n.Init())
	if service.GetHttpClient() == nil {
		service.InitHttpClient()
	}
	for _, source := range []string{"nano-banana-3", "nano-banana-2", "nano-banana-pro"} {
		for _, edit := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/edit=%t", source, edit), func(t *testing.T) {
				db, g, user, token, plain := partialImageRouterFixture(t, "https://fixture.invalid")
				t.Setenv("TELEGRAM_AI_ALLOW_UIDS", strconv.Itoa(user.Id))
				origin := types.QianxingGeminiOrigin
				ch := model.Channel{Id: 16, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Name: "fixture", Key: "synthetic-offline-marker", BaseURL: &origin, Models: source, Group: "default", ZTAPIManaged: true, ZTAPIFamily: model.ZTAPIModelFamilyGemini}
				require.NoError(t, db.Create(&ch).Error)
				require.NoError(t, db.AutoMigrate(&model.ZTAPIHealthEvent{}, &model.ZTAPIHealthIncident{}, &model.ZTAPIModelVerification{}))
				require.NoError(t, model.MigrateZTAPIClientTrials(db))
				require.NoError(t, model.MigrateZTAPIXcloudSampleMargin(db))
				require.NoError(t, db.Create(&model.Ability{Group: "default", Model: source, ChannelId: 16, Enabled: true}).Error)
				specs, valid := model.VerifiedS89Nano1KSpecs(source)
				require.True(t, valid)
				require.NoError(t, model.SeedOfflineNanoSpecs(db, source, specs))
				enc, err := model.EncryptZTAPITokenKey(plain)
				require.NoError(t, err)
				require.NoError(t, db.Model(&token).Update("key_ciphertext", enc).Error)
				prev := common.RDB
				common.RDB = redis.NewClient(&redis.Options{Addr: fmt.Sprintf("127.0.0.1:%d", port), DB: map[bool]int{true: 7, false: 1}[wallet] + 2*map[string]int{"nano-banana-3": 0, "nano-banana-2": 1, "nano-banana-pro": 2}[source] + map[bool]int{true: 1}[edit]})
				common.RedisEnabled = true
				t.Cleanup(func() { common.RDB.Close(); common.RDB = prev })
				w, h := 768, 1376
				if source == "nano-banana-3" {
					w, h = 756, 1344
				}
				var buf bytes.Buffer
				require.NoError(t, jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, w, h)), nil))
				original := buf.Bytes()
				sum := sha256.Sum256(original)
				up := service.GetHttpClient()
				old := up.Transport
				t.Cleanup(func() { up.Transport = old })
				calls, docs := 0, 0
				up.Transport = ztapiImageOfflineTransport(func(r *http.Request) (*http.Response, error) {
					calls++
					require.Equal(t, origin+"/v1beta/models/"+source+":generateContent", r.URL.String())
					payload, err := io.ReadAll(r.Body)
					require.NoError(t, err)
					require.Equal(t, edit, bytes.Contains(payload, []byte("inlineData")))
					require.True(t, bytes.Contains(payload, []byte("9:16")))
					body := fmt.Sprintf(`{"modelVersion":%q,"candidates":[{"finishReason":"STOP","content":{"parts":[{"thoughtSignature":"opaque","inlineData":{"mimeType":"image/jpeg","data":%q}}]}}]}`, source, base64.StdEncoding.EncodeToString(original))
					return &http.Response{Request: r, StatusCode: 200, Header: http.Header{common.RequestIdKey: {"wire-offline-s90-001"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
				})
				isolated := func() *gorm.DB {
					d, e := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
					require.NoError(t, e)
					conn, e := d.DB()
					require.NoError(t, e)
					conn.SetMaxOpenConns(1)
					t.Cleanup(func() { conn.Close() })
					return d
				}
				sec := bytes.Repeat([]byte{19}, 32)
				other := bytes.Repeat([]byte{43}, 32)
				file := filepath.Join(t.TempDir(), "synthetic")
				require.NoError(t, os.WriteFile(file, sec, 0600))
				t.Setenv("ZTAPI_SUPPORT_ACTIONS_SECRET_FILE", file)
				main := controller.NewZTAPISupportActionsHandler(g)
				var svc *support.TelegramBridge
				rt := ztapiImageOfflineTransport(func(r *http.Request) (*http.Response, error) {
					rec := httptest.NewRecorder()
					r.RemoteAddr = "10.1.1.2:9000"
					switch r.URL.Path {
					case b.ActionsPath:
						main.ServeHTTP(rec, r)
					case b.Path:
						svc.ServeHTTP(rec, r)
					default:
						require.Equal(t, "api.telegram.org", r.URL.Host)
						switch filepath.Base(r.URL.Path) {
						case "getFile":
							var f struct {
								ID string `json:"file_id"`
							}
							require.NoError(t, common.DecodeJson(r.Body, &f))
							fmt.Fprintf(rec, `{"ok":true,"result":{"file_path":"documents/%s.jpg"}}`, f.ID)
						case "ref.jpg", "jpg.jpg":
							rec.Write(original)
						case "png.jpg":
							p, _ := base64.StdEncoding.DecodeString("iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII=")
							rec.Write(p)
						case "webp.jpg":
							p, _ := base64.StdEncoding.DecodeString("UklGRrIBAABXRUJQVlA4TKUBAAAvSsAYAA8w//M///MfeJAkbXvaSG7m8Q3GfYSBJekwQztm/IcZlgwnmWImn2BK7aFmBtnVir6q//8VOkFE/xm4baTIu8c48ArEo6+B3zFKYln3pqClSCKX0begFTAXFOLXHSyF8cCNcZEG4OywuA4KVVfJCiArU7GAgJI8+lJP/OKMT/fBAjevg1cYB7YVkFuWga2lyPi5I0HFy5YTpWIHg0RZpkniRVW9odHAKOwosWuOGdxIyn2OvaCDvhg/we6TwadPBPbqBV58MsLmMJ8yZnOWk8SRz4N+QoyPL+MnamzMvcE1rHNEr91F9GKZPVUcS9w7PhhH36suB9qPeYb/oLk6cuTiJ0wOK3m5h1cKjW6EVZCYMK7dxcKCBdgP9HkKr9gkAO2P8GKZGWVdIAatQa+1IDpt6qyorVwdy01xdW8Jkfk6xjEXmVQQ+HQdFr6OKhIN34dXWq0+0qr6EJSCeeVLH9+gvGTLyqM65PQ44ihzlTXxQKjKbAvshXgir7Lil9w4L2bvMycmjQcqXaMCO6BlY28i+FOLzbfI1vEqxAhotocAAA==")
							rec.Write(p)
						case "csv.jpg":
							fmt.Fprint(rec, "example,price")
						case "py.jpg":
							fmt.Fprint(rec, "print(123)")
						case "pdf.jpg":
							io.WriteString(rec, "%PDF-1.4\n/Type /Page\nstream\nBT (page one) Tj ET\nendstream\n%%EOF")
						case "sample.jpg":
							rec.Write(original)
						case "answerCallbackQuery":
							fmt.Fprint(rec, `{"ok":true,"result":true}`)
						case "sendMessage":
							fmt.Fprint(rec, `{"ok":true,"result":{"message_id":3}}`)
						case "sendDocument":
							docs++
							f, meta, e := r.FormFile("document")
							require.NoError(t, e)
							defer f.Close()
							got, e := io.ReadAll(f)
							require.NoError(t, e)
							require.Equal(t, sum, sha256.Sum256(got))
							cfg, e := jpeg.DecodeConfig(bytes.NewReader(got))
							require.NoError(t, e)
							require.Equal(t, w, cfg.Width)
							require.Equal(t, h, cfg.Height)
							require.Contains(t, meta.Filename, fmt.Sprintf("%dx%d", w, h))
							if docs == 1 {
								if edit {
									rec.WriteHeader(429)
									fmt.Fprint(rec, `{"ok":false,"error_code":429,"parameters":{"retry_after":5}}`)
								} else {
									rec.WriteHeader(502)
								}
								break
							}
							fmt.Fprint(rec, `{"ok":true,"result":{"message_id":5}}`)
						default:
							t.Fatal("unexpected request")
						}
					}
					if rec.Code != 200 && r.URL.Host != "api.telegram.org" {
						t.Log("bridge", r.URL.Path, rec.Code)
					}
					return rec.Result(), nil
				})
				grantID := token.Id
				if wallet {
					grantID = 0
					if source == "nano-banana-3" && !edit {
						extra := ch
						extra.Id = 15
						extra.Models = "gemini-4-hydrogen"
						require.NoError(t, db.Create(&extra).Error)
						require.NoError(t, db.Create(&model.Ability{Group: "default", Model: extra.Models, ChannelId: 15, Enabled: true, Weight: 1}).Error)
						require.NoError(t, model.SeedOfflineGemini(db, extra.Models))
						model.InvalidateZTAPIAliasCache()
					}
				}
				svc, err = support.OfflineGrant(isolated(), rt, sec, other, user.Id, grantID)
				require.NoError(t, err)
				if wallet {
					token = model.Token{}
					require.NoError(t, db.Where("key_hash LIKE ?", "tg2:%").Take(&token).Error)
					require.Empty(t, token.KeyCiphertext)
					require.True(t, token.ModelLimitsEnabled)
					require.Equal(t, user.Id, token.UserId)
					require.True(t, token.GetModelLimitsMap()["zt-"+source])
					// A public header carrying an internal marker cannot create a process-local scope.
					for _, credential := range []string{"", token.KeyHash} {
						req := httptest.NewRequest("POST", "/v1/images/generations", strings.NewReader(`{"model":"zt-`+source+`"}`))
						req.Header.Set("Content-Type", "application/json")
						req.Header.Set("X-Request-ID", "synthetic")
						req.Header.Set("X-ZTAPI-AI", "telegram_ai_v1")
						if credential != "" {
							req.Header.Set("Authorization", "Bearer "+credential)
						}
						rec := httptest.NewRecorder()
						g.ServeHTTP(rec, req)
						require.Equal(t, http.StatusUnauthorized, rec.Code)
					}
					require.Zero(t, calls)
					n, err := model.CountUserTokens(user.Id)
					require.NoError(t, err)
					require.Equal(t, int64(1), n)
					_, err = model.GetTokenByIds(token.Id, user.Id)
					require.Error(t, err)
					require.Error(t, model.RegenerateTokenKey(token.Id, user.Id, "fake", "fake", "fake"))
					require.Error(t, model.DeleteTokenById(token.Id, user.Id))
					num, err := model.BatchDeleteTokens([]int{token.Id}, user.Id)
					require.NoError(t, err)
					require.Zero(t, num)
				}
				require.NoError(t, err)
				dir := t.TempDir()
				require.NoError(t, os.Chmod(dir, 0700))
				inspect := func(task string, before bool) {
					ctx := context.Background()
					key := fmt.Sprintf("tg-ai:v1:%d:%s", user.Id, task)
					marker, err := common.RDB.Get(ctx, key).Result()
					require.NoError(t, err)
					require.Less(t, len(marker), 200)
					require.Regexp(t, "^[a-f0-9]{64}:settled:[0-9a-f-]{36}:[0-9]+$", marker)
					ttl := common.RDB.TTL(ctx, key).Val()
					require.Greater(t, ttl, 23*time.Hour)
					require.LessOrEqual(t, ttl, 24*time.Hour)
					pt := common.RDB.TTL(ctx, key+":payload").Val()
					if before {
						require.Greater(t, pt, 9*time.Minute)
						require.LessOrEqual(t, pt, 10*time.Minute)
					} else {
						count, err := common.RDB.Exists(ctx, key+":payload").Result()
						require.NoError(t, err)
						require.Zero(t, count)
					}
					t.Logf("handoff before_ack=%t marker_bytes=%d marker_ttl=%s payload_ttl=%s", before, len(marker), ttl, pt)
				}
				charged, err := tg.OfflineConfirm(context.Background(), isolated(), rt, other, dir, "zt-"+source, edit, inspect)
				t.Logf("upstream=%d sends=%d charged=%d", calls, docs, charged)
				require.NoError(t, err)
				require.Equal(t, 1, calls)
				require.Equal(t, 3, docs)
				require.Equal(t, map[string]int64{"nano-banana-3": 25000, "nano-banana-2": 30000, "nano-banana-pro": 40000}[source], charged)
				var now model.User
				require.NoError(t, db.First(&now, user.Id).Error)
				require.Equal(t, charged, int64(user.Quota-now.Quota))
				var n int64
				require.NoError(t, db.Model(&model.ZTAPIRequestSettlement{}).Where("status='settled'").Count(&n).Error)
				require.Equal(t, int64(1), n)
				require.NoError(t, db.Model(&model.ZTAPIRequestSettlement{}).Where("token_id=?", token.Id).Count(&n).Error)
				require.Equal(t, int64(1), n)
				var sumDelta int64
				require.NoError(t, db.Model(&model.BalanceLedger{}).Select("SUM(delta)").Scan(&sumDelta).Error)
				require.Equal(t, -charged, sumDelta)
				require.NoError(t, db.Model(&model.BalanceLedger{}).Where("delta<0").Count(&n).Error)
				require.Equal(t, int64(1), n)
				t.Logf("JPEG %dx%d sha256=%x ledger=%d", w, h, sum, sumDelta)
				if source != "nano-banana-3" || edit {
					return
				}
				service.InitTokenEncoders()
				src := "gemini-4-hydrogen"
				ch.Id = 15
				ch.Models = src
				if !wallet {
					require.NoError(t, db.Create(&ch).Error)
					require.NoError(t, db.Create(&model.Ability{Group: "default", Model: src, ChannelId: 15, Enabled: true, Weight: 1}).Error)
					require.NoError(t, model.SeedOfflineGemini(db, src))
					model.InvalidateZTAPIAliasCache()
				}
				chat := 0
				up.Transport = ztapiImageOfflineTransport(func(r *http.Request) (*http.Response, error) {
					chat++
					require.Equal(t, origin+"/v1/chat/completions", r.URL.String())
					data, e := io.ReadAll(r.Body)
					require.NoError(t, e)
					require.Contains(t, string(data), []string{"image/jpeg", "image/png", "image/webp", "example,price", "print(123)", "page one", "blue"}[chat-1])
					if chat > 1 {
						require.Contains(t, string(data), "blue")
					}
					reply := `{"id":"chatcmpl-fixture","object":"chat.completion","model":"gemini-4-hydrogen","choices":[{"index":0,"message":{"role":"assistant","content":"blue"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1142,"completion_tokens":29,"total_tokens":1171,"prompt_tokens_details":{"text_tokens":53,"image_tokens":1089,"audio_tokens":0},"completion_tokens_details":{"text_tokens":9,"reasoning_tokens":20},"billing_usage":{"gemini_usage_metadata":{"promptTokenCount":1142,"candidatesTokenCount":9,"thoughtsTokenCount":20,"totalTokenCount":1171,"toolUsePromptTokenCount":0,"cachedContentTokenCount":0}}}}`
					if chat > 3 {
						reply = strings.Replace(reply, `"text_tokens":53,"image_tokens":1089`, `"text_tokens":1142,"image_tokens":0`, 1)
					}
					return &http.Response{Request: r, StatusCode: 200, Header: http.Header{"Content-Type": {"application/json"}, common.RequestIdKey: {fmt.Sprintf("20270101010203000000000000012345678%04d", chat)}}, Body: io.NopCloser(strings.NewReader(reply))}, nil
				})
				turns, err := tg.OfflineMultimodal(context.Background(), isolated(), rt, other, dir)
				t.Logf("dialog=%d calls=%d", turns, chat)
				require.NoError(t, err)
				require.Equal(t, 7, chat)
				payloads, err := common.RDB.Keys(context.Background(), "tg-ai:v1:*:payload").Result()
				require.NoError(t, err)
				require.Empty(t, payloads)
				t.Log("after 7 text ACKs: payloads=0")
				require.NoError(t, db.Model(&model.ZTAPIRequestSettlement{}).Where("status='settled'").Count(&n).Error)
				require.Equal(t, int64(8), n)
				require.NoError(t, db.Model(&model.BalanceLedger{}).Select("SUM(delta)").Scan(&sumDelta).Error)
				require.NoError(t, db.First(&now, user.Id).Error)
				require.Equal(t, int64(now.Quota-user.Quota), sumDelta)
				status := func() bool {
					x, e := svc.Execute(context.Background(), b.Request{Action: b.AI, TelegramID: 99, AI: &b.AIInput{Op: "status"}, IdempotencyKey: "tg-ai:v1:"})
					return e == nil && x.Bound
				}
				require.True(t, status())
				for _, change := range []struct {
					field       string
					deny, valid any
				}{
					{"allow_ips", "192.0.2.1", nil}, {"key_hash", strings.Repeat("4", 64), token.KeyHash}, {"workbench_only", true, false}, {"status", common.TokenStatusDisabled, common.TokenStatusEnabled},
				} {
					require.NoError(t, db.Model(&token).UpdateColumn(change.field, change.deny).Error)
					require.False(t, status(), change.field)
					require.NoError(t, db.Model(&token).UpdateColumn(change.field, change.valid).Error)
					require.True(t, status(), change.field)
				}
				t.Setenv("ZTAPI_CLIENT_TRIAL_ENABLED", "true")
				require.NoError(t, db.Create(&model.ZTAPIClientTrial{UserID: user.Id, WorkbenchClientOnly: true}).Error)
				require.False(t, status())
				t.Setenv("ZTAPI_CLIENT_TRIAL_ENABLED", "false")
				require.NoError(t, db.Delete(&token).Error)
				require.False(t, status())
				require.Equal(t, 7, chat)
				require.Equal(t, 1, calls)
				t.Log("negative gates: IP, reset, desktop, disabled, trial, deleted: denied")
			})
		}
	}
}
