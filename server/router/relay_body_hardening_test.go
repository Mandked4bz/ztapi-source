package router

import (
	"bytes"
	"compress/gzip"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestHardenedVideoRoutesAuthenticateBeforeBody(t *testing.T) {
	engine := gin.New()
	SetRelayRouter(engine)
	SetVideoRouter(engine)
	var wire bytes.Buffer
	gzipWriter := gzip.NewWriter(&wire)
	_, err := io.WriteString(gzipWriter, `{"prompt":"fixture"}`)
	require.NoError(t, err)
	require.NoError(t, gzipWriter.Close())
	for _, path := range []string{
		"/kling/v1/videos/text2video", "/kling/v1/videos/image2video",
		"/jimeng/?Action=CVSync2AsyncSubmitTask", "/jimeng/",
	} {
		t.Run(path, func(t *testing.T) {
			body := &hardeningCountingBody{Reader: bytes.NewReader(wire.Bytes())}
			req := httptest.NewRequest(http.MethodPost, path, body)
			req.Header.Set("Content-Type", gin.MIMEJSON)
			req.Header.Set("Content-Encoding", "gzip")
			out := httptest.NewRecorder()
			engine.ServeHTTP(out, req)
			require.Equal(t, http.StatusUnauthorized, out.Code, out.Body.String())
			require.Zero(t, body.reads)
		})
	}
	body := &hardeningCountingBody{Reader: bytes.NewReader(wire.Bytes())}
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", body)
	req.Header.Set("Content-Type", gin.MIMEJSON)
	req.Header.Set("Content-Encoding", "gzip")
	out := httptest.NewRecorder()
	engine.ServeHTTP(out, req)
	require.Equal(t, http.StatusUnauthorized, out.Code, out.Body.String())
	require.Positive(t, body.reads, "unrelated routes retain the global decode middleware")
}

func TestHardenedImageEditRoutesShareBodyLimit(t *testing.T) {
	oldLimit := constant.MaxRequestBodyMB
	constant.MaxRequestBodyMB = 1
	t.Cleanup(func() { constant.MaxRequestBodyMB = oldLimit })
	oldCache := common.GetDiskCacheConfig()
	disk := oldCache
	disk.Path = t.TempDir()
	common.SetDiskCacheConfig(disk)
	t.Cleanup(func() { common.SetDiskCacheConfig(oldCache) })

	initializeRouterRelayTestColumnNames(t)
	db, plain := setupTrustedProxyTokenTest(t, "203.0.113.10/32")
	engine := gin.New()
	SetRelayRouter(engine)
	post := func(path, contentType string, body io.Reader, status int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, path, body)
		req.RemoteAddr = "203.0.113.10:43123"
		req.Header.Set("Authorization", "Bearer "+plain)
		req.Header.Set("Content-Type", contentType)
		out := httptest.NewRecorder()
		engine.ServeHTTP(out, req)
		require.Equal(t, status, out.Code, "%s: %s", path, out.Body.String())
	}
	var form bytes.Buffer
	multipartWriter := multipart.NewWriter(&form)
	require.NoError(t, multipartWriter.WriteField("model", "image-fixture"))
	image, err := multipartWriter.CreateFormFile("image", "fixture.png")
	require.NoError(t, err)
	_, err = image.Write(make([]byte, 1<<20))
	require.NoError(t, err)
	require.NoError(t, multipartWriter.Close())
	json := `{"model":"image-fixture"}` + strings.Repeat(" ", 1<<20)
	paths := []string{
		"/v1/images/edits", "/v1/v1/images/edits",
		"/v1/openai/images/edits", "/v1/openai/v1/images/edits",
		"/v1/anthropic/images/edits", "/v1/anthropic/v1/images/edits",
	}
	for _, path := range paths {
		post(path, multipartWriter.FormDataContentType(), bytes.NewReader(form.Bytes()), http.StatusRequestEntityTooLarge)
		post(path, gin.MIMEJSON, strings.NewReader(json), http.StatusRequestEntityTooLarge)
	}
	now := common.GetTimestamp()
	require.NoError(t, db.Model(&model.Token{}).Where("key_hash = ?", common.HashZTAPIKey(plain)).Updates(map[string]any{
		"name": model.ZTAPIWorkbenchImageKeyPrefix + "fixture", "workbench_only": true, "unlimited_quota": false,
		"group": "default", "model_limits_enabled": true, "model_limits": model.ZTAPIYunxinImage2PublicName,
		"created_time": now - 1, "expired_time": now + 60,
	}).Error)
	for _, path := range paths[1:] {
		post(path, gin.MIMEJSON, strings.NewReader("{}"), http.StatusForbidden)
	}
	post(paths[0], gin.MIMEJSON, strings.NewReader(json), http.StatusRequestEntityTooLarge)
}

type hardeningCountingBody struct {
	io.Reader
	reads int
}

func (body *hardeningCountingBody) Read(p []byte) (int, error) {
	body.reads++
	return body.Reader.Read(p)
}
