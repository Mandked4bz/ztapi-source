package controller

import (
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
	"github.com/tidwall/gjson"
	"gorm.io/gorm"
)

func seedQianxingCodexPublication(t *testing.T, db *gorm.DB, source string) {
	t.Helper()
	public := "zt-" + source
	origin := "https://fast.qianxing.pro"
	ch := model.Channel{
		Id:           13,
		Name:         "Qianxing Codex",
		Type:         constant.ChannelTypeOpenAI,
		Status:       common.ChannelStatusEnabled,
		Key:          "offline-qianxing-test",
		BaseURL:      &origin,
		Models:       source,
		Group:        "default",
		AutoBan:      common.GetPointer(0),
		ZTAPIManaged: true,
		ZTAPIFamily:  model.ZTAPIModelFamilyOpenAI,
	}
	require.NoError(t, db.Create(&ch).Error)
	require.NoError(t, db.Create(&model.Ability{ChannelId: 13, Group: "default", Model: source, Enabled: true, Weight: 1}).Error)

	now := common.GetTimestamp()
	cfg := model.ZTAPIModelConfig{
		ID:             170,
		Version:        2,
		SourceModel:    source,
		PublicName:     &public,
		Protocol:       model.ZTAPIProtocolOpenAICompatible,
		Family:         model.ZTAPIModelFamilyOpenAI,
		ProviderFamily: model.ZTAPIProviderOpenAI,
		EnabledGroups:  `["default"]`,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	require.NoError(t, db.Create(&cfg).Error)

	retail, err := model.BuildZTAPIYunxinBTierPriceSource20261210("gpt-6.2-astra", 159, 1)
	require.NoError(t, err)
	retail.ID, retail.Version = 1935, 3
	require.NoError(t, db.Create(&retail).Error)

	cost, err := model.BuildZTAPIQianxingProcurementSource(source, cfg.ID, 1, now, strings.Repeat("a", 64))
	require.NoError(t, err)
	cost.ID = 1983
	require.NoError(t, db.Create(&cost).Error)

	preview, err := model.BuildZTAPIModelPricePreview(&retail)
	require.NoError(t, err)
	basePublic := "zt-gpt-6.2-astra"
	baseCfg := model.ZTAPIModelConfig{
		ID:             159,
		Version:        1,
		SourceModel:    "gpt-6.2-astra",
		PublicName:     &basePublic,
		Protocol:       model.ZTAPIProtocolOpenAICompatible,
		Family:         model.ZTAPIModelFamilyOpenAI,
		ProviderFamily: model.ZTAPIProviderOpenAI,
		EnabledGroups:  `["default"]`,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	require.NoError(t, db.Create(&baseCfg).Error)
	priorSnap := model.ZTAPIModelPublicationSnapshot{
		ID:                    1670,
		ModelVersion:          1,
		ModelConfigID:         159,
		SourceModel:           "gpt-6.2-astra",
		PublicName:            basePublic,
		ProviderFamily:        cfg.ProviderFamily,
		Protocol:              cfg.Protocol,
		EnabledGroups:         cfg.EnabledGroups,
		AllowedChannelIDs:     "[2]",
		PriceSourceID:         retail.ID,
		PricePolicy:           retail.PricePolicy,
		TokenPriceRulesJSON:   retail.TokenPriceRulesJSON,
		SaleMultiplier:        retail.SaleMultiplier,
		InputPricePerMillion:  decimal.RequireFromString(preview.InputSaleUSDPerMillion).InexactFloat64(),
		OutputPricePerMillion: decimal.RequireFromString(preview.OutputSaleUSDPerMillion).InexactFloat64(),
		CacheReadRatio:        0.05,
		CacheCreationRatio:    1.25,
		CacheCreation5mRatio:  1.25,
		CacheCreation1hRatio:  2.5,
		ImageRatio:            1,
		AudioRatio:            1,
		AudioCompletionRatio:  1,
		VerificationIDs:       "[]",
		IdentityUpdatedAt:     now,
		CreatedAt:             now,
	}
	require.NoError(t, db.Create(&priorSnap).Error)
	require.NoError(t, db.First(&priorSnap, priorSnap.ID).Error)
	snap := priorSnap
	snap.ID = 1760
	snap.ModelVersion = cfg.Version
	snap.ModelConfigID = cfg.ID
	snap.SourceModel = source
	snap.PublicName = public
	snap.AllowedChannelIDs = "[13]"
	snap.QianxingCostSourceID = cost.ID
	snap.QianxingRetailSnapshotID = priorSnap.ID
	require.NoError(t, db.Create(&snap).Error)
	require.NoError(t, db.Model(&cfg).Updates(map[string]any{
		"published":                true,
		"publication_snapshot_id":  snap.ID,
		"input_price_per_million":  snap.InputPricePerMillion,
		"output_price_per_million": snap.OutputPricePerMillion,
	}).Error)
	model.InvalidateZTAPIAliasCache()
	_, err = model.GetZTAPIRuntimePublication(public)
	require.NoError(t, err)
}

func TestZTAPIQianxingCodexChatCompletionsBridgesToNativeResponsesAndSettles(t *testing.T) {
	const zeroWriteUsage = `{"input_tokens":32,"output_tokens":96,"total_tokens":128,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0,"cache_write_tokens_details":{"ttl_30m_tokens":0,"ttl_12h_tokens":0}},"output_tokens_details":{"reasoning_tokens":20}}`

	for _, stream := range []bool{false, true} {
		name := "nonstream"
		if stream {
			name = "stream"
		}
		t.Run(name, func(t *testing.T) {
			f := newManagedStreamFixture(t, "zt-gpt-6.3-astra", func(r *http.Request, raw []byte) (*http.Response, error) {
				require.Equal(t, "https://fast.qianxing.pro/v1/responses", r.URL.String())
				require.Equal(t, "gpt-6.3-astra", gjson.GetBytes(raw, "model").String())
				require.EqualValues(t, 1024, gjson.GetBytes(raw, "max_output_tokens").Int())
				require.False(t, gjson.GetBytes(raw, "temperature").Exists())
				require.False(t, gjson.GetBytes(raw, "top_p").Exists())
				require.Equal(t, stream, gjson.GetBytes(raw, "stream").Bool())

				headers := http.Header{"X-New-Api-Request-Id": {"20261231155500000000000000000000testwire"}}
				if !stream {
					headers.Set("Content-Type", "application/json")
					body := `{"id":"resp_qx_nonstream","object":"response","status":"completed","model":"gpt-6.3-astra","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Bridged OK"}]}],"usage":` + zeroWriteUsage + `}`
					return &http.Response{StatusCode: http.StatusOK, Request: r, Header: headers, Body: io.NopCloser(strings.NewReader(body))}, nil
				}
				headers.Set("Content-Type", "text/event-stream")
				sse := strings.Join([]string{
					`event: codex.response.metadata` + "\n" + `data: {"type":"codex.response.metadata","id":"diag1","response":null,"usage":null,"error":null}`,
					`event: response.created` + "\n" + `data: {"type":"response.created","response":{"id":"resp_qx_stream","model":"gpt-6.3-astra","status":"in_progress"}}`,
					`event: response.output_text.delta` + "\n" + `data: {"type":"response.output_text.delta","delta":"Bridged OK"}`,
					`event: responsesapi.websocket_timing` + "\n" + `data: {"type":"responsesapi.websocket_timing","id":"diag2","response_id":"resp_internal","timing_metrics":{"response_id":"resp_internal","usage":null,"error":null},"response":null,"usage":null,"error":null}`,
					`event: response.completed` + "\n" + `data: {"type":"response.completed","response":{"id":"resp_qx_stream","model":"gpt-6.3-astra","status":"completed","output":[],"usage":` + zeroWriteUsage + `}}`,
				}, "\n\n") + "\n\n"
				return &http.Response{StatusCode: http.StatusOK, Request: r, Header: headers, Body: io.NopCloser(strings.NewReader(sse))}, nil
			}, func(db *gorm.DB) {
				seedQianxingCodexPublication(t, db, "gpt-6.3-astra")
			})

			var userBefore model.User
			require.NoError(t, f.db.First(&userBefore, f.user.Id).Error)

			payload := `{"model":"zt-gpt-6.3-astra","messages":[{"role":"user","content":"short summary"}],"max_tokens":100,"temperature":0.7,"top_p":0.9`
			if stream {
				payload += `,"stream":true,"stream_options":{"include_usage":true}`
			}
			payload += `}`
			req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(payload))
			req.Header.Set("Authorization", "Bearer "+f.key)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			f.router.ServeHTTP(rec, req)

			require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
			require.EqualValues(t, 1, f.calls.Load())
			require.Contains(t, rec.Body.String(), "Bridged OK")
			require.NotContains(t, rec.Body.String(), "resp_internal")
			require.NotContains(t, rec.Body.String(), "diag1")
			if stream {
				require.Contains(t, rec.Body.String(), "[DONE]")
			}

			var row model.ZTAPIRequestSettlement
			require.NoError(t, f.db.Last(&row).Error)
			require.Equal(t, model.ZTAPISettlementSettled, row.Status, "missing=%s usage=%s", row.MissingDimensionsJSON, row.UsageJSON)
			require.Greater(t, row.ChargedQuota, int64(0))
			require.LessOrEqual(t, row.ChargedQuota, row.ReservedQuota)

			var userAfter model.User
			require.NoError(t, f.db.First(&userAfter, f.user.Id).Error)
			require.Equal(t, int64(userBefore.Quota)-row.ChargedQuota, int64(userAfter.Quota))
		})
	}
}
