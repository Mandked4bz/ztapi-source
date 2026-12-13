package middleware

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestZTAPIImageEditUploadBudget(t *testing.T) {
	var limiter ztapiImageEditUploadLimiter
	max := int64(ztapiMultiRefImageEditBodyLimit)
	for i := 0; i < 5; i++ {
		upload, err := limiter.acquire(-1, max)
		require.NoError(t, err, "max-size request %d must be admitted", i+1)
		// Unknown length, like a request with Content-Length at the cap, reserves both copies.
		require.Equal(t, int64(2*(i+1))*max, limiter.reserved)
		defer upload.release()
	}
	_, err := limiter.acquire(max, max)
	require.ErrorIs(t, err, errZTAPIImageEditUploadBusy)

	var small ztapiImageEditUploadLimiter
	for i := 0; i < 16; i++ {
		upload, err := small.acquire(1, max)
		require.NoError(t, err)
		defer upload.release()
	}
	_, err = small.acquire(1, max)
	require.ErrorIs(t, err, errZTAPIImageEditUploadBusy)
}

func TestZTAPIImageEditUploadRejectsBeforeReadAndChecksLength(t *testing.T) {
	engine := ztapiImageEditTestRouter(t)
	max := int64(ztapiMultiRefImageEditBodyLimit)
	for i := 0; i < 5; i++ {
		upload, err := ztapiImageEditUploads.acquire(-1, max)
		require.NoError(t, err)
		t.Cleanup(upload.release)
	}
	reads := 0
	post := func(declared int64) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/images/edits",
			ztapiImageEditTestReader(func(p []byte) (int, error) {
				reads++
				require.Equal(t, 1, reads)
				return copy(p, "more than advertised"), io.EOF
			}))
		req.Header.Set("Content-Type", "multipart/form-data; boundary=fixture")
		req.ContentLength = declared
		out := httptest.NewRecorder()
		engine.ServeHTTP(out, req)
		require.Equal(t, http.StatusTooManyRequests, out.Code)
		require.Contains(t, out.Body.String(), "image_edit_upload_busy")
		return out
	}
	post(-1)
	require.Zero(t, reads, "full quota must not touch the body")
	require.NoDirExists(t, common.GetDiskCacheDir())

	// Leave exactly enough budget for the declared byte, but not the real data.
	remaining := int64(1<<30) - ztapiImageEditUploads.reserved
	filler, err := ztapiImageEditUploads.acquire(remaining/2-1, max)
	require.NoError(t, err)
	t.Cleanup(filler.release)
	reserved := ztapiImageEditUploads.reserved
	post(1)
	require.Equal(t, 1, reads)
	require.Equal(t, reserved, ztapiImageEditUploads.reserved)
	requireZTAPIImageEditTempEmpty(t)
}

func TestZTAPIImageEditUploadCleanupOnEarlyErrorAndCancel(t *testing.T) {
	engine := ztapiImageEditTestRouter(t)
	var data bytes.Buffer
	multipartWriter := multipart.NewWriter(&data)
	require.NoError(t, multipartWriter.WriteField("model", "one"))
	require.NoError(t, multipartWriter.WriteField("model", "two"))
	part, err := multipartWriter.CreateFormFile("image", "fixture.png")
	require.NoError(t, err)
	_, err = part.Write(make([]byte, 2<<20))
	require.NoError(t, err)
	require.NoError(t, multipartWriter.Close())
	req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", &data)
	req.Header.Set("Content-Type", multipartWriter.FormDataContentType())
	out := httptest.NewRecorder()
	engine.ServeHTTP(out, req)
	require.Equal(t, http.StatusBadRequest, out.Code)
	require.Zero(t, ztapiImageEditUploads.active)
	require.Zero(t, ztapiImageEditUploads.reserved)
	requireZTAPIImageEditTempEmpty(t)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	reads := 0
	req = httptest.NewRequest(http.MethodPost, "/v1/images/edits",
		ztapiImageEditTestReader(func(p []byte) (int, error) {
			reads++
			if reads == 1 {
				return copy(p, "partial"), nil
			}
			cancel()
			return 0, ctx.Err()
		})).WithContext(ctx)
	req.Header.Set("Content-Type", multipartWriter.FormDataContentType())
	out = httptest.NewRecorder()
	engine.ServeHTTP(out, req)
	require.Equal(t, 2, reads)
	require.Zero(t, ztapiImageEditUploads.active)
	require.Zero(t, ztapiImageEditUploads.reserved)
	requireZTAPIImageEditTempEmpty(t)
}

