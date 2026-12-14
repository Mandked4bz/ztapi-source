package controller

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/types"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func seedZTAPIAstraReceiptFixture(t *testing.T, db *gorm.DB, name, sourceModel string) {
	t.Helper()
	cfg := model.ZTAPIModelConfig{
		ID: 159, SourceModel: sourceModel, PublicName: &name, Published: true, Version: 2,
		Family: model.ZTAPIModelFamilyOpenAI, Protocol: model.ZTAPIProtocolOpenAICompatible,
		ProviderFamily: model.ZTAPIProviderOpenAI, EnabledGroups: `["default"]`,
	}
	require.NoError(t, db.Create(&cfg).Error)
	source, err := model.BuildZTAPIYunxinBTierPriceSource20261210(sourceModel, cfg.ID, 1)
	require.NoError(t, err)
	source.Version = 1
	require.NoError(t, db.Create(&source).Error)
	preview, err := model.BuildZTAPIModelPricePreview(&source)
	require.NoError(t, err)
	cacheRatio := func(dimension string) float64 {
		return decimal.RequireFromString(preview.CostUSD[dimension]).
			Div(decimal.RequireFromString(preview.InputCostUSDPerMillion)).Round(8).InexactFloat64()
	}
	snapshot := model.ZTAPIModelPublicationSnapshot{
		ModelConfigID: cfg.ID, ModelVersion: cfg.Version, SourceModel: sourceModel, PublicName: name,
		Protocol: cfg.Protocol, ProviderFamily: cfg.ProviderFamily, EnabledGroups: cfg.EnabledGroups,
		AllowedChannelIDs: "[2]", PriceSourceID: source.ID, PricePolicy: source.PricePolicy,
		SaleMultiplier: "1", TokenPriceRulesJSON: source.TokenPriceRulesJSON,
		InputPricePerMillion:  decimal.RequireFromString(preview.InputSaleUSDPerMillion).InexactFloat64(),
		OutputPricePerMillion: decimal.RequireFromString(preview.OutputSaleUSDPerMillion).InexactFloat64(),
		CacheReadRatio:        cacheRatio(model.ZTAPIBillingDimensionCacheRead), CacheCreationRatio: cacheRatio(model.ZTAPIBillingDimensionCacheWrite),
		CacheCreation5mRatio: 1.25, CacheCreation1hRatio: 2,
		ImageRatio: 1, AudioRatio: 1, AudioCompletionRatio: 1, VerificationIDs: "[]", IdentityUpdatedAt: 1, CreatedAt: 2,
	}
	require.NoError(t, db.Create(&snapshot).Error)
	require.NoError(t, db.Model(&cfg).Update("publication_snapshot_id", snapshot.ID).Error)
	model.InvalidateZTAPIAliasCache()
}

