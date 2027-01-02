package router

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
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
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func newWorkbenchClaude56Fixture(t *testing.T, publicName, sourceModel string) m2MediaFixture {
	return newWorkbenchClaude56SnapshotFixture(t, publicName, sourceModel, 0)
}

func newWorkbenchClaude56SnapshotFixture(t *testing.T, publicName, sourceModel string, snapshotID int64) m2MediaFixture {
	t.Helper()
	t.Setenv("ZTAPI_HEALTH_ENABLED", "false")
	t.Setenv("ZTAPI_WORKBENCH_MARKET_HEALTH", "false")
	t.Setenv("ZTAPI_WORKBENCH_SINGLE_UPLOAD", "true")
	t.Setenv("ZTAPI_UPSTREAM_MASTER_KEY", strings.Repeat("fixture-only-", 3))
	t.Setenv("ZTAPI_WORKBENCH_DISABLE_STREAM_RESUME", "false")

	oldCrypto := common.CryptoSecret
	common.CryptoSecret = "local-qianxing-s792-resume-fixture"
	t.Cleanup(func() { common.CryptoSecret = oldCrypto })
	t.Cleanup(service.SetWorkbenchStreamStoreForTest(service.NewMemoryWorkbenchStreamStore()))

	translate := common.TranslateMessage
	require.NoError(t, i18n.Init())
	t.Cleanup(func() { common.TranslateMessage = translate })
	initializeRouterRelayTestColumnNames(t)
	db := setupZTAPIAuthRouterTestDB(t)

	oldRate, oldBatch, oldQuota := setting.ModelRequestRateLimitEnabled, common.BatchUpdateEnabled, common.QuotaPerUnit
	oldGlobal, oldCritical := common.GlobalApiRateLimitEnable, common.CriticalRateLimitEnable
	setting.ModelRequestRateLimitEnabled, common.BatchUpdateEnabled, common.QuotaPerUnit = false, false, 500_000
	common.GlobalApiRateLimitEnable, common.CriticalRateLimitEnable = false, false
	t.Cleanup(func() {
		setting.ModelRequestRateLimitEnabled, common.BatchUpdateEnabled, common.QuotaPerUnit = oldRate, oldBatch, oldQuota
		common.GlobalApiRateLimitEnable, common.CriticalRateLimitEnable = oldGlobal, oldCritical
		model.InvalidateZTAPIAliasCache()
	})
	ratio_setting.InitRatioSettings()
	service.InitTokenEncoders()
	require.NoError(t, db.AutoMigrate(
		&model.Channel{}, &model.Ability{}, &model.BalanceLedger{}, &model.BillingRefundPending{},
		&model.ZTAPIRequestSettlement{}, &model.ZTAPIRequestAttempt{}, &model.ZTAPISettlementFinalizationIntent{},
		&model.ZTAPIWorkbenchTask{}, &model.ZTAPIModelConfig{}, &model.ZTAPIModelPriceSource{},
		&model.ZTAPIModelPublicationSnapshot{}, &model.ZTAPIAuditEvent{}, &model.ZTAPIHealthState{}, &model.ZTAPIHealthEvent{},
		&model.ZTAPIWorkbenchFusedAttempt{}, &model.ZTAPIWorkbenchRecoveryOwner{},
	))
	require.NoError(t, model.MigrateZTAPISupplierRefund(db))
	require.NoError(t, model.MigrateZTAPIAttemptBilling(db))
	require.NoError(t, model.MigrateZTAPISettlementLogOutbox(db))
	require.NoError(t, model.MigrateLogDBZTAPISettlementLogs(db))
	require.NoError(t, model.MigrateZTAPIFinanceAlerts(db))

	if service.GetHttpClient() == nil {
		service.InitHttpClient()
	}

	const origin = "https://fast.qianxing.pro"
	cred := m2MediaCredential(14)
	mapping, err := common.Marshal(map[string]string{sourceModel: sourceModel})
	require.NoError(t, err)
	mapped := string(mapping)
	require.NoError(t, db.Create(&model.Channel{
		Id: 14, Name: "Qianxing Claude Max", Type: constant.ChannelTypeOpenAI,
		Status: common.ChannelStatusEnabled, Key: cred, ZTAPIManaged: true,
		ZTAPIFamily: model.ZTAPIModelFamilyClaude, BaseURL: common.GetPointer(origin),
		Group: "default", Models: sourceModel, ModelMapping: &mapped,
	}).Error)
	require.NoError(t, db.Create(&model.Ability{Group: "default", Model: sourceModel, ChannelId: 14, Enabled: true, Weight: 1}).Error)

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
		ProviderFamily: model.ZTAPIProviderAnthropic,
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
		ID: snapshotID,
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

	limit := int64(5_000_000)
	user := model.User{
		Username: "wb-s792-user", AffCode: "wb-s792", Status: common.UserStatusEnabled,
		Role: common.RoleCommonUser, Group: "default", Quota: int(2 * limit),
	}
	require.NoError(t, db.Create(&user).Error)
	access, err := service.IssueZTAPIAccessToken(user.Id, time.Now())
	require.NoError(t, err)

	route := m2MediaRoute{publicName, sourceModel, sourceModel, model.ZTAPIProviderAnthropic, "messages", "messages", origin, "/v1/messages", 14, 6656}
	execPin := &model.ZTAPIWorkbenchExecution{
		Role: "project", ClientProtocol: "messages", UpstreamProtocol: "messages",
		SourceModel: sourceModel, UpstreamModel: sourceModel,
		PriceSourceID: pub.PriceSourceID, PriceSourceVersion: pub.PriceSourceVersion,
		ReceiptSHA256:          common.HashZTAPIKey("s792-text-" + publicName),
		ImageInputs:            model.ZTAPIWorkbenchInlineImageInputs,
		MaxInputTokensPerImage: 6656,
		ImageReceiptSHA256:     model.QianxingWorkbenchImageReceipt(sourceModel),
	}
	pins := []WorkbenchAcceptanceModel{{
		Model: publicName, Version: pub.Version, SnapshotID: pub.SnapshotID,
		ChannelID: 14, UpstreamOrigin: origin, CredentialSHA256: common.HashZTAPIKey(cred),
		Execution: execPin,
	}}
	engine := gin.New()
	engine.Use(middleware.RequestId(), middleware.I18n())
	require.NoError(t, mountWorkbenchPilotConfig(engine, workbenchPilotConfig{
		WorkbenchAcceptanceConfig: WorkbenchAcceptanceConfig{UserIDs: []int{user.Id}, TaskLimitQuota: limit, Models: pins},
		OpusBeta:                  true, JointExecution: true, DispatchEnabled: true,
	}))
	return m2MediaFixture{db: db, engine: engine, route: route, routes: []m2MediaRoute{route}, current: pub, userID: user.Id, access: access, limit: limit}
}

