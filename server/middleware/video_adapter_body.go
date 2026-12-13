package middleware

import (
	"bytes"
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
)

const videoAdapterBodyLimit = 10 << 20

func readVideoAdapterJSON(c *gin.Context) (map[string]any, error) {
	if err := decompressRequestBody(c, min(requestBodyLimitBytes(), videoAdapterBodyLimit)); err != nil {
		return nil, err
	}
	defer c.Request.Body.Close()
	data, err := io.ReadAll(c.Request.Body)
	if err != nil {
		return nil, err
	}
	var body map[string]any
	err = common.Unmarshal(data, &body)
	return body, err
}

func abortVideoAdapterBody(c *gin.Context, err error) {
	if common.IsRequestBodyTooLargeError(err) {
		abortWithOpenAiMessage(c, http.StatusRequestEntityTooLarge, "Video request body exceeds the allowed size (at most 10 MiB)")
		return
	}
	abortWithOpenAiMessage(c, http.StatusBadRequest, "Invalid request body")
}

func setVideoAdapterJSON(c *gin.Context, body map[string]any) bool {
	data, err := common.Marshal(body)
	if err != nil {
		abortWithOpenAiMessage(c, http.StatusInternalServerError, "Failed to marshal request body")
		return false
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(data))
	c.Request.ContentLength = int64(len(data))
	c.Request.Header.Del("Content-Length")
	c.Request.Header.Set("Content-Type", gin.MIMEJSON)
	c.Set(common.KeyRequestBody, data)
	return true
}
