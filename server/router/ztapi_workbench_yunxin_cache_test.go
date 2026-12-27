package router

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func seedYunxinLunaRetail(t *testing.T, db *gorm.DB) model.ZTAPIModelPriceSource {
	t.Helper()
	base, err := model.BuildZTAPISupplierAdmissionTextPriceSource20261019("GPT 5.6 Luna", 81, 1, 1792428342, model.ZTAPIABFXParams{
		Mode: model.ZTAPIFXModePlatformV1, PlatformRate: decimal.RequireFromString("6.63"), UpstreamUSDRate: decimal.RequireFromString("6.7208"),
	})
	require.NoError(t, err)
	base.ID, base.Version = 1409, 34
	require.NoError(t, db.Create(&base).Error)
	reduced := base
	reduced.ID, reduced.Version, reduced.CashMarginBaseSourceID = 1872, 35, base.ID
	reduced.PricePolicy = string(model.ZTAPIPricePolicyReduction20261107)
	reduced.SaleMultiplier = "1.0000000000"
	reduced.TokenPriceRulesJSON = `[{"conditions":["输入长度≤272K"],"sale":{"cache_read":"0.0071000000","cache_write":"0.0877000000","input_tokens":"0.0702000000","output_tokens":"0.4208000000"},"retail_basis_id":1409},{"conditions":["输入长度\u003e272K"],"sale":{"cache_read":"0.0141000000","cache_write":"0.1754000000","input_tokens":"0.1403000000","output_tokens":"0.6312000000"},"retail_basis_id":1409}]`
	require.NoError(t, model.ValidateZTAPIPriceReductionSource20261107(db, &reduced))
	return reduced
}

