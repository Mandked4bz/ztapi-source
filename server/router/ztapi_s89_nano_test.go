//go:build s89offline

package router

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/png"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type nanoShortWriter struct{ *httptest.ResponseRecorder }

func (w nanoShortWriter) Write(p []byte) (int, error) { return 1, io.ErrShortWrite }

func TestS89NanoGateway(t *testing.T) {
	t.Setenv("ZTAPI_HEALTH_ENABLED", "false")
	t.Setenv("ZTAPI_UPSTREAM_MASTER_KEY", strings.Repeat("synthetic", 5))
	t.Setenv("ZTAPI_PROFIT_PUBLICATION_HMAC", strings.Repeat("4c", 32))
	trans := common.TranslateMessage
	t.Cleanup(func() { common.TranslateMessage = trans })
	require.NoError(t, i18n.Init())
	if service.GetHttpClient() == nil {
		service.InitHttpClient()
	}
	for _, source := range []string{"nano-banana-2", "nano-banana-pro"} {
		for _, failure := range []string{"empty", "bad-file", "wrong-size", "invalid-uri", "cancel"} {
			t.Run(source+"/"+failure, func(t *testing.T) {
				db, engine, user, _, regular := partialImageRouterFixture(t, "https://fixture.invalid")
				alias := "zt-" + source
				origin := types.QianxingGeminiOrigin
				ch := model.Channel{Id: 16, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Name: "fixture", Key: "synthetic-offline-marker", BaseURL: &origin, Models: source, Group: "default", ZTAPIManaged: true, ZTAPIFamily: model.ZTAPIModelFamilyGemini}
				require.NoError(t, db.Create(&ch).Error)
				require.NoError(t, db.Create(&model.Ability{Group: "default", Model: source, ChannelId: 16, Enabled: true}).Error)
				require.NoError(t, model.SeedOfflineNano(db, source))
				_, err := model.GetZTAPIRuntimePublication(alias)
				require.NoError(t, err)
				engine.POST("/api/workbench/keys", controller.ZTAPIWorkbenchNativeImageScope, func(c *gin.Context) { c.Set("id", user.Id) }, controller.CreateZTAPIWorkbenchImageKey)
				engine.GET("/api/workbench/models", controller.ZTAPIWorkbenchNativeImageScope, func(c *gin.Context) { c.Set("id", user.Id) }, controller.GetZTAPIWorkbenchImageModels)
				issue := httptest.NewRequest(http.MethodPost, "/api/workbench/keys", strings.NewReader(fmt.Sprintf(`{"status":1,"expired_time":%d,"remain_quota":500000,"model_limits_enabled":true,"model_limits":%q}`, common.GetTimestamp()+1800, alias)))
				issue.Header.Set("X-ZTAPI-Workbench-Scope", "native-image-v1")
				created := httptest.NewRecorder()
				engine.ServeHTTP(created, issue)
				require.Equal(t, 200, created.Code)
				var key struct {
					Data struct {
						ID  int
						Key string
					}
				}
				require.NoError(t, common.Unmarshal(created.Body.Bytes(), &key))
				require.Positive(t, key.Data.ID)
				require.True(t, common.IsValidZTAPIKey(key.Data.Key))
				require.Equal(t, "no-store", created.Header().Get("Cache-Control"))

				directory := func() string {
					r := httptest.NewRequest("GET", "/api/workbench/models", nil)
					r.Header.Set("X-ZTAPI-Workbench-Scope", "native-image-v1")
					rec := httptest.NewRecorder()
					engine.ServeHTTP(rec, r)
					require.Equal(t, 200, rec.Code)
					return rec.Body.String()
				}
				require.Contains(t, directory(), alias)
				encode := func(n int) []byte {
					var b bytes.Buffer
					require.NoError(t, png.Encode(&b, image.NewRGBA(image.Rect(0, 0, n, n))))
					return b.Bytes()
				}
				okPNG := encode(1024)
				client := service.GetHttpClient()
				prev := client.Transport
				t.Cleanup(func() { client.Transport = prev })
				calls := 0
				modes := []string{failure, "blocked"}
				if failure == "empty" {
					modes = []string{"bad-size", "regular", "workbench", "edit", "partial", failure, "blocked"}
				}
				for _, mode := range modes {
					t.Run(mode, func(t *testing.T) {
						before := calls
						ctx, cancel := context.WithCancel(context.Background())
						defer cancel()
						client.Transport = ztapiImageOfflineTransport(func(req *http.Request) (*http.Response, error) {
							calls++
							require.Equal(t, origin+"/v1beta/models/"+source+":generateContent", req.URL.String())
							require.Nil(t, req.GetBody)
							b, e := io.ReadAll(req.Body)
							require.NoError(t, e)
							require.Equal(t, mode == "edit", bytes.Contains(b, []byte("inlineData")))
							require.Contains(t, string(b), `"imageSize":"1K"`)
							data := okPNG
							switch mode {
							case "bad-file":
								data = []byte("corrupt")
							case "wrong-size":
								data = encode(512)
							case "cancel":
								cancel()
							}
							if mode == "empty" {
								data = nil
							}
							body := fmt.Sprintf(`{"modelVersion":%q,"candidates":[{"finishReason":"STOP","content":{"parts":[{"thought":true,"text":"fixture"},{"thoughtSignature":"opaque","inlineData":{"mimeType":"image/png","data":%q}}]}}]}`, source, base64.StdEncoding.EncodeToString(data))
							if mode == "invalid-uri" {
								body = fmt.Sprintf(`{"modelVersion":%q,"candidates":[{"finishReason":"STOP","content":{"parts":[{"fileData":{"mimeType":"image/jpeg","fileUri":"https://example.invalid/untrusted.jpg"}}]}}]}`, source)
							}
							return &http.Response{Request: req, StatusCode: 200, Header: http.Header{common.RequestIdKey: {fmt.Sprintf("wire-nano-%d", calls)}}, Body: io.NopCloser(strings.NewReader(body))}, nil
						})
						size := "1024x1024"
						if mode == "bad-size" {
							size = "1536x1024"
						}
						req := httptest.NewRequest("POST", "/v1/images/generations", strings.NewReader(fmt.Sprintf(`{"model":%q,"prompt":"a cup","size":%q,"n":1,"response_format":"b64_json"}`, alias, size)))
						req.Header.Set("Content-Type", "application/json")
						if mode == "edit" {
							var b bytes.Buffer
							w := multipart.NewWriter(&b)
							for k, v := range map[string]string{"model": alias, "prompt": "a cup", "size": size, "n": "1"} {
								require.NoError(t, w.WriteField(k, v))
							}
							f, e := w.CreateFormFile("image", "ref.png")
							require.NoError(t, e)
							_, e = f.Write(encode(256))
							require.NoError(t, e)
							require.NoError(t, w.Close())
							req = httptest.NewRequest("POST", "/v1/images/edits", &b)
							req.Header.Set("Content-Type", w.FormDataContentType())
						}
						token := key.Data.Key
						if mode == "regular" {
							token = regular
						}
						req.Header.Set("Authorization", "Bearer "+token)
						rec := httptest.NewRecorder()
						var out http.ResponseWriter = rec
						if mode == "partial" {
							out = nanoShortWriter{rec}
						}
						engine.ServeHTTP(out, req.WithContext(ctx))
						if mode == "blocked" || mode == "bad-size" {
							require.Equal(t, before, calls)
							require.GreaterOrEqual(t, rec.Code, 400)
							return
						}
						require.Equal(t, before+1, calls, "status %d", rec.Code)
						var row model.ZTAPIRequestSettlement
						require.NoError(t, db.Where("public_model = ?", alias).Last(&row).Error)
						switch mode {
						case "partial":
							require.Equal(t, "pending", row.Status)
						case failure:
							require.Equal(t, 502, rec.Code)
							require.Equal(t, "released", row.Status)
							require.Zero(t, row.ChargedQuota)
							require.NotContains(t, directory(), alias)
						default:
							require.Equal(t, 200, rec.Code)
							require.Contains(t, rec.Body.String(), "b64_json")
							require.NotContains(t, rec.Body.String(), "thought")
							require.Equal(t, "settled", row.Status)
							require.EqualValues(t, 40000, row.ChargedQuota)
						}
					})
				}
				var after model.User
				require.NoError(t, db.First(&after, user.Id).Error)
				expected := user.Quota
				if failure == "empty" {
					expected -= 4 * 40000
				}
				require.Equal(t, expected, after.Quota)
			})
		}
	}
}
