package router

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/relay"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

func SetRelayRouter(router *gin.Engine) {
	hostedOptions, hostedEnabled, hostedError := controller.HostedResponsesOptionsFromEnvironment()
	if hostedError != nil {
		common.SysLog("Hosted search configuration invalid; hosted requests remain unavailable")
		hostedOptions = controller.HostedResponsesOptions{Authorize: func(*gin.Context, string) bool { return true }}
	}
	router.Use(middleware.CORS())
	router.Use(middleware.DecompressRequestMiddleware())
	router.Use(middleware.BodyStorageCleanup()) // 清理请求体存储
	router.Use(middleware.StatsMiddleware())
	// https://platform.openai.com/docs/api-reference/introduction
	listModelsHandler := func(c *gin.Context) {
		switch middleware.GetAuthenticatedProtocol(c) {
		case middleware.AuthenticatedProtocolAnthropic:
			controller.ListModels(c, constant.ChannelTypeAnthropic)
		case middleware.AuthenticatedProtocolGemini:
			controller.ListModels(c, constant.ChannelTypeGemini)
		default:
			controller.ListModels(c, constant.ChannelTypeOpenAI)
		}
	}
	retrieveModelHandler := func(c *gin.Context) {
		switch middleware.GetAuthenticatedProtocol(c) {
		case middleware.AuthenticatedProtocolAnthropic:
			controller.RetrieveModel(c, constant.ChannelTypeAnthropic)
		case middleware.AuthenticatedProtocolGemini:
			controller.RetrieveModel(c, constant.ChannelTypeGemini)
		default:
			controller.RetrieveModel(c, constant.ChannelTypeOpenAI)
		}
	}
	for _, modelsPrefix := range []string{"/v1/models", "/v1/v1/models", "/v1/anthropic/models", "/v1/anthropic/v1/models", "/v1/openai/models", "/v1/openai/v1/models"} {
		modelsRouter := router.Group(modelsPrefix)
		modelsRouter.Use(middleware.RouteTag("relay"))
		modelsRouter.Use(normalizeRelayAliasPathMiddleware())
		modelsRouter.Use(middleware.TokenAuth())
		{
			modelsRouter.GET("", listModelsHandler)
			modelsRouter.GET("/:model", retrieveModelHandler)
		}
	}

	for _, geminiModelsPrefix := range []string{"/v1beta/models", "/v1beta/v1beta/models", "/v1/v1beta/models"} {
		geminiRouter := router.Group(geminiModelsPrefix)
		geminiRouter.Use(middleware.RouteTag("relay"))
		geminiRouter.Use(normalizeRelayAliasPathMiddleware())
		geminiRouter.Use(middleware.TokenAuth())
		{
			geminiRouter.GET("", func(c *gin.Context) {
				controller.ListModels(c, constant.ChannelTypeGemini)
			})
			geminiRouter.GET("/:model", func(c *gin.Context) {
				controller.RetrieveModel(c, constant.ChannelTypeGemini)
			})
		}
	}

	geminiCompatibleModelsRouter := router.Group("/v1beta/openai/models")
	geminiCompatibleModelsRouter.Use(middleware.RouteTag("relay"))
	geminiCompatibleModelsRouter.Use(middleware.TokenAuth())
	{
		geminiCompatibleModelsRouter.GET("", func(c *gin.Context) {
			controller.ListModels(c, constant.ChannelTypeOpenAI)
		})
		geminiCompatibleModelsRouter.GET("/:model", func(c *gin.Context) {
			controller.RetrieveModel(c, constant.ChannelTypeOpenAI)
		})
	}

	playgroundRouter := router.Group("/pg")
	playgroundRouter.Use(middleware.RouteTag("relay"))
	playgroundRouter.Use(middleware.SystemPerformanceCheck())
	playgroundRouter.Use(controller.RewritePlaygroundMediaPath())
	playgroundRouter.Use(middleware.UserAuth(), middleware.RequireActiveUserForRelay(), middleware.ModelRequestRateLimit(), middleware.Distribute())
	{
		playgroundRouter.POST("/chat/completions", controller.Playground)
		playgroundRouter.POST("/images/generations", controller.PlaygroundImage)
		playgroundRouter.POST("/images/edits", controller.PlaygroundImage)
		playgroundRouter.POST("/video/generations", controller.PlaygroundVideo)
		playgroundRouter.GET("/video/generations/:task_id", controller.PlaygroundVideoFetch)
	}
	relayV1Router := router.Group("/v1")
	relayV1Router.Use(middleware.RouteTag("relay"))
	relayV1Router.Use(normalizeRelayAliasPathMiddleware())
	relayV1Router.Use(middleware.SystemPerformanceCheck())
	if hostedEnabled {
		relayV1Router.Use(controller.CaptureHostedResponsesCredential())
	}
	relayV1Router.Use(middleware.TokenAuth())
	relayV1Router.Use(middleware.ZTAPIHealthProbePin())
	modelRequestLimit := middleware.ModelRequestRateLimit()
	relayV1Router.Use(func(c *gin.Context) {
		// Count logical client requests once. Hidden model continuations are
		// server-owned, reauthenticated and separately bounded/settled.
		if controller.IsHostedSearchChild(c.Request) {
			c.Next()
			return
		}
		modelRequestLimit(c)
	})
	{
		// WebSocket 路由（统一到 Relay）
		wsRouter := relayV1Router.Group("")
		wsRouter.Use(middleware.Distribute())
		wsRouter.GET("/realtime", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAIRealtime)
		})
	}
	// A local estimate: no channel is selected and nothing is billed.
	var hostedBridge gin.HandlerFunc
	if hostedEnabled {
		hostedBridge = controller.HostedResponsesBridge(router, hostedOptions)
	}
	registerStandardRelayRoutes := func(grp *gin.RouterGroup) {
		grp.POST("/messages/count_tokens", controller.CountClaudeMessageTokens)
		if hostedEnabled {
			grp.POST("/responses", hostedBridge, middleware.Distribute(), func(c *gin.Context) { controller.Relay(c, types.RelayFormatOpenAIResponses) })
		}
		httpRouter := grp.Group("")
		httpRouter.Use(middleware.Distribute())
		httpRouter.POST("/messages", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatClaude)
		})
		httpRouter.POST("/completions", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAI)
		})
		httpRouter.POST("/chat/completions", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAI)
		})
		if !hostedEnabled {
			httpRouter.POST("/responses", func(c *gin.Context) {
				controller.Relay(c, types.RelayFormatOpenAIResponses)
			})
		}
		httpRouter.POST("/responses/compact", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAIResponsesCompaction)
		})
		httpRouter.POST("/edits", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAIImage)
		})
		httpRouter.POST("/images/generations", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAIImage)
		})
		grp.POST("/images/edits", middleware.ZTAPIImageEditNonMultipartBodyGuard(), middleware.Distribute(), func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAIImage)
		})
		httpRouter.POST("/embeddings", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatEmbedding)
		})
		httpRouter.POST("/audio/transcriptions", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAIAudio)
		})
		httpRouter.POST("/audio/translations", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAIAudio)
		})
		httpRouter.POST("/audio/speech", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAIAudio)
		})
		httpRouter.POST("/rerank", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatRerank)
		})
		httpRouter.POST("/moderations", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAI)
		})
	}
	registerStandardRelayRoutes(relayV1Router)
	for _, aliasPrefix := range []string{"/v1", "/anthropic", "/anthropic/v1", "/openai", "/openai/v1"} {
		registerStandardRelayRoutes(relayV1Router.Group(aliasPrefix))
	}
	{
		httpRouter := relayV1Router.Group("")
		httpRouter.Use(middleware.Distribute())

		// gemini relay routes
		httpRouter.POST("/engines/:model/embeddings", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatGemini)
		})
		httpRouter.POST("/models/*path", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatGemini)
		})

		// not implemented
		httpRouter.POST("/images/variations", controller.RelayNotImplemented)
		httpRouter.GET("/files", controller.RelayNotImplemented)
		httpRouter.POST("/files", controller.RelayNotImplemented)
		httpRouter.DELETE("/files/:id", controller.RelayNotImplemented)
		httpRouter.GET("/files/:id", controller.RelayNotImplemented)
		httpRouter.GET("/files/:id/content", controller.RelayNotImplemented)
		httpRouter.POST("/fine-tunes", controller.RelayNotImplemented)
		httpRouter.GET("/fine-tunes", controller.RelayNotImplemented)
		httpRouter.GET("/fine-tunes/:id", controller.RelayNotImplemented)
		httpRouter.POST("/fine-tunes/:id/cancel", controller.RelayNotImplemented)
		httpRouter.GET("/fine-tunes/:id/events", controller.RelayNotImplemented)
		httpRouter.DELETE("/models/:model", controller.RelayNotImplemented)
	}

	relayMjRouter := router.Group("/mj")
	relayMjRouter.Use(middleware.RouteTag("relay"))
	relayMjRouter.Use(middleware.SystemPerformanceCheck())
	registerMjRouterGroup(relayMjRouter)

	relayMjModeRouter := router.Group("/:mode/mj")
	relayMjModeRouter.Use(middleware.RouteTag("relay"))
	relayMjModeRouter.Use(middleware.SystemPerformanceCheck())
	registerMjRouterGroup(relayMjModeRouter)
	//relayMjRouter.Use()

	relaySunoRouter := router.Group("/suno")
	relaySunoRouter.Use(middleware.RouteTag("relay"))
	relaySunoRouter.Use(middleware.SystemPerformanceCheck())
	relaySunoRouter.Use(middleware.TokenAuth(), middleware.Distribute())
	{
		relaySunoRouter.POST("/submit/:action", controller.RelayTask)
		relaySunoRouter.POST("/fetch", controller.RelayTaskFetch)
		relaySunoRouter.GET("/fetch/:id", controller.RelayTaskFetch)
	}

	for _, geminiRelayPrefix := range []string{"/v1beta", "/v1beta/v1beta", "/v1/v1beta"} {
		relayGeminiRouter := router.Group(geminiRelayPrefix)
		relayGeminiRouter.Use(middleware.RouteTag("relay"))
		relayGeminiRouter.Use(normalizeRelayAliasPathMiddleware())
		relayGeminiRouter.Use(middleware.SystemPerformanceCheck())
		relayGeminiRouter.Use(middleware.TokenAuth())
		relayGeminiRouter.Use(middleware.ModelRequestRateLimit())
		relayGeminiRouter.Use(middleware.Distribute())
		{
			// Gemini API 路径格式: /v1beta/models/{model_name}:{action}
			relayGeminiRouter.POST("/models/*path", func(c *gin.Context) {
				controller.Relay(c, types.RelayFormatGemini)
			})
		}
	}

	geminiOpenAIRelayRouter := router.Group("/v1beta/openai")
	geminiOpenAIRelayRouter.Use(middleware.RouteTag("relay"))
	geminiOpenAIRelayRouter.Use(middleware.SystemPerformanceCheck())
	geminiOpenAIRelayRouter.Use(middleware.TokenAuth())
	geminiOpenAIRelayRouter.Use(func(c *gin.Context) {
		if strings.HasPrefix(c.Request.URL.Path, "/v1beta/openai/") {
			c.Request.URL.Path = "/v1/" + strings.TrimPrefix(c.Request.URL.Path, "/v1beta/openai/")
		}
		c.Next()
	})
	geminiOpenAIRelayRouter.Use(middleware.ZTAPIHealthProbePin())
	geminiOpenAIRelayRouter.Use(modelRequestLimit)
	geminiOpenAIRelayRouter.Use(middleware.Distribute())
	{
		geminiOpenAIRelayRouter.POST("/chat/completions", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAI)
		})
		geminiOpenAIRelayRouter.POST("/completions", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatOpenAI)
		})
		geminiOpenAIRelayRouter.POST("/embeddings", func(c *gin.Context) {
			controller.Relay(c, types.RelayFormatEmbedding)
		})
	}
}

