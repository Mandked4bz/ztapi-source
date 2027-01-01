package relay

import (
	"bytes"
	"image"
	"image/jpeg"
	"image/png"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestS89P05NanoInputs(t *testing.T) {
	const alias = "zt-nano-banana-pro"
	saleMap := map[string]string{"image_count": "0.08"}
	for _, quality := range []string{"", `,"quality":"standard"`, `,"quality":"high"`, `,"quality":null`, `,"quality":""`, `,"quality":"standard","quality":"standard"`} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/images/generations", strings.NewReader(`{"model":"`+alias+`","size":"1024x1024","prompt":"square"`+quality+`}`))
		c.Request.Header.Set("Content-Type", "application/json")
		_, _, ok := nanoBody(c, alias, "nano-banana-pro", saleMap)
		require.Equal(t, quality == "" || quality == `,"quality":"standard"`, ok, quality)
	}
	for _, test := range []struct {
		w, h int
		kind string
		ok   bool
	}{
		{4000, 4000, "jpeg", true}, {4096, 8, "png", true}, {4097, 8, "png", false}, {4000, 4001, "jpeg", false},
		{32, 32, "bad", false}, {32, 32, "excess", false}, {32, 32, "boundary", true},
	} {
		var buf, ref bytes.Buffer
		src := image.NewGray(image.Rect(0, 0, test.w, test.h))
		if test.kind == "png" {
			require.NoError(t, png.Encode(&ref, src))
		} else {
			require.NoError(t, jpeg.Encode(&ref, src, nil))
		}
		switch test.kind {
		case "bad":
			ref.Truncate(ref.Len() - 12)
		case "boundary", "excess":
			n := 3 << 20
			if test.kind == "excess" {
				n++
			}
			ref.Write(make([]byte, n-ref.Len()))
		}
		w := multipart.NewWriter(&buf)
		for k, v := range map[string]string{"model": alias, "prompt": "square", "size": "1024x1024", "quality": "standard"} {
			require.NoError(t, w.WriteField(k, v))
		}
		part, e := w.CreateFormFile("image", "reference")
		require.NoError(t, e)
		_, e = ref.WriteTo(part)
		require.NoError(t, e)
		require.NoError(t, w.Close())
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/images/edits", &buf)
		c.Request.Header.Set("Content-Type", w.FormDataContentType())
		require.NoError(t, c.Request.ParseMultipartForm(5<<20))
		_, _, ok := nanoBody(c, alias, "nano-banana-pro", saleMap)
		require.Equal(t, test.ok, ok, test)
	}
}
