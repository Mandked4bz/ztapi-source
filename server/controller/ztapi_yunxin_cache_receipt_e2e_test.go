package controller

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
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

func seedYunxinCachePublication(t *testing.T, db *gorm.DB, source, physical string) {
	t.Helper()
	public := "zt-" + source
	origin := "https://ai.yunxinapi.com/hub"
	mapping := fmt.Sprintf(`{%q:%q}`, source, physical)
	ch := model.Channel{Id: 2, Name: "offline", Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Key: "offline-test", BaseURL: &origin, Models: source, Group: "default", ModelMapping: &mapping, AutoBan: common.GetPointer(0), ZTAPIManaged: true, ZTAPIFamily: model.ZTAPIModelFamilyOpenAI}
	require.NoError(t, db.Create(&ch).Error)
	require.NoError(t, db.Create(&model.Ability{ChannelId: 2, Group: "default", Model: source, Enabled: true, Weight: 1}).Error)
	now := common.GetTimestamp()
	cfg := model.ZTAPIModelConfig{SourceModel: source, PublicName: &public, Protocol: model.ZTAPIProtocolOpenAICompatible, Family: model.ZTAPIModelFamilyOpenAI,
		ProviderFamily: model.ZTAPIProviderMoonshot, EnabledGroups: `["default"]`, CreatedAt: now, UpdatedAt: now}
	var price model.ZTAPIModelPriceSource
	var err error
	var sid int64
	switch source {
	case "kimi-k3":
		cfg.ID, cfg.Version, sid = 32, 14, 1765
		price, err = model.BuildZTAPIYunxinKimiK3CacheSource20261219(1)
		price.ID, price.Version = 1986, 6
	case "kimi-k3.1-pro":
		cfg.ID, cfg.Version, sid = 161, 2, 1674
		price, err = model.BuildZTAPIYunxinBTierPriceSource20261210(source, cfg.ID, 1)
		price.ID, price.Version = 1929, 1
	case "gpt-5.6-luna":
		cfg.ID, cfg.Version, sid, cfg.ProviderFamily = 81, 53, 1618, model.ZTAPIProviderOpenAI
		price = seedYunxinLunaRetail(t, db)
	default:
		t.Fatal(source)
	}
	require.NoError(t, err)
	require.NoError(t, db.Create(&cfg).Error)
	require.NoError(t, db.Create(&price).Error)
	preview, err := model.BuildZTAPIModelPricePreview(&price)
	require.NoError(t, err)
	snap := model.ZTAPIModelPublicationSnapshot{ID: sid, ModelVersion: cfg.Version, ModelConfigID: cfg.ID, SourceModel: source, PublicName: public, ProviderFamily: cfg.ProviderFamily, Protocol: cfg.Protocol, EnabledGroups: cfg.EnabledGroups, AllowedChannelIDs: "[2]",
		PriceSourceID: price.ID, PricePolicy: price.PricePolicy, TokenPriceRulesJSON: price.TokenPriceRulesJSON, SaleMultiplier: price.SaleMultiplier,
		InputPricePerMillion: decimal.RequireFromString(preview.InputSaleUSDPerMillion).InexactFloat64(), OutputPricePerMillion: decimal.RequireFromString(preview.OutputSaleUSDPerMillion).InexactFloat64(),
		CacheReadRatio: 0.1, CacheCreationRatio: 1.25, CacheCreation5mRatio: 1.25, CacheCreation1hRatio: 2, ImageRatio: 1, AudioRatio: 1, AudioCompletionRatio: 2, VerificationIDs: "[]", IdentityUpdatedAt: now, CreatedAt: now}
	if source == "kimi-k3" {
		snap.CacheCreation5mRatio = 1
	}
	if source == "gpt-5.6-luna" {
		snap.CacheCreation1hRatio = 1
	}
	require.NoError(t, db.Create(&snap).Error)
	require.NoError(t, db.Model(&cfg).Updates(map[string]any{"published": true, "publication_snapshot_id": snap.ID, "input_price_per_million": snap.InputPricePerMillion, "output_price_per_million": snap.OutputPricePerMillion}).Error)
	model.InvalidateZTAPIAliasCache()
	_, err = model.GetZTAPIRuntimePublication(public)
	require.NoError(t, err)
}