func TestWorkbenchJointYunxinCacheReplay(t *testing.T) {
	for _, tc := range []struct {
		name, source, numeric string
		want                  int
	}{
		{"K3-no-write-a", "kimi-k3", `{"total_tokens":3383,"prompt_tokens":3255,"completion_tokens":128,"prompt_tokens_details":{"cached_tokens":0},"completion_tokens_details":{"reasoning_tokens":49}}`, 5346},
		{"K3-no-write-b", "kimi-k3", `{"total_tokens":4086,"prompt_tokens":3315,"completion_tokens":771,"prompt_tokens_details":{"cached_tokens":0},"completion_tokens_details":{"reasoning_tokens":630}}`, 9841},
		{"K31-inclusive", "kimi-k3.1-pro", `{"total_tokens":3357,"cached_tokens":0,"prompt_tokens":3255,"completion_tokens":102,"prompt_tokens_details":{"cached_tokens":0,"cache_write_tokens":3072},"completion_tokens_details":{"reasoning_tokens":44}}`, 3380},
		{"GPT-TTL", "gpt-5.6-luna", `{"input_tokens":16594,"total_tokens":16663,"output_tokens":69,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens_details":{"ttl_12h_tokens":0,"ttl_30m_tokens":16510}},"output_tokens_details":{"reasoning_tokens":0}}`, 597},
		{"K31-hour", "kimi-k3.1-pro", `{"total_tokens":3357,"cache_write_5m_tokens":3071,"cache_write_1h_tokens":1,"cached_tokens":0,"prompt_tokens":3255,"completion_tokens":102,"prompt_tokens_details":{"cached_tokens":0,"cache_write_tokens":3072},"completion_tokens_details":{"reasoning_tokens":44}}`, 0},
		{"GPT-12h", "gpt-5.6-luna", `{"input_tokens":16594,"total_tokens":16663,"output_tokens":69,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens_details":{"ttl_12h_tokens":1,"ttl_30m_tokens":16510}},"output_tokens_details":{"reasoning_tokens":0}}`, 0},
		{"GPT-loss", "gpt-5.6-luna", `{"input_tokens":35,"total_tokens":36,"output_tokens":1,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens_details":{"ttl_12h_tokens":0,"ttl_30m_tokens":30}}}`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := m2MediaRoute{"zt-" + tc.source, tc.source, tc.source + "-prime", model.ZTAPIProviderMoonshot, "responses", "chat-completions", m2YunxinOrigin, "/v1/chat/completions", 2, 0}
			id := "chatcmpl-cacheReplay123456789"
			if strings.HasPrefix(tc.source, "gpt-") {
				r.provider, r.protocol, r.path, r.upstream = model.ZTAPIProviderOpenAI, "responses", "/v1/responses", tc.source+"-hc"
				id = "resp_cacheReplay123456789"
			}
			f := newM2MediaFixtureWithMarket(t, r, setupZTAPIAuthRouterTestDB, true)
			key, task := catalogSyncMint(t, f), uuid.NewString()
			wire := fmt.Sprintf(`{"model":%q,"stream":true,"store":false,"input":[{"role":"user","content":"fixture"}],"max_output_tokens":3072}`, r.public)
			var before model.User
			require.NoError(t, f.db.First(&before, f.userID).Error)
			hold, resume := catalogSyncReserve(t, f, key, task, wire)
			client := service.GetHttpClient()
			old := client.Transport
			defer func() { client.Transport = old }()
			calls := 0
			client.Transport = rc39TestTransport(func(req *http.Request) (*http.Response, error) {
				calls++
				require.Equal(t, r.origin+r.path, req.URL.String())
				head, _, ok := strings.Cut(m2MediaSSE(r, id), `"usage":`)
				require.True(t, ok)
				sse := head + `"usage":` + tc.numeric + "}\n\ndata: [DONE]\n\n"
				if r.protocol == "responses" {
					sse = head + `"usage":` + tc.numeric + "}}\n\n"
				}
				return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(sse)), Request: req}, nil
			})
			dispatch := catalogSyncPost(t, f, key, "/responses", wire, map[string]string{"X-ZTAPI-Task": task, "X-ZTAPI-Hold": hold, "X-ZTAPI-Workbench-Stream": "resumable-v1"})
			var row model.ZTAPIRequestSettlement
			require.NoError(t, f.db.Where("operation_id = ?", hold).Take(&row).Error)
			body := fmt.Sprintf(`{"task":%q,"hold":%q,"after_seq":0,"resume_token":%q}`, task, hold, resume)
			if tc.want == 0 {
				require.Equal(t, model.ZTAPISettlementPending, row.Status)
				require.Zero(t, row.ChargedQuota)
				if tc.name == "GPT-loss" {
					require.Contains(t, row.MissingDimensionsJSON, "yunxin_cache_cost_unverified")
				}
				rec := catalogSyncPost(t, f, key, "/responses/subscribe", body, nil)
				require.Equal(t, http.StatusGone, rec.Code)
				require.Equal(t, 1, calls)
				return
			}
			if tc.name == "K31-inclusive" || tc.name == "GPT-TTL" {
				require.Contains(t, row.UsageJSON, `"yunxin_included_write"`)
				if tc.name == "K31-inclusive" {
					require.Contains(t, row.UsageJSON, `"cache_write_tokens":3072`)
				} else {
					require.Contains(t, row.UsageJSON, `"ttl_30m_tokens":16510`)
				}
				require.NotContains(t, row.ChargeDimensionsJSON, "cache_write")
			}
			for range 2 {
				rec := catalogSyncPost(t, f, key, "/responses/subscribe", body, nil)
				require.Equal(t, http.StatusOK, rec.Code, "state=%s missing=%s", row.Status, row.MissingDimensionsJSON)
				require.Contains(t, rec.Body.String(), "response.completed")
			}
			require.Equal(t, 1, calls)
			require.Equal(t, http.StatusOK, dispatch.Code)
			require.Contains(t, dispatch.Body.String(), "response.completed")
			require.Equal(t, model.ZTAPISettlementSettled, row.Status)
			require.EqualValues(t, tc.want, row.ChargedQuota)
			require.Contains(t, row.UsageJSON, `"raw_numeric_usage"`)
			var after model.User
			var last model.BalanceLedger
			require.NoError(t, f.db.First(&after, f.userID).Error)
			require.NoError(t, f.db.Where("user_id = ?", f.userID).Last(&last).Error)
			require.Equal(t, before.Quota-tc.want, after.Quota)
			require.EqualValues(t, after.Quota, last.BalanceAfter)
		})
	}
}