func registerMjRouterGroup(relayMjRouter *gin.RouterGroup) {
	relayMjRouter.GET("/image/:id", relay.RelayMidjourneyImage)
	relayMjRouter.Use(middleware.TokenAuth(), middleware.Distribute())
	{
		relayMjRouter.POST("/submit/action", controller.RelayMidjourney)
		relayMjRouter.POST("/submit/shorten", controller.RelayMidjourney)
		relayMjRouter.POST("/submit/modal", controller.RelayMidjourney)
		relayMjRouter.POST("/submit/imagine", controller.RelayMidjourney)
		relayMjRouter.POST("/submit/change", controller.RelayMidjourney)
		relayMjRouter.POST("/submit/simple-change", controller.RelayMidjourney)
		relayMjRouter.POST("/submit/describe", controller.RelayMidjourney)
		relayMjRouter.POST("/submit/blend", controller.RelayMidjourney)
		relayMjRouter.POST("/submit/edits", controller.RelayMidjourney)
		relayMjRouter.POST("/submit/video", controller.RelayMidjourney)
		//relayMjRouter.POST("/notify", controller.RelayMidjourney)
		relayMjRouter.GET("/task/:id/fetch", controller.RelayMidjourney)
		relayMjRouter.GET("/task/:id/image-seed", controller.RelayMidjourney)
		relayMjRouter.POST("/task/list-by-condition", controller.RelayMidjourney)
		relayMjRouter.POST("/insight-face/swap", controller.RelayMidjourney)
		relayMjRouter.POST("/submit/upload-discord-images", controller.RelayMidjourney)
	}
}

func normalizeRelayAliasPathMiddleware() gin.HandlerFunc {
	v1AliasPrefixes := []string{
		"/v1/anthropic/v1/",
		"/v1/anthropic/",
		"/v1/openai/v1/",
		"/v1/openai/",
		"/v1/v1/",
	}
	v1BetaAliasPrefixes := []string{
		"/v1beta/v1beta/",
		"/v1/v1beta/",
	}
	return func(c *gin.Context) {
		p := c.Request.URL.Path
		if strings.HasPrefix(p, "/v1/anthropic/") {
			c.Set("ztapi_explicit_anthropic_alias", true)
		}
		replaced := false
		for _, prefix := range v1BetaAliasPrefixes {
			if strings.HasPrefix(p, prefix) {
				c.Request.URL.Path = "/v1beta/" + strings.TrimPrefix(p, prefix)
				replaced = true
				break
			}
		}
		if !replaced {
			for _, prefix := range v1AliasPrefixes {
				if strings.HasPrefix(p, prefix) {
					c.Request.URL.Path = "/v1/" + strings.TrimPrefix(p, prefix)
					break
				}
			}
		}
		c.Next()
	}
}
