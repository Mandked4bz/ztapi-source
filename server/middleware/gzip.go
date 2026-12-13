package middleware

import (
	"compress/gzip"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/constant"
	"github.com/andybalholm/brotli"
	"github.com/gin-gonic/gin"
)

type readCloser struct {
	io.Reader
	closeFn func() error
}

func (rc *readCloser) Close() error {
	if rc.closeFn != nil {
		return rc.closeFn()
	}
	return nil
}

func DecompressRequestMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Body == nil || c.Request.Method == http.MethodGet || deferRelayBodyDecompression(c) {
			c.Next()
			return
		}
		if err := decompressRequestBody(c, requestBodyLimitBytes()); err != nil {
			c.AbortWithStatus(http.StatusBadRequest)
			return
		}
		c.Next()
	}
}

func requestBodyLimitBytes() int64 {
	maxMB := constant.MaxRequestBodyMB
	if maxMB <= 0 {
		maxMB = 32
	}
	return int64(maxMB) << 20
}

func deferRelayBodyDecompression(c *gin.Context) bool {
	for _, path := range []string{c.FullPath(), c.Request.URL.Path} {
		if path == "/kling/v1" || strings.HasPrefix(path, "/kling/v1/") ||
			path == "/jimeng" || strings.HasPrefix(path, "/jimeng/") {
			return true
		}
	}
	if c.Request.Method != http.MethodPost {
		return false
	}
	return isZTAPIRelayImageEditRoute(c)
}

func decompressRequestBody(c *gin.Context, maxBytes int64) error {
	original := c.Request.Body
	if original == nil {
		original = http.NoBody
	}
	body := original
	switch c.GetHeader("Content-Encoding") {
	case "gzip":
		reader, err := gzip.NewReader(http.MaxBytesReader(c.Writer, original, maxBytes))
		if err != nil {
			_ = original.Close()
			return err
		}
		body = &readCloser{
			Reader: reader,
			closeFn: func() error {
				_ = reader.Close()
				return original.Close()
			},
		}
		c.Request.Header.Del("Content-Encoding")
	case "br":
		body = &readCloser{Reader: brotli.NewReader(http.MaxBytesReader(c.Writer, original, maxBytes)), closeFn: original.Close}
		c.Request.Header.Del("Content-Encoding")
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, body, maxBytes)
	return nil
}