func TestZTAPIImageEditUploadReusesAdmittedSpool(t *testing.T) {
	ztapiImageEditTestRouter(t) // Isolate the raw spool and multipart temp directories.
	var data bytes.Buffer
	writer := multipart.NewWriter(&data)
	require.NoError(t, writer.WriteField("model", "fixture"))
	part, err := writer.CreateFormFile("image", "fixture.png")
	require.NoError(t, err)
	_, err = part.Write(make([]byte, 2<<20))
	require.NoError(t, err)
	require.NoError(t, writer.Close())

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", &data)
	c.Request.Header.Set("Content-Type", writer.FormDataContentType())
	c.Request.ContentLength = 1 // A decoded body may be larger than its wire length.
	upload, err := admitZTAPIImageEditUpload(c)
	require.NoError(t, err)
	defer upload.release()
	defer common.CleanupBodyStorage(c)
	size, err := prepareZTAPIImageEditForm(c, upload)
	require.NoError(t, err)
	defer c.Request.MultipartForm.RemoveAll()
	require.Greater(t, size, int64(2<<20))
	require.Equal(t, size*2, ztapiImageEditUploads.reserved)

	first, err := common.GetBodyStorage(c)
	require.NoError(t, err)
	require.True(t, first.IsDisk())
	_, err = first.Seek(7, io.SeekStart)
	require.NoError(t, err)
	second, err := common.GetBodyStorage(c)
	require.NoError(t, err)
	require.Same(t, first, second)
	offset, err := second.Seek(0, io.SeekCurrent)
	require.NoError(t, err)
	require.Zero(t, offset)
}

func TestZTAPIImageEditNonMultipartUsesSharedDiskBudget(t *testing.T) {
	ztapiImageEditTestRouter(t)
	const body = `{"model":"image-fixture"}`
	engine := gin.New()
	engine.POST("/v1/images/edits", ZTAPIImageEditNonMultipartBodyGuard(), func(c *gin.Context) {
		storage, err := common.GetBodyStorage(c)
		require.NoError(t, err)
		require.True(t, storage.IsDisk())
		require.Equal(t, int64(len(body))*2, ztapiImageEditUploads.reserved)
		data, err := storage.Bytes()
		require.NoError(t, err)
		require.Equal(t, body, string(data))
		c.Status(http.StatusNoContent)
	})
	post := func(reader io.Reader, length int64) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/images/edits", reader)
		req.Header.Set("Content-Type", gin.MIMEJSON)
		req.ContentLength = length
		out := httptest.NewRecorder()
		engine.ServeHTTP(out, req)
		return out
	}
	out := post(bytes.NewBufferString(body), int64(len(body)))
	require.Equal(t, http.StatusNoContent, out.Code, out.Body.String())
	require.Zero(t, ztapiImageEditUploads.active)
	require.Zero(t, ztapiImageEditUploads.reserved)
	requireZTAPIImageEditTempEmpty(t)

	for i := 0; i < ztapiImageEditUploadSlots; i++ {
		slot, err := ztapiImageEditUploads.acquire(1, ztapiMultiRefImageEditBodyLimit)
		require.NoError(t, err)
		t.Cleanup(slot.release)
	}
	out = post(ztapiImageEditTestReader(func([]byte) (int, error) {
		t.Error("busy guard read the body")
		return 0, io.EOF
	}), int64(len(body)))
	require.Equal(t, http.StatusTooManyRequests, out.Code, out.Body.String())
	requireZTAPIImageEditTempEmpty(t)
}

type ztapiImageEditTestReader func([]byte) (int, error)

func (r ztapiImageEditTestReader) Read(p []byte) (int, error) { return r(p) }

func requireZTAPIImageEditTempEmpty(t *testing.T) {
	t.Helper()
	dir := common.GetDiskCacheDir()
	for _, root := range []string{filepath.Dir(dir), dir} {
		entries, err := os.ReadDir(root)
		if os.IsNotExist(err) {
			continue
		}
		require.NoError(t, err)
		for _, entry := range entries {
			require.True(t, entry.IsDir() && filepath.Join(root, entry.Name()) == dir, "leftover upload file: %s", entry.Name())
		}
	}
}

func ztapiImageEditTestRouter(t *testing.T) *gin.Engine {
	t.Helper()
	translate := common.TranslateMessage
	t.Cleanup(func() { common.TranslateMessage = translate })
	require.NoError(t, i18n.Init())
	config := common.GetDiskCacheConfig()
	t.Cleanup(func() { common.SetDiskCacheConfig(config) })
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	t.Setenv("TEMP", temp)
	t.Setenv("TMP", temp)
	settings := config
	settings.Path = temp
	common.SetDiskCacheConfig(settings)
	require.Zero(t, ztapiImageEditUploads.active)
	engine := gin.New()
	engine.POST("/v1/images/edits", func(c *gin.Context) { c.Set("token_id", 1) },
		Distribute(), func(c *gin.Context) { t.Error("rejected upload reached the relay") })
	return engine
}