func workbench41ToolsMessagesWire(t *testing.T, publicName string, extraTool map[string]any) string {
	t.Helper()
	tools := make([]map[string]any, 0, 42)
	for i := 0; i < 41; i++ {
		tools = append(tools, map[string]any{
			"name":        fmt.Sprintf("mcp__ztapi_tool_%02d", i+1),
			"description": fmt.Sprintf("Workbench project local tool %02d for workspace editing and search", i+1),
			"input_schema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"path":  map[string]any{"type": "string", "description": "Workspace relative path"},
					"query": map[string]any{"type": "string", "description": "Search pattern"},
				},
				"required": []string{"path"},
			},
		})
	}
	if extraTool != nil {
		tools = append(tools, extraTool)
	}
	raw, err := json.Marshal(map[string]any{
		"model":      publicName,
		"max_tokens": 4096,
		"stream":     true,
		"messages":   []map[string]any{{"role": "user", "content": "Inspect the project architecture and answer concisely."}},
		"tools":      tools,
	})
	require.NoError(t, err)
	return string(raw)
}

func workbenchSpontaneousSearchSSE(sourceModel string, inTokens, outTokens, webSearches int) string {
	return strings.Join([]string{
		`event: message_start`,
		fmt.Sprintf(`data: {"type":"message_start","message":{"id":"msg_32170_repro","type":"message","role":"assistant","model":%q,"content":[],"stop_reason":null,"stop_sequence":null,"usage":{"input_tokens":%d,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":0},"output_tokens":1}}}`, sourceModel, inTokens),
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Project inspection completed without dropping message_stop."}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":0}`,
		``,
		`event: message_delta`,
		fmt.Sprintf(`data: {"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"input_tokens":%d,"cache_creation_input_tokens":0,"cache_read_input_tokens":0,"cache_creation":{"ephemeral_5m_input_tokens":0,"ephemeral_1h_input_tokens":0},"output_tokens":%d,"server_tool_use":{"web_search_requests":%d}}}`, inTokens, outTokens, webSearches),
		``,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
		``,
	}, "\n")
}