func TestZTAPIYunxinCacheResponsesThroughRelay(t *testing.T) {
	for _, tc := range []struct {
		name, source, numeric string
		want                  int
	}{
		{"K3-no-write-a", "kimi-k3", `{"total_tokens":3383,"prompt_tokens":3255,"completion_tokens":128,"prompt_tokens_details":{"cached_tokens":0},"completion_tokens_details":{"reasoning_tokens":49}}`, 5346},
		{"K3-no-write-b", "kimi-k3", `{"total_tokens":4086,"prompt_tokens":3315,"completion_tokens":771,"prompt_tokens_details":{"cached_tokens":0},"completion_tokens_details":{"reasoning_tokens":630}}`, 9841},
		{"K31-inclusive", "kimi-k3.1-pro", `{"total_tokens":3357,"cached_tokens":0,"prompt_tokens":3255,"completion_tokens":102,"prompt_tokens_details":{"cached_tokens":0,"cache_write_tokens":3072},"completion_tokens_details":{"reasoning_tokens":44}}`, 3380},
		{"GPT-telemetry", "gpt-5.6-luna", `{"input_tokens":16594,"total_tokens":16663,"output_tokens":69,"input_tokens_details":{"cached_tokens":0},"output_tokens_details":{"reasoning_tokens":0}}`, 597},
		{"GPT-TTL", "gpt-5.6-luna", `{"input_tokens":16594,"total_tokens":16663,"output_tokens":69,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens_details":{"ttl_12h_tokens":0,"ttl_30m_tokens":16510}},"output_tokens_details":{"reasoning_tokens":0}}`, 597},
		{"K31-hour", "kimi-k3.1-pro", `{"total_tokens":3357,"cache_write_5m_tokens":3071,"cache_write_1h_tokens":1,"cached_tokens":0,"prompt_tokens":3255,"completion_tokens":102,"prompt_tokens_details":{"cached_tokens":0,"cache_write_tokens":3072},"completion_tokens_details":{"reasoning_tokens":44}}`, 0},
		{"GPT-12h", "gpt-5.6-luna", `{"input_tokens":16594,"total_tokens":16663,"output_tokens":69,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens_details":{"ttl_12h_tokens":1,"ttl_30m_tokens":16510}},"output_tokens_details":{"reasoning_tokens":0}}`, 0},
		{"GPT-loss", "gpt-5.6-luna", `{"input_tokens":35,"total_tokens":36,"output_tokens":1,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens_details":{"ttl_12h_tokens":0,"ttl_30m_tokens":30}}}`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			public, physical, path := "zt-"+tc.source, tc.source+"-prime", "/v1/chat/completions"
			if strings.HasPrefix(tc.source, "gpt-") {
				physical, path = tc.source+"-hc", "/v1/responses"
			}
			f := newManagedStreamFixture(t, public, func(r *http.Request, raw []byte) (*http.Response, error) {
				require.Equal(t, "https://ai.yunxinapi.com/hub"+path, r.URL.String())
				require.Contains(t, string(raw), physical)
				body := fmt.Sprintf(`data: {"id":"chatcmpl-cacheReplay123456789","object":"chat.completion.chunk","model":%q,"choices":[{"index":0,"delta":{"role":"assistant","content":"ok"}}]}

data: {"id":"chatcmpl-cacheReplay123456789","object":"chat.completion.chunk","model":%q,"choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":%s}

data: [DONE]

`, physical, physical, tc.numeric)
				if path == "/v1/responses" {
					body = fmt.Sprintf(`event: response.created
data: {"type":"response.created","response":{"id":"resp_cacheReplay123456789","model":%q,"status":"in_progress"}}

event: response.output_text.delta
data: {"type":"response.output_text.delta","delta":"ok"}

event: response.completed
data: {"type":"response.completed","response":{"id":"resp_cacheReplay123456789","model":%q,"status":"completed","output":[],"usage":%s}}

`, physical, physical, tc.numeric)
					if tc.name == "GPT-telemetry" {
						delta := "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\n"
						timing := "event: responsesapi.websocket_timing\ndata: " + `{"type":"responsesapi.websocket_timing","id":"diag","response_id":"resp_inner","timing_metrics":{"response_id":"resp_inner","usage":null},"error":null}` + "\n\n"
						meta := "event: codex.response.metadata\ndata: " + `{"type":"codex.response.metadata","id":"diag","response":null,"usage":null}` + "\n\n"
						body = strings.Replace(body, delta, strings.Repeat(delta, 27)+timing+meta, 1)
						require.Contains(t, body, timing)
					}
				}
				return &http.Response{StatusCode: 200, Request: r, Header: http.Header{"Content-Type": {"text/event-stream"}, "X-Request-Id": {"local-yunxin-opaque-id"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
			}, func(db *gorm.DB) { seedYunxinCachePublication(t, db, tc.source, physical) })
			req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(fmt.Sprintf(`{"model":%q,"input":"fixture","stream":true,"max_output_tokens":3072}`, public)))
			req.Header.Set("Authorization", "Bearer "+f.key)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			f.router.ServeHTTP(rec, req)
			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.EqualValues(t, 1, f.calls.Load())
			if tc.name == "GPT-telemetry" {
				require.NotContains(t, rec.Body.String(), "resp_inner")
				require.NotContains(t, rec.Body.String(), "diag")
				require.Equal(t, 27, strings.Count(rec.Body.String(), "event: response.output_text.delta"))
			}
			var row model.ZTAPIRequestSettlement
			require.NoError(t, f.db.Last(&row).Error)
			if tc.want == 0 {
				require.Equal(t, model.ZTAPISettlementPending, row.Status)
				require.Zero(t, row.ChargedQuota)
				if tc.name == "GPT-loss" {
					require.Contains(t, row.MissingDimensionsJSON, "yunxin_cache_cost_unverified")
				}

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
			require.Contains(t, row.UsageJSON, `"raw_numeric_usage"`)
			require.Equal(t, model.ZTAPISettlementSettled, row.Status, "missing=%s", row.MissingDimensionsJSON)
			require.EqualValues(t, tc.want, row.ChargedQuota)
			require.Contains(t, rec.Body.String(), "response.completed")
			var user model.User
			var ledger model.BalanceLedger
			require.NoError(t, f.db.First(&user, f.user.Id).Error)
			require.NoError(t, f.db.Where("user_id = ?", f.user.Id).Last(&ledger).Error)
			require.EqualValues(t, user.Quota, ledger.BalanceAfter)
			require.EqualValues(t, f.user.Quota-tc.want, user.Quota)
		})
	}
}
