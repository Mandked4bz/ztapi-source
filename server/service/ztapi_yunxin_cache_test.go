package service

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestZTAPIYunxinK3DurableReceipt(t *testing.T) {
	const noWrite = `{"total_tokens":3383,"prompt_tokens":3255,"completion_tokens":128,"prompt_tokens_details":{"cached_tokens":0},"completion_tokens_details":{"reasoning_tokens":49}}`
	for _, tc := range []struct {
		name, raw string
		charge    int
	}{
		{"short", noWrite, 5346},
		{"long", `{"total_tokens":4086,"prompt_tokens":3315,"completion_tokens":771,"prompt_tokens_details":{"cached_tokens":0},"completion_tokens_details":{"reasoning_tokens":630}}`, 9841},
		{"tampered_source", noWrite, 0},
		{"wrong_channel_owner", noWrite, 0},
		{"wrong_quota_scale", noWrite, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ZTAPI_UPSTREAM_MASTER_KEY", "offline-only-yunxin-test-seal-123456789")
			oldDB, oldLogs, oldScale := model.DB, model.LOG_DB, common.QuotaPerUnit
			t.Cleanup(func() { model.DB, model.LOG_DB, common.QuotaPerUnit = oldDB, oldLogs, oldScale })
			db, user, token := setupServiceTokenQuotaTest(t)
			model.LOG_DB, common.QuotaPerUnit = db, 500000
			require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Log{}, &model.ZTAPIRequestSettlement{}, &model.ZTAPISettlementFinalizationIntent{}, &model.ZTAPIRequestAttempt{}, &model.ZTAPISettlementLogOutbox{}, &model.ZTAPISettlementLogReceipt{}, &model.ZTAPIModelPriceSource{}))
			require.NoError(t, model.MigrateZTAPISupplierRefund(db))
			const initial = 300000
			require.NoError(t, db.Model(user).Update("quota", initial).Error)
			base := "https://ai.yunxinapi.com/hub"
			ch := model.Channel{Id: 2, Name: "offline", Key: "offline-only-test", Type: 1, Status: common.ChannelStatusEnabled, BaseURL: &base, ZTAPIManaged: tc.name != "wrong_channel_owner"}
			require.NoError(t, db.Create(&ch).Error)
			src, err := model.BuildZTAPIYunxinKimiK3CacheSource20261219(1)
			require.NoError(t, err)
			require.NoError(t, db.Create(&src).Error)
			var dims []string
			require.NoError(t, common.UnmarshalJsonStr(src.BillingDimensions, &dims))
			s := &relaycommon.ZTAPIPublicationSnapshot{PublicName: "zt-kimi-k3", SourceModel: src.SourceModel, Modality: "text",
				PublicationID: src.ModelConfigID, Version: 1, AllowedChannelIDs: []int{2}, PriceSourceID: src.ID, PriceSourceVersion: src.Version,
				PricePolicy: src.PricePolicy, BillingDimensions: dims, TokenPriceRulesJSON: src.TokenPriceRulesJSON}
			info := &relaycommon.RelayInfo{RequestId: "offline-" + tc.name, UserId: user.Id, TokenId: token.Id, TokenUnlimited: token.UnlimitedQuota, OriginModelName: s.PublicName,
				RelayFormat: types.RelayFormatOpenAIResponses, FinalRequestRelayFormat: types.RelayFormatOpenAI, IsStream: true, ZTAPIPublicationSnapshot: s,
				ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 2, ChannelBaseUrl: base, UpstreamModelName: "kimi-k3-prime", ApiKey: "fixture"}}
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest("POST", "/v1/responses", nil)
			require.Nil(t, PreConsumeBilling(ctx, 20000, info))
			require.NoError(t, BeginZTAPIBillingAttempt(info, "/v1/chat/completions"))
			require.NoError(t, ObserveZTAPIBillingResponse(info, &http.Response{StatusCode: 200, Header: http.Header{"X-Request-Id": {"local-yunxin-request"}}}))
			wire := []byte(`{"usage":` + tc.raw + "}")
			usage := relaycommon.ObserveZTAPIOpenAIChatUsage(ctx, info, wire, http.Header{})
			require.NotNil(t, usage)
			relaycommon.CaptureZTAPIUpstreamUsageEvidence(info, wire, "stream")
			if tc.name == "tampered_source" {
				require.NoError(t, db.Model(&src).Update("input_per_million", "1").Error)
			}
			if tc.name == "wrong_quota_scale" {
				common.QuotaPerUnit = 250000
			}
			PostTextConsumeQuota(ctx, info, usage, nil)
			PostTextConsumeQuota(ctx, info, usage, nil)
			var row model.ZTAPIRequestSettlement
			require.NoError(t, db.Where("request_id = ?", info.RequestId).Take(&row).Error)
			require.Contains(t, row.UsageJSON, `"raw_numeric_usage"`)
			require.EqualValues(t, tc.charge, row.ChargedQuota)
			var got model.User
			require.NoError(t, db.First(&got, user.Id).Error)
			var last model.BalanceLedger
			require.NoError(t, db.Where("user_id = ?", user.Id).Last(&last).Error)
			require.EqualValues(t, got.Quota, last.BalanceAfter)
			if tc.charge == 0 {
				require.Equal(t, model.ZTAPISettlementPending, row.Status)
				require.Contains(t, row.MissingDimensionsJSON, "yunxin_cache_cost_unverified")
				require.Equal(t, initial-20000, got.Quota)
			} else {
				require.Equal(t, model.ZTAPISettlementSettled, row.Status)
				require.Equal(t, initial-tc.charge, got.Quota)
				require.Equal(t, 1, got.RequestCount)
			}
		})
	}
}

func TestYunxinK3RealMarginFloor(t *testing.T) {
	src, err := model.BuildZTAPIYunxinKimiK3CacheSource20261219(1)
	require.NoError(t, err)
	check := relaycommon.ZTAPIUsageDimensionResult{Dimensions: []relaycommon.ZTAPIUsageDimension{
		{Dimension: "input_tokens", Unit: "token", Quantity: 3255},
		{Dimension: "output_tokens", Unit: "token", Quantity: 128},
	}}
	observed := map[string]int64{"input": 3255, "output": 128}
	require.True(t, yunxinK3CostGate(src, check, 5346, observed))
	require.False(t, yunxinK3CostGate(src, check, 4800, observed)) // positive gross but below 5% net
	require.False(t, yunxinK3CostGate(src, check, 4200, observed))
	observed["input"]++
	require.False(t, yunxinK3CostGate(src, check, 5346, observed))
}
