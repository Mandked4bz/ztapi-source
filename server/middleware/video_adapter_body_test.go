package middleware

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/andybalholm/brotli"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestVideoAdapterNormalizedJSON(t *testing.T) {
	for _, tc := range []struct {
		name, target, body, encoding, wantMethod, wantPath string
		adapter                                            gin.HandlerFunc
	}{
		{"Kling gzip", "/kling", `{"model_name":"video-fixture","prompt":"test"}`, "gzip", http.MethodPost, "/v1/video/generations", KlingRequestConvert()},
		{"Jimeng Brotli", "/jimeng/?Action=CVSync2AsyncSubmitTask", `{"req_key":"video-fixture","prompt":"test"}`, "br", http.MethodPost, "/v1/video/generations", JimengRequestConvert()},
		{"Jimeng fetch", "/jimeng/?Action=CVSync2AsyncGetResult", `{"req_key":"video-fixture","prompt":"test","task_id":"fixture"}`, "", http.MethodGet, "/v1/video/generations/fixture", JimengRequestConvert()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			engine := gin.New()
			engine.Use(BodyStorageCleanup())
			path := strings.SplitN(tc.target, "?", 2)[0]
			engine.POST(path, tc.adapter, func(c *gin.Context) {
				require.Equal(t, tc.wantMethod, c.Request.Method)
				require.Equal(t, tc.wantPath, c.Request.URL.Path)
				require.Empty(t, c.GetHeader("Content-Encoding"))
				var converted map[string]any
				require.NoError(t, common.UnmarshalBodyReusable(c, &converted))
				require.Equal(t, "video-fixture", converted["model"])
				require.Equal(t, "test", converted["prompt"])
				var metadata map[string]any
				require.NoError(t, common.Unmarshal([]byte(tc.body), &metadata))
				require.Equal(t, metadata, converted["metadata"])
				if tc.wantMethod == http.MethodGet {
					require.Equal(t, "fixture", c.GetString("task_id"))
				}
				c.Status(http.StatusNoContent)
			})
			var wire bytes.Buffer
			var writer io.WriteCloser
			switch tc.encoding {
			case "gzip":
				writer = gzip.NewWriter(&wire)
			case "br":
				writer = brotli.NewWriter(&wire)
			default:
				wire.WriteString(tc.body)
			}
			if writer != nil {
				_, err := io.WriteString(writer, tc.body)
				require.NoError(t, err)
				require.NoError(t, writer.Close())
			}
			req := httptest.NewRequest(http.MethodPost, tc.target, &wire)
			req.Header.Set("Content-Type", gin.MIMEJSON)
			req.Header.Set("Content-Encoding", tc.encoding)
			out := httptest.NewRecorder()
			engine.ServeHTTP(out, req)
			require.Equal(t, http.StatusNoContent, out.Code, out.Body.String())
		})
	}
}

func TestVideoAdapterBodyLimit(t *testing.T) {
	previous := constant.MaxRequestBodyMB
	constant.MaxRequestBodyMB = 128
	t.Cleanup(func() { constant.MaxRequestBodyMB = previous })
	blank := strings.Repeat(" ", 10<<20-1)
	for _, tc := range []struct {
		target  string
		adapter gin.HandlerFunc
	}{
		{"/kling", KlingRequestConvert()},
		{"/jimeng/?Action=CVSync2AsyncSubmitTask", JimengRequestConvert()},
	} {
		engine := gin.New()
		path := strings.SplitN(tc.target, "?", 2)[0]
		engine.POST(path, tc.adapter, func(c *gin.Context) { c.Status(http.StatusNoContent) })
		for _, test := range []struct {
			body string
			want int
		}{{blank[:len(blank)-1], http.StatusNoContent}, {blank, http.StatusRequestEntityTooLarge}} {
			req := httptest.NewRequest(http.MethodPost, tc.target, io.MultiReader(strings.NewReader("{}"), strings.NewReader(test.body)))
			req.Header.Set("Content-Type", gin.MIMEJSON)
			out := httptest.NewRecorder()
			engine.ServeHTTP(out, req)
			require.Equal(t, test.want, out.Code, "%s: %s", tc.target, out.Body.String())
		}
	}
}

func TestKlingFetchDoesNotReadBody(t *testing.T) {
	engine := gin.New()
	engine.GET("/kling/:task_id", KlingRequestConvert(), func(c *gin.Context) {
		require.Equal(t, "fixture", c.Param("task_id"))
		require.Equal(t, "/v1/video/generations", c.Request.URL.Path)
		c.Status(http.StatusNoContent)
	})
	req := httptest.NewRequest(http.MethodGet, "/kling/fixture", ztapiImageEditTestReader(func([]byte) (int, error) {
		t.Error("task lookup read the request body")
		return 0, io.EOF
	}))
	out := httptest.NewRecorder()
	engine.ServeHTTP(out, req)
	require.Equal(t, http.StatusNoContent, out.Code)
}
