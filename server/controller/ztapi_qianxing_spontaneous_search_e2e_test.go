package controller

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type qianxingClaude56E2EFixture struct {
	db     *gorm.DB
	router *gin.Engine
	user   model.User
	token  *model.Token
	key    string
	calls  atomic.Int32
}

func newQianxingClaude56E2EFixture(t *testing.T, publicName, sourceModel string, respond func(*http.Request, []byte) (*http.Response, error)) *qianxingClaude56E2EFixture {
	t.Helper()
	return newManagedStreamFixture(t, publicName, respond, func(db *gorm.DB) {
		origin := "https://fast.qianxing.pro"
		ch := model.Channel{
			Id: 14, Name: "Qianxing Claude Max", Type: constant.ChannelTypeOpenAI,
			Status: common.ChannelStatusEnabled, Key: "local-qianxing-14-key",
			BaseURL: &origin, Models: sourceModel, Group: "default",
			AutoBan: common.GetPointer(0), ZTAPIManaged: true, ZTAPIFamily: model.ZTAPIModelFamilyClaude,
		}
		require.NoError(t, db.Create(&ch).Error)
		require.NoError(t, db.Create(&model.Ability{ChannelId: 14, Model: sourceModel, Group: "default", Enabled: true, Weight: 100}).Error)

		seedClaude56Channel14Publication(t, db, publicName, sourceModel)
	})
}

func newManagedStreamFixture(t *testing.T, publicName string, respond func(*http.Request, []byte) (*http.Response, error), seed func(*gorm.DB)) *qianxingClaude56E2EFixture {
	t.Helper()
	t.Setenv("ZTAPI_HEALTH_ENABLED", "true")
	t.Setenv("ZTAPI_HEALTH_PROBE_USER_ID", "0")
	t.Setenv("ZTAPI_UPSTREAM_MASTER_KEY", strings.Repeat("qianxing-s792-e2e-", 3))

	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldSQLite, oldMySQL, oldPostgres := common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL
	oldRedis, oldMemory, oldBatch := common.RedisEnabled, common.MemoryCacheEnabled, common.BatchUpdateEnabled
	oldRetry, oldCount, oldQuota := common.RetryTimes, constant.CountToken, common.QuotaPerUnit
	settings := operation_setting.GetGeneralSetting()
	oldPing := settings.PingIntervalEnabled
	t.Cleanup(func() {
		WaitForControllerWorkers(t)
		model.DB, model.LOG_DB = oldDB, oldLogDB
		common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL = oldSQLite, oldMySQL, oldPostgres
		common.RedisEnabled, common.MemoryCacheEnabled, common.BatchUpdateEnabled = oldRedis, oldMemory, oldBatch
		common.RetryTimes, constant.CountToken, common.QuotaPerUnit = oldRetry, oldCount, oldQuota
		settings.PingIntervalEnabled = oldPing
		model.InvalidateZTAPIAliasCache()
		model.InvalidatePricingCache()
		if oldMemory && oldDB != nil {
			model.InitChannelCache()
		}
	})
	common.MemoryCacheEnabled = true
	common.BatchUpdateEnabled = false
	common.RetryTimes = 1
	constant.CountToken = false
	common.QuotaPerUnit = 500_000
	settings.PingIntervalEnabled = false
	require.NoError(t, i18n.Init())
	service.InitTokenEncoders()

	db := setupTokenControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(
		&model.User{}, &model.AdminFundingTag{}, &model.Channel{}, &model.BalanceLedger{}, &model.BillingRefundPending{},
		&model.Log{}, &model.ZTAPIAuditEvent{}, &model.ZTAPICatalogLock{},
		&model.ZTAPIRequestSettlement{}, &model.ZTAPIRequestAttempt{}, &model.ZTAPIPendingResolution{},
		&model.ZTAPISettlementFinalizationIntent{}, &model.ZTAPIAttemptBillingReview{}, &model.ZTAPIAttemptBillingProof{},
		&model.ZTAPIAttemptBillingApproval{}, &model.ZTAPISettlementLogOutbox{}, &model.ZTAPISettlementLogReceipt{},
		&model.ZTAPISupplierRefundCharge{}, &model.ZTAPISupplierRefund{}, &model.ZTAPISupplierRefundApproval{},
	))
	model.LOG_DB = db
	require.NoError(t, model.MigrateZTAPIHealth(db))

	user := model.User{
		Username: "s792-user", Password: "unused-password", Status: common.UserStatusEnabled,
		Role: common.RoleCommonUser, Group: "default", Quota: 5_000_000,
		Setting: `{"billing_preference":"wallet_only"}`,
	}
	require.NoError(t, db.Create(&user).Error)
	token, key := seedToken(t, db, user.Id, "s792-key")
	require.NoError(t, db.Model(token).Updates(map[string]any{
		"unlimited_quota": false, "remain_quota": 5_000_000, "group": "",
		"model_limits_enabled": true, "model_limits": publicName,
	}).Error)

	seed(db)
	model.InitChannelCache()
	model.InvalidatePricingCache()

	if service.GetHttpClient() == nil {
		service.InitHttpClient()
	}
	client := service.GetHttpClient()
	oldClient := *client
	f := &qianxingClaude56E2EFixture{db: db, user: user, token: token, key: key}
	*client = http.Client{
		Timeout:       5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		Transport: ztapiFixtureTransport(func(r *http.Request) (*http.Response, error) {
			f.calls.Add(1)
			raw, err := io.ReadAll(r.Body)
			if err != nil {
				return nil, err
			}
			return respond(r, raw)
		}),
	}
	t.Cleanup(func() { *client = oldClient })

	router := gin.New()
	router.Use(gin.Recovery(), middleware.RequestId(), middleware.BodyStorageCleanup(), middleware.TokenAuth(), middleware.Distribute())
	router.POST("/v1/messages", func(c *gin.Context) { Relay(c, types.RelayFormatClaude) })
	router.POST("/v1/chat/completions", func(c *gin.Context) { Relay(c, types.RelayFormatOpenAI) })
	router.POST("/v1/responses", func(c *gin.Context) { Relay(c, types.RelayFormatOpenAIResponses) })
	f.router = router
	return f
}

