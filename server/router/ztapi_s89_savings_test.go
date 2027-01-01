//go:build s89offline

package router

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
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

	// Reject unsustainable below-floor Nano 3 style tariff ($0.030 < floor on ¥0.20 cost).
	_, _, ok := model.NanoSaleTariff("0.03")
	require.False(t, ok, "unsustainable sub-cost tariff must fail profit floor")
	qPro, _, okPro := model.NanoSaleTariff("0.08")
	require.True(t, okPro)
	require.EqualValues(t, 40000, qPro)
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

	// Phase 1: Standalone Gemini-4 3-model release candidate (no NanoGate, no Channel #16).
	for _, path := range []string{"/api/pricing", "/api/market/models", "/api/user/models"} {
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		require.Equal(t, 200, rec.Code, path)
		body := rec.Body.String()
		require.NotContains(t, body, "zt-nano-banana", "unseeded Nano must stay fail-closed hidden")
		for _, expected := range []string{
			"zt-gemini-4-hydrogen",
			"zt-gemini-helium",
			"zt-gemini-4-neon",
			"https://aistudio.google.com/docs/pricing#gemini-4-hydrogen",
			"https://aistudio.google.com/docs/pricing#gemini-helium",
			"https://aistudio.google.com/docs/pricing#gemini-4-neon",
		} {
			require.Contains(t, body, expected, path)
		}
	}

	catalogItems, err := model.ListZTAPIPublicCatalog()
	require.NoError(t, err)
	foundGemini := 0
	for _, item := range catalogItems {
		if !strings.HasPrefix(item.ModelName, "zt-gemini-") {
			continue
		}
		foundGemini++
		require.True(t, item.SupportsVision, item.ModelName+" must advertise verified vision support")
		require.Equal(t, "token", item.BillingRule)
		require.Equal(t, []string{"input_tokens", "output_tokens"}, item.BillingDimensions, "unverified cache must not be advertised")
		require.NotContains(t, item.SaleUSD, "cache_read")
		require.NotContains(t, item.OfficialUSD, "cache_read")
		require.NotNil(t, item.OfficialReference)
		if item.ModelName == "zt-gemini-4-neon" {
			require.Equal(t, map[string]string{"input_tokens": "1.2", "output_tokens": "6"}, item.SaleUSD)
			require.Equal(t, map[string]string{"input_tokens": "3", "output_tokens": "15"}, item.OfficialUSD)
		} else {
			require.Equal(t, map[string]string{"input_tokens": "0.6", "output_tokens": "3"}, item.SaleUSD)
			require.Equal(t, map[string]string{"input_tokens": "1.5", "output_tokens": "7.5"}, item.OfficialUSD)
		}
	}
	require.Equal(t, 3, foundGemini)

	// Phase 2: Enable Nano Pro @ 0.08 U (40,000 quota) and Nano 2 @ 0.06 U (30,000 quota) and verify exact settlement + official image-output benchmarks.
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
	client.Transport = ztapiImageOfflineTransport(func(req *http.Request) (*http.Response, error) {
		body := fmt.Sprintf(`{"modelVersion":"nano-banana-2","candidates":[{"finishReason":"STOP","content":{"parts":[{"inlineData":{"mimeType":"image/jpeg","data":%q}}]}}]}`, base64.StdEncoding.EncodeToString(imgBytes))
		return &http.Response{Request: req, StatusCode: 200, Header: http.Header{common.RequestIdKey: {"wire-s89-nano2-30k"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})

	genReq := httptest.NewRequest("POST", "/v1/images/generations", strings.NewReader(`{"model":"zt-nano-banana-2","prompt":"cup","size":"1024x1024","quality":"standard","n":1,"response_format":"b64_json"}`))
	genReq.Header.Set("Authorization", "Bearer "+key)
	genReq.Header.Set("Content-Type", "application/json")
	genRec := httptest.NewRecorder()
	engine.ServeHTTP(genRec, genReq)
	require.Equal(t, 200, genRec.Code)

	var afterUser model.User
	require.NoError(t, db.First(&afterUser, user.Id).Error)
	require.EqualValues(t, 30000, beforeUser.Quota-afterUser.Quota, "zt-nano-banana-2 @ 0.06 U must deduct exact 30,000 quota")

	packet := map[string]json.RawMessage{}
	for _, path := range []string{"/api/pricing", "/api/market/models", "/api/user/models"} {
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		require.Equal(t, 200, rec.Code, path)
		packet[path] = rec.Body.Bytes()
	}
	if outPath := os.Getenv("S89_SAVINGS_FIXTURE"); outPath != "" {
		raw, e := json.Marshal(gin.H{"catalogs": packet})
		require.NoError(t, e)
		require.NoError(t, os.WriteFile(outPath, raw, 0600))
	}
}

func TestS89MultiRatioNanoAndYunxinMatrix(t *testing.T) {
	t.Setenv("ZTAPI_HEALTH_ENABLED", "false")
	t.Setenv("ZTAPI_UPSTREAM_MASTER_KEY", strings.Repeat("synthetic", 5))
	t.Setenv("ZTAPI_PROFIT_PUBLICATION_HMAC", strings.Repeat("4c", 32))
	trans := common.TranslateMessage
	t.Cleanup(func() { common.TranslateMessage = trans })
	require.NoError(t, i18n.Init())
	if service.GetHttpClient() == nil {
		service.InitHttpClient()
	}

	// 1. Yunxin 2.5 Flare/Sunburst verified custom OpenAI 16px ratios pass, while gpt-image-2 rejects custom 9:16.
	_, _, err := types.BuildZTAPIYunxinImageVerifiedMatrixProtocol20270101("gpt-image-2", []types.ZTAPIYunxinImageVerifiedTier{
		{Size: "864x1536", AspectRatio: "9:16", Quality: "high", AllowGeneration: true},
	})
	require.Error(t, err, "gpt-image-2 officially supports only 3 standard sizes")

	// Asymmetric edit without edit verification on 9:16 is rejected on Yunxin V3, requiring symmetric gen+edit proof per admitted tier.
	_, _, err = types.BuildZTAPIYunxinImageVerifiedMatrixProtocol20270101("gpt-image-2.5-flare", []types.ZTAPIYunxinImageVerifiedTier{
		{Size: "1024x1024", AspectRatio: "1:1", Quality: "low", AllowGeneration: true, AllowEdit: true},
		{Size: "864x1536", AspectRatio: "9:16", Quality: "high", AllowGeneration: true, AllowEdit: false},
	})
	require.Error(t, err)

	flareContract, _, err := types.BuildZTAPIYunxinImageVerifiedMatrixProtocol20270101("gpt-image-2.5-flare", []types.ZTAPIYunxinImageVerifiedTier{
		{Size: "1024x1024", AspectRatio: "1:1", Quality: "low", AllowGeneration: true, AllowEdit: true},
		{Size: "864x1536", AspectRatio: "9:16", Quality: "high", AllowGeneration: true, AllowEdit: true},
		{Size: "1536x864", AspectRatio: "16:9", Quality: "high", AllowGeneration: true, AllowEdit: true},
	})
	require.NoError(t, err)
	require.Equal(t, []string{"1024x1024", "1536x864", "864x1536"}, flareContract.Capabilities.Sizes)
	require.True(t, types.IsZTAPIYunxinImageMultiRefProtocol20261211(flareContract))
	require.Len(t, flareContract.Reservations, 6)

	// 2. Nano multi-ratio + multi-resolution + asymmetric generation/edit contract.
	w916, h916, ok := model.NanoOfficialDimensions("nano-banana-2", "9:16", "1K")
	require.True(t, ok)
	require.Equal(t, 768, w916)
	require.Equal(t, 1376, h916)
	w9162k, h9162k, ok := model.NanoOfficialDimensions("nano-banana-2", "9:16", "2K")
	require.True(t, ok)
	require.Equal(t, 1536, w9162k)
	require.Equal(t, 2752, h9162k)
	w3, h3, ok := model.NanoOfficialDimensions("nano-banana-3", "9:16", "1K")
	require.True(t, ok)
	require.Equal(t, 756, w3)
	require.Equal(t, 1344, h3)

	db, engine, user, _, key := partialImageRouterFixture(t, "https://fixture.invalid")
	require.NoError(t, db.AutoMigrate(&model.Model{}, &model.Vendor{}, &model.ZTAPIModelVerification{}))
	require.NoError(t, model.MigrateZTAPIHealth(db))
	require.NoError(t, model.MigrateZTAPIXcloudSampleMargin(db))

	origin := types.QianxingGeminiOrigin
	ch16 := model.Channel{Id: 16, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Name: "local16", Key: "synthetic", BaseURL: &origin, Models: "nano-banana-2,nano-banana-3", Group: "default", ZTAPIManaged: true, ZTAPIFamily: model.ZTAPIModelFamilyGemini}
	require.NoError(t, db.Create(&ch16).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "nano-banana-2", ChannelId: 16, Enabled: true, Weight: 1}).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: "nano-banana-3", ChannelId: 16, Enabled: true, Weight: 1}).Error)

	require.NoError(t, model.SeedOfflineNanoSpecs(db, "nano-banana-2", []model.NanoVerifiedSpec{
		{AspectRatio: "1:1", Resolution: "1K", Width: 1024, Height: 1024, SaleUSD: "0.06", SupplierQuota: 100000, AllowGeneration: true, AllowEdit: true},
		{AspectRatio: "9:16", Resolution: "1K", Width: 768, Height: 1376, SaleUSD: "0.06", SupplierQuota: 100000, AllowGeneration: true, AllowEdit: false},
		{AspectRatio: "16:9", Resolution: "1K", Width: 1376, Height: 768, SaleUSD: "0.06", SupplierQuota: 100000, AllowGeneration: true, AllowEdit: false},
		{AspectRatio: "9:16", Resolution: "2K", Width: 1536, Height: 2752, SaleUSD: "0.08", SupplierQuota: 100000, AllowGeneration: true, AllowEdit: false},
	}))

	engine.GET("/api/pricing", controller.GetPricing)
	engine.GET("/api/user/models", func(c *gin.Context) { c.Set("id", user.Id) }, controller.GetUserModels)

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest("GET", "/api/user/models", nil))
	require.Equal(t, 200, rec.Code)
	require.Contains(t, rec.Body.String(), `"768x1376"`)
	require.Contains(t, rec.Body.String(), `"1536x2752"`)
	require.Contains(t, rec.Body.String(), `"allowed_requests"`)
	require.Contains(t, rec.Body.String(), `"0.067"`)
	require.Contains(t, rec.Body.String(), `"0.101"`)

	var beforeUser model.User
	require.NoError(t, db.First(&beforeUser, user.Id).Error)

	// Reject edit on generation-only 9:16 (768x1376) with HTTP 400 and zero wallet deduction.
	var editBuf bytes.Buffer
	mw := multipart.NewWriter(&editBuf)
	require.NoError(t, mw.WriteField("model", "zt-nano-banana-2"))
	require.NoError(t, mw.WriteField("prompt", "vertical poster"))
	require.NoError(t, mw.WriteField("size", "768x1376"))
	fw, err := mw.CreateFormFile("image", "ref.jpg")
	require.NoError(t, err)
	require.NoError(t, jpeg.Encode(fw, image.NewGray(image.Rect(0, 0, 128, 128)), nil))
	require.NoError(t, mw.Close())

	editReq := httptest.NewRequest("POST", "/v1/images/edits", &editBuf)
	editReq.Header.Set("Authorization", "Bearer "+key)
	editReq.Header.Set("Content-Type", mw.FormDataContentType())
	editRec := httptest.NewRecorder()
	engine.ServeHTTP(editRec, editReq)
	require.Equal(t, 400, editRec.Code)

	var midUser model.User
	require.NoError(t, db.First(&midUser, user.Id).Error)
	require.Equal(t, beforeUser.Quota, midUser.Quota, "rejected unverified edit ratio must charge 0 quota")

	// Generation on 9:16 2K (1536x2752) forwards aspectRatio=9:16, imageSize=2K, verifies 1536x2752 JPEG, and charges exact 40,000 quota (0.08 U).
	var jpg2k bytes.Buffer
	require.NoError(t, jpeg.Encode(&jpg2k, image.NewGray(image.Rect(0, 0, 1536, 2752)), nil))
	img2kBytes := jpg2k.Bytes()

	var capturedUpstream []byte
	client := service.GetHttpClient()
	oldTransport := client.Transport
	t.Cleanup(func() { client.Transport = oldTransport })
	client.Transport = ztapiImageOfflineTransport(func(req *http.Request) (*http.Response, error) {
		capturedUpstream, _ = io.ReadAll(req.Body)
		body := fmt.Sprintf(`{"modelVersion":"nano-banana-2","candidates":[{"finishReason":"STOP","content":{"parts":[{"inlineData":{"mimeType":"image/jpeg","data":%q}}]}}]}`, base64.StdEncoding.EncodeToString(img2kBytes))
		return &http.Response{Request: req, StatusCode: 200, Header: http.Header{common.RequestIdKey: {"wire-s89-nano2-916-2k"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})

	gen2kReq := httptest.NewRequest("POST", "/v1/images/generations", strings.NewReader(`{"model":"zt-nano-banana-2","prompt":"tall neon tower","size":"1536x2752","quality":"standard","n":1,"response_format":"b64_json"}`))
	gen2kReq.Header.Set("Authorization", "Bearer "+key)
	gen2kReq.Header.Set("Content-Type", "application/json")
	gen2kRec := httptest.NewRecorder()
	engine.ServeHTTP(gen2kRec, gen2kReq)
	require.Equal(t, 200, gen2kRec.Code)
	require.Contains(t, string(capturedUpstream), `"aspectRatio":"9:16"`)
	require.Contains(t, string(capturedUpstream), `"imageSize":"2K"`)

	var afterUser model.User
	require.NoError(t, db.First(&afterUser, user.Id).Error)
	require.EqualValues(t, 40000, midUser.Quota-afterUser.Quota, "9:16 2K @ 0.08 U must deduct exact 40,000 quota")

	// Nano 3 9:16 1K (756x1344) sends TEXT+IMAGE responseModalities and settles exact 25,000 quota (0.05 U, above official $0.0336 -> 0 savings badge).
	require.NoError(t, model.SeedOfflineNanoSpecs(db, "nano-banana-3", []model.NanoVerifiedSpec{
		{AspectRatio: "9:16", Resolution: "1K", Width: 756, Height: 1344, SaleUSD: "0.05", SupplierQuota: 100000, AllowGeneration: true, AllowEdit: false},
	}))
	var jpg3 bytes.Buffer
	require.NoError(t, jpeg.Encode(&jpg3, image.NewGray(image.Rect(0, 0, 756, 1344)), nil))
	var captured3 []byte
	client.Transport = ztapiImageOfflineTransport(func(req *http.Request) (*http.Response, error) {
		captured3, _ = io.ReadAll(req.Body)
		body := fmt.Sprintf(`{"modelVersion":"nano-banana-3","candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"generated"},{"inlineData":{"mimeType":"image/jpeg","data":%q}}]}}]}`, base64.StdEncoding.EncodeToString(jpg3.Bytes()))
		return &http.Response{Request: req, StatusCode: 200, Header: http.Header{common.RequestIdKey: {"wire-s89-main-nano3-916"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	gen3Req := httptest.NewRequest("POST", "/v1/images/generations", strings.NewReader(`{"model":"zt-nano-banana-3","prompt":"vertical sky","size":"756x1344","quality":"standard","n":1,"response_format":"b64_json"}`))
	gen3Req.Header.Set("Authorization", "Bearer "+key)
	gen3Req.Header.Set("Content-Type", "application/json")
	gen3Rec := httptest.NewRecorder()
	engine.ServeHTTP(gen3Rec, gen3Req)
	require.Equal(t, 200, gen3Rec.Code)
	require.Contains(t, string(captured3), `"TEXT","IMAGE"`)
	require.Contains(t, string(captured3), `"aspectRatio":"9:16"`)

	var finalUser model.User
	require.NoError(t, db.First(&finalUser, user.Id).Error)
	require.EqualValues(t, 25000, afterUser.Quota-finalUser.Quota)
}