func TestZTAPIHealthE2EResponsesAstraDisconnectSettlesLargeToolReceipt(t *testing.T) {
	f := newZTAPIHealthE2EFixtureForModel(t, "zt-gpt-6.2-astra", "gpt-6.2-astra")
	disconnected, finished := make(chan struct{}), make(chan struct{})
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(finished)
		stop := context.AfterFunc(r.Context(), func() { close(disconnected) })
		defer stop()
		f.router.ServeHTTP(w, r)
	}))
	defer gateway.Close()
	const toolDone = `{"type":"response.output_item.done","item":{"type":"function_call","id":"fc_local","call_id":"call_local","name":"lookup","arguments":"{\"a\":1}"}}`
	frame := func(content string) string { return "data: " + content + "\n\n" }
	terminal := fmt.Sprintf(`{"type":"response.completed","response":{"id":"resp_local","status":"completed","output":[{"type":"reasoning","id":"rs_local","encrypted_content":"%s"},{"type":"function_call","id":"fc_local","call_id":"call_local","name":"lookup","arguments":"{\"a\":1}"}],"usage":{"input_tokens":10,"output_tokens":5,"total_tokens":15,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0},"output_tokens_details":{"reasoning_tokens":3}}}}`,
		strings.Repeat("A", 160<<10))
	require.Greater(t, len(terminal), 128<<10)
	f.queue(ztapiE2EReply{status: 200, stream: true, body: frame(
		`{"type":"response.reasoning_summary_text.done","text":"fixture summary"}`) + frame(toolDone),
		tail: func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-disconnected:
				_, _ = io.WriteString(w, frame(`{"type":"response.output_item.done","item":{"type":"reasoning","id":"rs_local"}}`)+frame(terminal))
				w.(http.Flusher).Flush()
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
				t.Error("gateway never observed the downstream disconnect")
			}
		}})
	req, err := http.NewRequest(http.MethodPost, gateway.URL+"/v1/responses",
		strings.NewReader(`{"model":"zt-gpt-6.2-astra","stream":true,"max_output_tokens":64,"input":"fixture"}`))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+f.key)
	resp, err := (&http.Client{Timeout: 6 * time.Second}).Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	scanner := bufio.NewScanner(resp.Body)
	seenTool := false
	for scanner.Scan() {
		if strings.Contains(scanner.Text(), `"id":"fc_local"`) {
			seenTool = true
			break
		}
	}
	require.True(t, seenTool, "disconnect must occur after the tool item reaches the client")
	require.NoError(t, resp.Body.Close())
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("gateway did not finish durable billing")
	}
	var rows []model.ZTAPIRequestSettlement
	require.NoError(t, f.db.Find(&rows).Error)
	require.Len(t, rows, 1)
	row := rows[0]
	require.Equal(t, model.ZTAPISettlementSettled, row.Status, row.UsageJSON)
	require.True(t, row.Dispatched)
	require.EqualValues(t, 89, row.ChargedQuota)
	require.Equal(t, row.ChargedQuota, row.TokenChargedQuota)
	require.EqualValues(t, 1, row.FinalAttempt)
	var ledger model.BalanceLedger
	require.NoError(t, f.db.Where("user_id = ?", f.user.Id).Last(&ledger).Error)
	balances := f.balances(t)
	require.EqualValues(t, ztapiE2EInitialQuota-row.ChargedQuota, balances.UserQuota)
	require.EqualValues(t, balances.UserQuota, ledger.BalanceAfter)
	require.Equal(t, balances.UserQuota, balances.TokenRemain)
	require.EqualValues(t, 1, balances.Logs)
	var proof struct {
		Evidence types.ZTAPIMeteringEvidence `json:"ztapi_metering_evidence"`
	}
	require.NoError(t, common.UnmarshalJsonStr(row.UsageJSON, &proof))
	require.Equal(t, "response.completed", proof.Evidence.UpstreamTerminal)
	require.Equal(t, "disconnected", proof.Evidence.DownstreamWriteState)
	require.Equal(t, 1, proof.Evidence.UsageObservations)
	require.EqualValues(t, 1, f.calls.Load())
}

func TestZTAPIHealthE2EResponsesFirstFailurePersistsAutoReleaseEvidence(t *testing.T) {
	f := newZTAPIHealthE2EFixture(t)
	f.queue(ztapiE2EReply{status: 200, stream: true,
		body: "data: " + `{"type":"response.failed","response":{"status":"failed","output":[],"error":{"code":"server_error","message":"fixture failure"}}}` + "\n\n"})
	w := f.request(t, "/v1/responses", f.publicName, f.key, "fast-sse-failure", true)
	require.Contains(t, w.Body.String(), "response.failed")
	row := f.assertSettlement(t, 0, model.ZTAPISettlementPending, []int{1})
	require.NoError(t, model.MigrateZTAPIXcloudSampleMargin(f.db))
	triage, err := model.InspectZTAPIPendingTriage(f.db, row, time.Now())
	require.NoError(t, err)
	require.Equal(t, "A", triage.Tier)
	require.False(t, triage.CanRelease)
	require.True(t, triage.Evidence.ResponsesFailedBeforeOutput)
	require.NotNil(t, triage.Evidence.UpstreamAttemptMS)
	require.Less(t, *triage.Evidence.UpstreamAttemptMS, int64(3000))
	released, err := model.ReleaseZTAPITriagedPending(row.ID, 0, time.Now().Add(16*time.Minute))
	require.NoError(t, err)
	require.Equal(t, model.ZTAPISettlementReleased, released.Status)
	balances := f.balances(t)
	require.Equal(t, ztapiE2EInitialQuota, balances.UserQuota)
	require.Equal(t, ztapiE2EInitialQuota, balances.TokenRemain)
	require.Zero(t, balances.Logs)
}