func seedClaude56Channel14Publication(t *testing.T, db *gorm.DB, publicName, sourceModel string) {
	t.Helper()
	const proof = "300663fbf68e2f3040640cfebd72432ebbb25b5d2f98dc5808538e37f97998b3"
	now := common.GetTimestamp()
	inCost, outCost, inSale, outSale := 5.6, 28.0, 3.12, 15.6
	baseIn, baseOut, baseRead, baseW5, baseW1h := "4", "20", "0.2", "5", "8"
	if sourceModel == "claude-sonnet-5-6" {
		inCost, outCost, inSale, outSale = 2.8, 14.0, 1.56, 7.8
		baseIn, baseOut, baseRead, baseW5, baseW1h = "2", "10", "0.1", "2.5", "4"
	}
	cfg := model.ZTAPIModelConfig{
		SourceModel: sourceModel, PublicName: &publicName,
		Family: model.ZTAPIModelFamilyClaude, Protocol: model.ZTAPIProtocolOpenAICompatible,
		ProviderFamily:      model.ZTAPIProviderAnthropic,
		InputCostPerMillion: inCost, OutputCostPerMillion: outCost,
		InputPricePerMillion: inSale, OutputPricePerMillion: outSale,
		CacheReadRatio: 0.05, CacheCreationRatio: 1.25, CacheCreation5mRatio: 1.25, CacheCreation1hRatio: 2,
		ImageRatio: 1, AudioRatio: 1, AudioCompletionRatio: 1,
		EnabledGroups: `["default"]`, Version: 1, CreatedAt: now, UpdatedAt: now,
	}
	require.NoError(t, db.Create(&cfg).Error)

	cost, err := model.BuildZTAPIQianxingProcurementSource(sourceModel, cfg.ID, 1, now, proof)
	require.NoError(t, err)
	retail := cost
	retail.PricePolicy = "qianxing_claude56_78_20261224"
	retail.FXMode = model.ZTAPIFXModePlatformV1
	prices := map[string]string{
		"input_tokens":   decimal.RequireFromString(baseIn).Mul(decimal.RequireFromString("0.78")).StringFixed(10),
		"output_tokens":  decimal.RequireFromString(baseOut).Mul(decimal.RequireFromString("0.78")).StringFixed(10),
		"cache_read":     decimal.RequireFromString(baseRead).Mul(decimal.RequireFromString("0.78")).StringFixed(10),
		"cache_write_5m": decimal.RequireFromString(baseW5).Mul(decimal.RequireFromString("0.78")).StringFixed(10),
		"cache_write_1h": decimal.RequireFromString(baseW1h).Mul(decimal.RequireFromString("0.78")).StringFixed(10),
	}
	type saleRule struct {
		Conditions []string          `json:"conditions"`
		Sale       map[string]string `json:"sale"`
	}
	rulesRaw, err := json.Marshal([]saleRule{{Sale: prices}})
	require.NoError(t, err)
	retail.TokenPriceRulesJSON = string(rulesRaw)
	retail.CreatedAt, cost.CreatedAt = now, now
	require.NoError(t, db.Create(&retail).Error)
	require.NoError(t, db.Create(&cost).Error)

	snap := model.ZTAPIModelPublicationSnapshot{
		ModelConfigID: cfg.ID, ModelVersion: 2, SourceModel: sourceModel, PublicName: publicName,
		Protocol: cfg.Protocol, ProviderFamily: cfg.ProviderFamily, EnabledGroups: cfg.EnabledGroups,
		AllowedChannelIDs: "[14]", PriceSourceID: retail.ID, QianxingCostSourceID: cost.ID,
		PricePolicy: retail.PricePolicy, SaleMultiplier: "1", TokenPriceRulesJSON: retail.TokenPriceRulesJSON,
		InputPricePerMillion: inSale, OutputPricePerMillion: outSale,
		CacheReadRatio: 0.05, CacheCreationRatio: 1.25, CacheCreation5mRatio: 1.25, CacheCreation1hRatio: 2,
		ImageRatio: 1, AudioRatio: 1, AudioCompletionRatio: 1, VerificationIDs: "[]",
		IdentityUpdatedAt: now, CreatedAt: now,
	}
	require.NoError(t, db.Create(&snap).Error)
	require.NoError(t, db.Model(&cfg).Updates(map[string]any{"published": true, "version": 2, "publication_snapshot_id": snap.ID}).Error)
	require.NoError(t, db.Create(&model.ZTAPIAuditEvent{
		ModelConfigID: cfg.ID, PublicName: publicName, Version: 2, Action: "model.qianxing_claude56_20261224",
		OperatorID: 1, CreatedAt: now,
		Payload: common.MapToJsonStr(map[string]any{"snapshot_id": snap.ID, "cost_source_id": cost.ID, "price_source_id": retail.ID, "evidence_sha256": proof}),
	}).Error)
	model.InvalidateZTAPIAliasCache()
	pub, err := model.GetZTAPIRuntimePublication(publicName)
	require.NoError(t, err)
	require.Equal(t, []int{14}, pub.AllowedChannelIDs)
	require.Positive(t, pub.QianxingCostSourceID)
}

