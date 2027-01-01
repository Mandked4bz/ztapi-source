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
	"os"
	"os/exec"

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
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type p05Transport func(*http.Request) (*http.Response, error)

func (f p05Transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestS89P05RC88(t *testing.T) {
	if os.Getenv("S89_RC88_SRC") == "" {
		t.Skip("read-only RC88 tree required")
	}
	t.Setenv("ZTAPI_HEALTH_ENABLED", "false")
	// Mirror the main catalog's display rate in this isolated process only.
	// The old standalone WB user handler (not the market route) defaults to 7.3.
	previousRate := operation_setting.USDExchangeRate
	t.Cleanup(func() { operation_setting.USDExchangeRate = previousRate })
	operation_setting.USDExchangeRate = 7
	t.Setenv("ZTAPI_UPSTREAM_MASTER_KEY", strings.Repeat("synthetic", 5))
	t.Setenv("ZTAPI_PROFIT_PUBLICATION_HMAC", strings.Repeat("4c", 32))
	trans := common.TranslateMessage
	t.Cleanup(func() { common.TranslateMessage = trans })
	require.NoError(t, i18n.Init())
	if service.GetHttpClient() == nil {
		service.InitHttpClient()
	}

	db, engine, user, _, key := partialImageRouterFixture(t, "https://fixture.invalid")
	require.NoError(t, db.AutoMigrate(&model.Model{}, &model.Vendor{}, &model.ZTAPIModelVerification{}))
	require.NoError(t, model.MigrateZTAPIHealth(db))
	require.NoError(t, model.MigrateZTAPIXcloudSampleMargin(db))
	origin := types.QianxingGeminiOrigin
	for id, sources := range map[int][]string{15: {"gemini-4-hydrogen", "gemini-helium", "gemini-4-neon"}, 16: {"nano-banana-2", "nano-banana-pro"}} {
		ch := model.Channel{Id: id, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Name: fmt.Sprintf("local%d", id), Key: "synthetic", BaseURL: &origin, Models: strings.Join(sources, ","), Group: "default", ZTAPIManaged: true, ZTAPIFamily: model.ZTAPIModelFamilyGemini}
		require.NoError(t, db.Create(&ch).Error)
		for _, source := range sources {
			require.NoError(t, db.Create(&model.Ability{Group: "default", Model: source, ChannelId: id, Enabled: true, Weight: 1}).Error)
			seed := model.SeedOfflineNano
			if id == 15 {
				seed = model.SeedOfflineGemini
			}
			require.NoError(t, seed(db, source))
		}
	}
	engine.GET("/api/pricing", controller.GetPricing)
	engine.GET("/api/market/models", controller.GetPricing)
	engine.GET("/api/user/models", func(c *gin.Context) { c.Set("id", user.Id) }, controller.GetUserModels)
	packet := map[string]json.RawMessage{}
	for _, path := range []string{"/api/pricing", "/api/market/models", "/api/user/models"} {
		r := httptest.NewRecorder()
		engine.ServeHTTP(r, httptest.NewRequest("GET", path, nil))
		require.Equal(t, 200, r.Code)
		require.True(t, json.Valid(r.Body.Bytes()) && strings.Contains(r.Body.String(), "zt-nano-banana-2"), path)
		packet[path] = r.Body.Bytes()
	}
	node := func(in any) []byte {
		cmd := exec.Command("node", "testdata/s89-p05.mjs")
		data, e := json.Marshal(in)
		require.NoError(t, e)
		cmd.Stdin = bytes.NewReader(data)
		var errs bytes.Buffer
		cmd.Stderr = &errs
		out, e := cmd.Output()
		if e != nil {
			t.Fatal(e, errs.String()[:min(650, errs.Len())])
		}
		return out
	}
	encode := func(w, h int) []byte {
		var b bytes.Buffer
		require.NoError(t, jpeg.Encode(&b, image.NewGray(image.Rect(0, 0, w, h)), nil))
		return b.Bytes()
	}
	reference := encode(256, 3000)
	img := encode(1024, 1024)
	var requests []struct {
		Source, Path, Type string
		Body               []byte
	}
	require.NoError(t, json.Unmarshal(node(gin.H{"catalogs": packet, "reference": reference}), &requests))
	require.Len(t, requests, 4)
	client := service.GetHttpClient()
	old := client.Transport
	t.Cleanup(func() { client.Transport = old })
	calls := 0
	results := []json.RawMessage{}
	for _, wire := range requests {
		client.Transport = p05Transport(func(req *http.Request) (*http.Response, error) {
			calls++
			require.Equal(t, origin+"/v1beta/models/"+wire.Source+":generateContent", req.URL.String())
			raw, e := io.ReadAll(req.Body)
			require.NoError(t, e)
			require.Equal(t, wire.Path == "/images/edits", bytes.Contains(raw, []byte(base64.StdEncoding.EncodeToString(reference))))
			body := fmt.Sprintf(`{"modelVersion":%q,"candidates":[{"finishReason":"STOP","content":{"parts":[{"inlineData":{"mimeType":"image/jpeg","data":%q}}]}}]}`, wire.Source, base64.StdEncoding.EncodeToString(img))
			return &http.Response{Request: req, StatusCode: 200, Header: http.Header{common.RequestIdKey: {fmt.Sprintf("wire-p05-%d", calls)}}, Body: io.NopCloser(strings.NewReader(body))}, nil
		})
		req := httptest.NewRequest("POST", "/v1"+wire.Path, bytes.NewReader(wire.Body))
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", wire.Type)
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		require.Equal(t, 200, rec.Code, wire.Source+wire.Path)
		var result struct {
			Data []struct {
				Data []byte `json:"b64_json"`
			}
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &result))
		require.Len(t, result.Data, 1)
		require.True(t, bytes.Equal(img, result.Data[0].Data))
		bitmap, e := jpeg.Decode(bytes.NewReader(result.Data[0].Data))
		require.NoError(t, e)
		require.Equal(t, image.Rect(0, 0, 1024, 1024), bitmap.Bounds())
		results = append(results, rec.Body.Bytes())
	}
	require.Equal(t, 4, calls)
	require.Equal(t, "OK", string(node(gin.H{"results": results, "jpeg": img})))
	// Warm aliases must not survive a trip or a missing gate. No cache flush here.
	require.NoError(t, db.Model(&model.NanoGate{}).Where("public=?", "zt-nano-banana-pro").Update("paused", true).Error)
	require.NoError(t, db.Where("public=?", "zt-nano-banana-2").Delete(&model.NanoGate{}).Error)
	for path := range packet {
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		require.Equal(t, 200, rec.Code)
		require.Contains(t, rec.Body.String(), "zt-gemini-4-neon")
		require.NotContains(t, rec.Body.String(), "zt-nano-banana")
	}
	for _, wire := range requests {
		if wire.Path != "/images/generations" {
			continue
		}
		req := httptest.NewRequest("POST", "/v1"+wire.Path, bytes.NewReader(wire.Body))
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", wire.Type)
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, req)
		require.GreaterOrEqual(t, rec.Code, 400)
		require.Equal(t, 4, calls)
	}
	if path := os.Getenv("S89_CATALOG_FIXTURE"); path != "" {
		data, e := json.Marshal(gin.H{"catalogs": packet, "result": results[0]})
		require.NoError(t, e)
		require.NoError(t, os.WriteFile(path, data, 0600))
	}
	t.Log("RC88: 3 catalogs; Nano 2/Pro generate/edit JPEG x4, 256x3000 reference")
}