// Reproduces live settlement #32170: 41 Workbench local custom tools on zt-claude-opus-5.6 / zt-claude-sonnet-5.6
// where Channel #14 spontaneously emits server_tool_use.web_search_requests = 1.
func TestWorkbenchS792SpontaneousSearchSettlesInlineAndSubscribeReturns200(t *testing.T) {
	for _, sku := range []struct {
		publicName        string
		sourceModel       string
		fused             bool
		usePlatformFused  bool
		wantChargedQuota  int64
		wantSupplierQuota int64
	}{
		{"zt-claude-opus-5.6", "claude-opus-5-6", false, false, 19410, 41838},
		{"zt-claude-sonnet-5.6", "claude-sonnet-5-6", false, false, 9705, 24419},
		{"zt-claude-opus-5.5", "claude-opus-5-5", true, true, 0, 41838},
	} {
		t.Run(fmt.Sprintf("%s/fused-%t", sku.publicName, sku.fused), func(t *testing.T) {
			var f m2MediaFixture
			if sku.usePlatformFused {
				t.Setenv("ZTAPI_WORKBENCH_SINGLE_UPLOAD", "true")
				f = newM2MediaFixture(t, m2MediaRoute{
					sku.publicName, sku.sourceModel, sku.sourceModel, model.ZTAPIProviderAnthropic,
					"messages", "messages", "https://fast.qianxing.pro", "/v1/messages", 14, 6656,
				})
			} else {
				f = newWorkbenchClaude56Fixture(t, sku.publicName, sku.sourceModel)
			}
			key := catalogSyncMint(t, f)
			wire := workbench41ToolsMessagesWire(t, sku.publicName, nil)

			var userBefore model.User
			require.NoError(t, f.db.First(&userBefore, f.userID).Error)

			task, hold, resume := uuid.NewString(), "", ""
			headers := map[string]string{"X-ZTAPI-Task": task, "X-ZTAPI-Workbench-Stream": "resumable-v1"}
			controls := map[string]string{}
			if sku.fused {
				attempt := uuid.NewString()
				hold = uuid.NewSHA1(uuid.NameSpaceOID, []byte(fmt.Sprintf("workbench-native-v1/%d/%s/%s/0", f.userID, task, attempt))).String()
				resume = strings.Repeat("a", 64)
				controls["X-ZTAPI-Workbench-Fused"], controls["X-ZTAPI-Workbench-Proof"] = "single-v1", resume
				for k, v := range controls {
					headers[k] = v
				}
				headers["X-ZTAPI-Workbench-Attempt"], headers["X-ZTAPI-Workbench-Step"], headers["X-ZTAPI-Workbench-Stage"] = attempt, uuid.NewString(), "main"
			} else {
				hold, resume = catalogSyncReserve(t, f, key, task, wire)
			}
			headers["X-ZTAPI-Hold"] = hold

			client := service.GetHttpClient()
			oldTransport := client.Transport
			defer func() { client.Transport = oldTransport }()
			var calls atomic.Int32
			client.Transport = rc39TestTransport(func(req *http.Request) (*http.Response, error) {
				calls.Add(1)
				require.Equal(t, http.MethodPost, req.Method)
				require.Equal(t, "https://fast.qianxing.pro/v1/messages", req.URL.String())
				raw, err := io.ReadAll(req.Body)
				require.NoError(t, err)
				require.Contains(t, string(raw), `"mcp__ztapi_tool_41"`)
				sse := workbenchSpontaneousSearchSSE(sku.sourceModel, 11792, 130, 1)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header: http.Header{
						"Content-Type": {"text/event-stream"},
						"X-Request-Id": {"202612260830110872293888268d9d69jaemOV2"},
					},
					Body:    io.NopCloser(strings.NewReader(sse)),
					Request: req,
				}, nil
			})

			dispatch := catalogSyncPost(t, f, key, "/messages", wire, headers)
			require.Equal(t, http.StatusOK, dispatch.Code, dispatch.Body.String())
			require.Contains(t, dispatch.Body.String(), "event: message_stop", "terminal message_stop frame must not be withheld")

			sub := catalogSyncPost(t, f, key, "/messages/subscribe", fmt.Sprintf(`{"task":%q,"hold":%q,"after_seq":1,"resume_token":%q}`, task, hold, resume), controls)
			require.Equal(t, http.StatusOK, sub.Code, "subscribe must replay HTTP 200 instead of HTTP 410: %s", sub.Body.String())
			require.Contains(t, sub.Body.String(), "event: message_stop")

			cancel := catalogSyncPost(t, f, key, "/messages/cancel", fmt.Sprintf(`{"task":%q,"hold":%q,"resume_token":%q}`, task, hold, resume), controls)
			require.Equal(t, http.StatusOK, cancel.Code, cancel.Body.String())

			require.EqualValues(t, 1, calls.Load())
			var row model.ZTAPIRequestSettlement
			require.NoError(t, f.db.Where("operation_id = ?", hold).Take(&row).Error)
			require.Equal(t, model.ZTAPISettlementSettled, row.Status, row.MissingDimensionsJSON)
			require.Equal(t, "[]", row.MissingDimensionsJSON)
			if sku.wantChargedQuota > 0 {
				require.Equal(t, sku.wantChargedQuota, row.ChargedQuota)
			} else {
				require.Positive(t, row.ChargedQuota)
			}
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
			foundWebSearchAudit := false
			for _, it := range stored.Dims.Items {
				if it.Dimension == "web_search" && it.Quantity == 1 {
					foundWebSearchAudit = true
				}
			}
			require.True(t, foundWebSearchAudit)

			var userAfter model.User
			require.NoError(t, f.db.First(&userAfter, f.userID).Error)
			require.Equal(t, userBefore.Quota-int(row.ChargedQuota), userAfter.Quota)
			var ledger model.BalanceLedger
			require.NoError(t, f.db.Where("user_id = ?", f.userID).Order("id DESC").Take(&ledger).Error)
			require.EqualValues(t, userAfter.Quota, ledger.BalanceAfter)
		})
	}
}