func qianxingSpontaneousSearchSSE(sourceModel string, inputTokens, outputTokens, webSearches int) string {
	return strings.Join([]string{
		`event: message_start`,
		fmt.Sprintf(`data: {"type":"message_start","message":{"id":"msg_s792","type":"message","role":"assistant","model":%q,"content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":%d,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":0},"output_tokens":1}}}`, sourceModel, inputTokens),
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Workspace inspected cleanly."}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":0}`,
		``,
		`event: message_delta`,
		fmt.Sprintf(`data: {"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"input_tokens":%d,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":0},"output_tokens":%d,"server_tool_use":{"web_search_requests":%d}}}`, inputTokens, outputTokens, webSearches),
		``,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
		``,
	}, "\n")
}

func qianxingSpontaneousSearchJSON(sourceModel string, inputTokens, outputTokens, webSearches int) string {
	return fmt.Sprintf(`{"id":"msg_s792_json","type":"message","role":"assistant","model":%q,"content":[{"type":"text","text":"Workspace inspected cleanly."}],"stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":%d,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":0},"output_tokens":%d,"server_tool_use":{"web_search_requests":%d}}}`, sourceModel, inputTokens, outputTokens, webSearches)
}

func make41AnthropicClientTools() []map[string]any {
	tools := make([]map[string]any, 41)
	for i := 0; i < 41; i++ {
		tools[i] = map[string]any{
			"name":        fmt.Sprintf("mcp__ztapi_tool_%02d", i+1),
			"description": fmt.Sprintf("Client function %02d", i+1),
			"input_schema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"path": map[string]any{"type": "string"}},
			},
		}
	}
	return tools
}

func make41OpenAIChatClientTools() []map[string]any {
	tools := make([]map[string]any, 41)
	for i := 0; i < 41; i++ {
		tools[i] = map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        fmt.Sprintf("mcp__ztapi_tool_%02d", i+1),
				"description": fmt.Sprintf("Client function %02d", i+1),
				"parameters": map[string]any{
					"type":       "object",
					"properties": map[string]any{"path": map[string]any{"type": "string"}},
				},
			},
		}
	}
	return tools
}

