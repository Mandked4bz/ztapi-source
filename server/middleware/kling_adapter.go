package middleware

import (
	"net/http"

	"github.com/QuantumNous/new-api/constant"

	"github.com/gin-gonic/gin"
)

func KlingRequestConvert() func(c *gin.Context) {
	return func(c *gin.Context) {
		if c.Request.Method == http.MethodGet {
			c.Request.URL.Path = "/v1/video/generations"
			c.Next()
			return
		}
		originalReq, err := readVideoAdapterJSON(c)
		if err != nil {
			abortVideoAdapterBody(c, err)
			return
		}

		// Support both model_name and model fields
		model, _ := originalReq["model_name"].(string)
		if model == "" {
			model, _ = originalReq["model"].(string)
		}
		prompt, _ := originalReq["prompt"].(string)

		unifiedReq := map[string]interface{}{
			"model":    model,
			"prompt":   prompt,
			"metadata": originalReq,
		}

		if !setVideoAdapterJSON(c, unifiedReq) {
			return
		}

		c.Request.URL.Path = "/v1/video/generations"
		if image, ok := originalReq["image"]; !ok || image == "" {
			c.Set("action", constant.TaskActionTextGenerate)
		}

		c.Next()
	}
}
