//go:build s89offline

package router

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/jpeg"
	"io"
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

func TestS89OfficialSavingsAndStandaloneGemini(t *testing.T) {
	t.Setenv("ZTAPI_HEALTH_ENABLED", "false")
	t.Setenv("ZTAPI_UPSTREAM_MASTER_KEY", strings.Repeat("synthetic", 5))
	t.Setenv("ZTAPI_PROFIT_PUBLICATION_HMAC", strings.Repeat("4c", 32))
	trans := common.TranslateMessage
	t.Cleanup(func() { common.TranslateMessage = trans })
	require.NoError(t, i18n.Init())
	if service.GetHttpClient() == nil {
		service.InitHttpClient()
	}

	_, _, ok := model.NanoSaleTariff("0.03")
	require.False(t, ok)
	qNano2, _, okNano2 := model.NanoSaleTariff("0.06")
	require.True(t, okNano2)
	require.EqualValues(t, 30000, qNano2)

	db, engine, user, _, key := partialImageRouterFixture(t, "https://fixture.invalid")
	require.NoError(t, db.AutoMigrate(&model.Model{}, &model.Vendor{}, &model.ZTAPIModelVerification{}))
	require.NoError(t, model.MigrateZTAPIHealth(db))
	require.NoError(t, model.MigrateZTAPIXcloudSampleMargin(db))

	origin := types.QianxingGeminiOrigin
	geminiSources := []string{"gemini-4-hydrogen", "gemini-helium", "gemini-4-neon"}
	ch15 := model.Channel{Id: 15, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Name: "local15", Key: "synthetic", BaseURL: &origin, Models: strings.Join(geminiSources, ","), Group: "default", ZTAPIManaged: true, ZTAPIFamily: model.ZTAPIModelFamilyGemini}
	require.NoError(t, db.Create(&ch15).Error)
	for _, src := range geminiSources {
		require.NoError(t, db.Create(&model.Ability{Group: "default", Model: src, ChannelId: 15, Enabled: true, Weight: 1}).Error)
		require.NoError(t, model.SeedOfflineGemini(db, src))
	}

	engine.GET("/api/pricing", controller.GetPricing)
	engine.GET("/api/market/models", controller.GetPricing)
	engine.GET("/api/user/models", func(c *gin.Context) { c.Set("id", user.Id) }, controller.GetUserModels)

	for _, path := range []string{"/api/pricing", "/api/market/models", "/api/user/models"} {
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		require.Equal(t, 200, rec.Code, path)
		require.NotContains(t, rec.Body.String(), "zt-nano-banana")
		require.Contains(t, rec.Body.String(), "https://aistudio.google.com/docs/pricing#gemini-helium")
	}

	marketItems, err := model.ZTAPIWorkbenchMarket(context.Background())
	require.NoError(t, err)
	visionFound := 0
	for _, m := range marketItems {
		if strings.HasPrefix(m.ModelName, "zt-gemini-") {
			require.True(t, m.SupportsVision, m.ModelName+" must report supports_vision=true in WB market")
			visionFound++
		}
	}
	require.Equal(t, 3, visionFound)

	ch16 := model.Channel{Id: 16, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Name: "local16", Key: "synthetic", BaseURL: &origin, Models: "nano-banana-2,nano-banana-pro", Group: "default", ZTAPIManaged: true, ZTAPIFamily: model.ZTAPIModelFamilyGemini}
	require.NoError(t, db.Create(&ch16).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "nano-banana-pro", ChannelId: 16, Enabled: true, Weight: 1}).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "nano-banana-2", ChannelId: 16, Enabled: true, Weight: 1}).Error)
	require.NoError(t, model.SeedOfflineNanoAt(db, "nano-banana-pro", "0.08"))
	require.NoError(t, model.SeedOfflineNanoAt(db, "nano-banana-2", "0.06"))

	var beforeUser model.User
	require.NoError(t, db.First(&beforeUser, user.Id).Error)

	var jpgBuf bytes.Buffer
	require.NoError(t, jpeg.Encode(&jpgBuf, image.NewGray(image.Rect(0, 0, 1024, 1024)), nil))
	imgBytes := jpgBuf.Bytes()

	client := service.GetHttpClient()
	oldTransport := client.Transport
	t.Cleanup(func() { client.Transport = oldTransport })
	client.Transport = s89SavingsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		body := fmt.Sprintf(`{"modelVersion":"nano-banana-2","candidates":[{"finishReason":"STOP","content":{"parts":[{"inlineData":{"mimeType":"image/jpeg","data":%q}}]}}]}`, base64.StdEncoding.EncodeToString(imgBytes))
		return &http.Response{Request: req, StatusCode: 200, Header: http.Header{common.RequestIdKey: {"wire-s89-wb-nano2-30k"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})

	genReq := httptest.NewRequest("POST", "/v1/images/generations", strings.NewReader(`{"model":"zt-nano-banana-2","prompt":"cup","size":"1024x1024","quality":"standard","n":1,"response_format":"b64_json"}`))
	genReq.Header.Set("Authorization", "Bearer "+key)
	genReq.Header.Set("Content-Type", "application/json")
	genRec := httptest.NewRecorder()
	engine.ServeHTTP(genRec, genReq)
	require.Equal(t, 200, genRec.Code)

	var afterUser model.User
	require.NoError(t, db.First(&afterUser, user.Id).Error)
	require.EqualValues(t, 30000, beforeUser.Quota-afterUser.Quota)

	// Verify multi-ratio 9:16 1K (756x1344) Nano 3 contract with TEXT+IMAGE modality & exact pixel verification.
	require.NoError(t, db.Model(&model.Channel{}).Where("id = 16").Update("models", "nano-banana-2,nano-banana-pro,nano-banana-3").Error)
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "nano-banana-3", ChannelId: 16, Enabled: true, Weight: 1}).Error)
	require.NoError(t, model.SeedOfflineNanoSpecs(db, "nano-banana-3", []model.NanoVerifiedSpec{
		{AspectRatio: "9:16", Resolution: "1K", Width: 756, Height: 1344, SaleUSD: "0.05", SupplierQuota: 100000, AllowGeneration: true, AllowEdit: false},
	}))
	var jpg3 bytes.Buffer
	require.NoError(t, jpeg.Encode(&jpg3, image.NewGray(image.Rect(0, 0, 756, 1344)), nil))
	var captured3 []byte
	client.Transport = s89SavingsRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		captured3, _ = io.ReadAll(req.Body)
		body := fmt.Sprintf(`{"modelVersion":"nano-banana-3","candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"generated"},{"inlineData":{"mimeType":"image/jpeg","data":%q}}]}}]}`, base64.StdEncoding.EncodeToString(jpg3.Bytes()))
		return &http.Response{Request: req, StatusCode: 200, Header: http.Header{common.RequestIdKey: {"wire-s89-wb-nano3-916"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	gen3Req := httptest.NewRequest("POST", "/v1/images/generations", strings.NewReader(`{"model":"zt-nano-banana-3","prompt":"vertical sky","size":"756x1344","quality":"standard","n":1,"response_format":"b64_json"}`))
	gen3Req.Header.Set("Authorization", "Bearer "+key)
	gen3Req.Header.Set("Content-Type", "application/json")
	gen3Rec := httptest.NewRecorder()
	engine.ServeHTTP(gen3Rec, gen3Req)
	require.Equal(t, 200, gen3Rec.Code)
	require.Contains(t, string(captured3), `"TEXT","IMAGE"`)
	require.Contains(t, string(captured3), `"aspectRatio":"9:16"`)

	var endUser model.User
	require.NoError(t, db.First(&endUser, user.Id).Error)
	require.EqualValues(t, 25000, afterUser.Quota-endUser.Quota)
}

type s89SavingsRoundTripFunc func(*http.Request) (*http.Response, error)

func (f s89SavingsRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}