func make41ResponsesClientTools() []map[string]any {
	tools := make([]map[string]any, 41)
	for i := 0; i < 41; i++ {
		tools[i] = map[string]any{
			"type":        "function",
			"name":        fmt.Sprintf("mcp__ztapi_tool_%02d", i+1),
			"description": fmt.Sprintf("Client function %02d", i+1),
			"parameters": map[string]any{
				"type":       "object",
				"properties": map[string]any{"path": map[string]any{"type": "string"}},
			},
		}
	}
	return tools
}

func TestZTAPIS792SpontaneousSearchSettlesInlineAcrossThreeProtocols(t *testing.T) {
	for _, sku := range []struct {
		publicName        string
		sourceModel       string
		wantChargedQuota  int64
		wantSupplierQuota int64
	}{
		{"zt-claude-opus-5.6", "claude-opus-5-6", 19410, 41838},
		{"zt-claude-sonnet-5.6", "claude-sonnet-5-6", 9705, 24419},
	} {
		for _, tc := range []struct {
			name   string
			path   string
			stream bool
			body   map[string]any
		}{
			{
				name: "messages_stream", path: "/v1/messages", stream: true,
				body: map[string]any{"model": sku.publicName, "max_tokens": 1024, "stream": true, "messages": []map[string]any{{"role": "user", "content": "Inspect project"}}, "tools": make41AnthropicClientTools(), "tool_choice": map[string]any{"type": "auto"}},
			},
			{
				name: "messages_beta_stream", path: "/v1/messages?beta=true", stream: true,
				body: map[string]any{"model": sku.publicName, "max_tokens": 1024, "stream": true, "messages": []map[string]any{{"role": "user", "content": "Inspect project"}}, "tools": make41AnthropicClientTools()},
			},
			{
				name: "messages_nonstream", path: "/v1/messages", stream: false,
				body: map[string]any{"model": sku.publicName, "max_tokens": 1024, "stream": false, "messages": []map[string]any{{"role": "user", "content": "Inspect project"}}, "tools": make41AnthropicClientTools()},
			},
			{
				name: "chat_completions_stream", path: "/v1/chat/completions", stream: true,
				body: map[string]any{"model": sku.publicName, "max_tokens": 1024, "stream": true, "stream_options": map[string]any{"include_usage": true}, "messages": []map[string]any{{"role": "user", "content": "Inspect project"}}, "tools": make41OpenAIChatClientTools(), "tool_choice": "auto"},
			},
			{
				name: "responses_stream", path: "/v1/responses", stream: true,
				body: map[string]any{"model": sku.publicName, "max_output_tokens": 1024, "stream": true, "input": "Inspect project", "tools": make41ResponsesClientTools(), "tool_choice": "auto"},
			},
		} {
			t.Run(sku.publicName+"/"+tc.name, func(t *testing.T) {
				f := newQianxingClaude56E2EFixture(t, sku.publicName, sku.sourceModel, func(r *http.Request, _ []byte) (*http.Response, error) {
					require.Equal(t, "https", r.URL.Scheme)
					require.Equal(t, "fast.qianxing.pro", r.URL.Host)
					require.Equal(t, "/v1/messages", r.URL.Path)
					headers := http.Header{"X-Request-Id": {"202612260830110872293888268d9d69jaemOV2"}}
					if tc.stream {
						headers.Set("Content-Type", "text/event-stream")
						return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(strings.NewReader(qianxingSpontaneousSearchSSE(sku.sourceModel, 11792, 130, 1))), Request: r}, nil
					}
					headers.Set("Content-Type", "application/json")
					return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(strings.NewReader(qianxingSpontaneousSearchJSON(sku.sourceModel, 11792, 130, 1))), Request: r}, nil
				})
				rawBody, err := json.Marshal(tc.body)
				require.NoError(t, err)
				req := httptest.NewRequest(http.MethodPost, tc.path, bytes.NewReader(rawBody))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer "+f.key)
				rec := httptest.NewRecorder()
				f.router.ServeHTTP(rec, req)
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				require.EqualValues(t, 1, f.calls.Load())

				var row model.ZTAPIRequestSettlement
				require.NoError(t, f.db.Order("id DESC").Take(&row).Error)
				require.Equal(t, model.ZTAPISettlementSettled, row.Status, "missing=%s usage=%s", row.MissingDimensionsJSON, row.UsageJSON)
				require.Equal(t, "[]", row.MissingDimensionsJSON)
				require.Equal(t, sku.wantChargedQuota, row.ChargedQuota)
				require.NotContains(t, row.ChargeDimensionsJSON, "web_search")

				var stored struct {
					Proof model.ZTAPIUnsolicitedSearchProof `json:"unsolicited_upstream_web_search"`
					Dims  struct {
						Pending bool `json:"pending"`
						Items   []struct {
							Dimension string `json:"dimension"`
							Quantity  int64  `json:"quantity"`
						} `json:"dimensions"`
					} `json:"ztapi_billing_dimension_evidence"`
				}
				require.NoError(t, json.Unmarshal([]byte(row.UsageJSON), &stored))
				require.Equal(t, model.ZTAPIUnsolicitedSearchInline, stored.Proof.Source)
				require.EqualValues(t, 1, stored.Proof.Count)
				require.EqualValues(t, 7000, stored.Proof.SearchSurchargeQuota)
				require.Equal(t, sku.wantSupplierQuota, stored.Proof.Quota)
				require.Len(t, stored.Proof.WireSHA256, 64)
				require.False(t, stored.Dims.Pending)
				foundSearchAudit := false
				for _, item := range stored.Dims.Items {
					if item.Dimension == "web_search" && item.Quantity == 1 {
						foundSearchAudit = true
					}
				}
				require.True(t, foundSearchAudit, "raw server_tool_use web_search audit evidence must be preserved")

				var user model.User
				require.NoError(t, f.db.First(&user, f.user.Id).Error)
				require.Equal(t, int(5_000_000-sku.wantChargedQuota), user.Quota)
				var lastLedger model.BalanceLedger
				require.NoError(t, f.db.Where("user_id = ?", f.user.Id).Order("id DESC").Take(&lastLedger).Error)
				require.EqualValues(t, user.Quota, lastLedger.BalanceAfter)
			})
		}
	}
}