func TestWorkbenchS792RejectsExplicitServerSearchAndFailsClosedOnInversion(t *testing.T) {
	t.Run("explicit_server_web_search_rejected_before_dispatch", func(t *testing.T) {
		f := newWorkbenchClaude56Fixture(t, "zt-claude-opus-5.6", "claude-opus-5-6")
		key := catalogSyncMint(t, f)
		badWire := workbench41ToolsMessagesWire(t, "zt-claude-opus-5.6", map[string]any{
			"type": "web_search_20250305",
			"name": "web_search",
		})
		rec := catalogSyncPost(t, f, key, "/messages/reserve", fmt.Sprintf(`{"task":%q,"request":%q,"model":"zt-claude-opus-5.6","legs":[{"stage":"main","wire":%q}]}`,
			uuid.NewString(), uuid.NewString(), badWire), nil)
		require.NotEqual(t, http.StatusOK, rec.Code, "explicit server web_search_20250305 must be rejected")
	})

	for _, tc := range []struct {
		name        string
		inTokens    int
		outTokens   int
		webSearches int
	}{
		{"margin_inversion_tiny_tokens", 10, 5, 1},
		{"web_search_requests_3", 11792, 130, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newWorkbenchClaude56Fixture(t, "zt-claude-sonnet-5.6", "claude-sonnet-5-6")
			key := catalogSyncMint(t, f)
			wire := workbench41ToolsMessagesWire(t, "zt-claude-sonnet-5.6", nil)
			task := uuid.NewString()
			hold, resume := catalogSyncReserve(t, f, key, task, wire)

			client := service.GetHttpClient()
			oldTransport := client.Transport
			defer func() { client.Transport = oldTransport }()
			client.Transport = rc39TestTransport(func(req *http.Request) (*http.Response, error) {
				sse := workbenchSpontaneousSearchSSE("claude-sonnet-5-6", tc.inTokens, tc.outTokens, tc.webSearches)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"text/event-stream"}, "X-Request-Id": {"202612260830110872293888268d9d6failclosed"}},
					Body:       io.NopCloser(strings.NewReader(sse)),
					Request:    req,
				}, nil
			})

			dispatch := catalogSyncPost(t, f, key, "/messages", wire, map[string]string{
				"X-ZTAPI-Task":             task,
				"X-ZTAPI-Hold":             hold,
				"X-ZTAPI-Workbench-Stream": "resumable-v1",
			})
			require.NotContains(t, dispatch.Body.String(), "event: message_stop")

			sub := catalogSyncPost(t, f, key, "/messages/subscribe", fmt.Sprintf(`{"task":%q,"hold":%q,"after_seq":1,"resume_token":%q}`, task, hold, resume), nil)
			require.Equal(t, http.StatusGone, sub.Code)

			var row model.ZTAPIRequestSettlement
			require.NoError(t, f.db.Where("operation_id = ?", hold).Take(&row).Error)
			require.Equal(t, model.ZTAPISettlementPending, row.Status)
			require.Equal(t, `["web_search"]`, row.MissingDimensionsJSON)
		})
	}
}