func TestZTAPIS792AdversarialServerSearchAndMarginInversionFailClosed(t *testing.T) {
	for _, tc := range []struct {
		name        string
		tools       []map[string]any
		inTokens    int
		outTokens   int
		webSearches int
	}{
		{
			name:        "explicit_client_web_search_20250305",
			tools:       []map[string]any{{"type": "web_search_20250305", "name": "web_search"}},
			inTokens:    11792,
			outTokens:   130,
			webSearches: 1,
		},
		{
			name:        "margin_inversion_tiny_tokens",
			tools:       make41AnthropicClientTools(),
			inTokens:    10,
			outTokens:   5,
			webSearches: 1,
		},
		{
			name:        "excessive_search_count_3",
			tools:       make41AnthropicClientTools(),
			inTokens:    11792,
			outTokens:   130,
			webSearches: 3,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newQianxingClaude56E2EFixture(t, "zt-claude-sonnet-5.6", "claude-sonnet-5-6", func(r *http.Request, _ []byte) (*http.Response, error) {
				headers := http.Header{"Content-Type": {"text/event-stream"}, "X-Request-Id": {"202612260830110872293888268d9d6adversary"}}
				return &http.Response{StatusCode: http.StatusOK, Header: headers, Body: io.NopCloser(strings.NewReader(qianxingSpontaneousSearchSSE("claude-sonnet-5-6", tc.inTokens, tc.outTokens, tc.webSearches))), Request: r}, nil
			})
			rawBody, err := json.Marshal(map[string]any{
				"model": "zt-claude-sonnet-5.6", "max_tokens": 1024, "stream": true,
				"messages": []map[string]any{{"role": "user", "content": "Search"}},
				"tools":    tc.tools,
			})
			require.NoError(t, err)
			req := httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(rawBody))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+f.key)
			rec := httptest.NewRecorder()
			f.router.ServeHTTP(rec, req)

			var row model.ZTAPIRequestSettlement
			require.NoError(t, f.db.Order("id DESC").Take(&row).Error)
			require.NotEqual(t, model.ZTAPISettlementSettled, row.Status, "adversarial or unprofitable search must never inline-settle")
			if f.calls.Load() > 0 {
				require.Equal(t, model.ZTAPISettlementPending, row.Status)
				require.Equal(t, `["web_search"]`, row.MissingDimensionsJSON)
			}
		})
	}
}
