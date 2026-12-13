package relay

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func guardClaudeRequest(t *testing.T, source, body string) (*gin.Context, *rc.RelayInfo, *dto.ClaudeRequest) {
	t.Helper()
	public, provider, protocol, err := model.ZTAPIXcloudPublicIdentity20261128(source)
	require.NoError(t, err)
	id, parentID := 140, int64(1904)
	if source == "claude-sonnet-5-5" {
		id, parentID = 128, 1896
	}
	cfg := model.ZTAPIModelConfig{ID: id, SourceModel: source, PublicName: &public, ProviderFamily: provider, Protocol: protocol, EnabledGroups: `["default"]`}
	parent, err := model.BuildZTAPIXcloudPriceSource20261128(cfg, "claude-max", 1, "")
	require.NoError(t, err)
	parent.ID, parent.Version = parentID, 1
	frozen, err := model.BuildZTAPITokenQuotaGuardSourceV1(cfg, parent, 4, 1)
	require.NoError(t, err)
	p, err := model.BuildZTAPIModelPricePreview(&frozen)
	require.NoError(t, err)
	s := &rc.ZTAPIPublicationSnapshot{PricePolicy: frozen.PricePolicy, PublicationID: id, GuardSnapshotID: 4001, PriceSourceID: 3001, PriceSourceVersion: frozen.Version, Version: 2,
		PublicName: public, SourceModel: source, Modality: "text", AllowedChannelIDs: []int{4}, AllowedGroups: []string{"default"}, AuthorizedGroup: "default", SaleMultiplier: "1",
		BillingDimensions: p.BillingDimensions, SaleUSD: p.SaleUSD, TokenPriceRulesJSON: frozen.TokenPriceRulesJSON,
		InputPricePerMillion: 1, OutputPricePerMillion: 1, CacheReadRatio: 1, CacheCreationRatio: 1, CacheCreation5mRatio: 1, CacheCreation1hRatio: 1, ImageRatio: 1, AudioRatio: 1, AudioCompletionRatio: 1}
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/messages", nil)
	common.SetContextKey(ctx, constant.ContextKeyChannelId, 4)
	common.SetContextKey(ctx, constant.ContextKeyChannelType, constant.ChannelTypeOpenAI)
	common.SetContextKey(ctx, constant.ContextKeyChannelBaseUrl, "https://www.xcloudtoken.com")
	var req dto.ClaudeRequest
	require.NoError(t, common.UnmarshalJsonStr(body, &req))
	req.Model = public
	return ctx, &rc.RelayInfo{OriginModelName: public, RelayFormat: types.RelayFormatClaude, Request: &req, ZTAPIPublicationSnapshot: s}, &req
}

func TestGuardNativeClaudeReservation(t *testing.T) {
	for _, tc := range []struct {
		name, model, body string
		prompt, want      int
	}{
		{"ordinary", "claude-haiku-5-5", `{"max_tokens":4,"messages":[{"role":"user","content":"hello"}]}`, 6324, 202},
		{"mixed", "claude-haiku-5-5", `{"max_tokens":4,"system":[{"type":"text","text":"prefix","cache_control":{"type":"ephemeral","ttl":"1h"}}],"messages":[{"role":"user","content":[{"type":"text","text":"suffix","cache_control":{"type":"ephemeral","ttl":"5m"}}]}]}`, 6324, 403},
		{"default TTL on tool", "claude-haiku-5-5", `{"max_tokens":4,"tools":[{"name":"lookup","input_schema":{"type":"object"},"cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":"hi"}]}`, 6324, 252},
		{"automatic top-level cache", "claude-haiku-5-5", `{"max_tokens":4,"cache_control":{"type":"ephemeral","ttl":"1h"},"messages":[{"role":"user","content":"hi"}]}`, 6324, 403},
		{"schema property is not a breakpoint", "claude-haiku-5-5", `{"max_tokens":4,"tools":[{"name":"lookup","input_schema":{"type":"object","properties":{"cache_control":{"type":"string"}}}}],"messages":[{"role":"user","content":"hi"}]}`, 6324, 202},
		{"small native cap", "claude-sonnet-5-5", `{"max_tokens":1,"messages":[{"role":"user","content":"hi"}]}`, 500, 319},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, info, req := guardClaudeRequest(t, tc.model, tc.body)
			meta := req.GetTokenCountMeta()
			got, err := helper.ModelPriceHelper(ctx, info, tc.prompt, meta)
			require.NoError(t, err)
			require.Equal(t, tc.want, got.QuotaToPreConsume)
			require.Equal(t, int(*req.MaxTokens), meta.MaxTokens)
		})
	}
}

func TestGuardNativeClaudeReservationDefaultsOnlyTheHold(t *testing.T) {
	ctx, info, req := guardClaudeRequest(t, "claude-haiku-5-5", `{"messages":[{"role":"user","content":"hello"}]}`)
	snapshot := info.ZTAPIPublicationSnapshot
	units := make(map[string]int64, len(snapshot.BillingDimensions))
	for _, dimension := range snapshot.BillingDimensions {
		units[dimension] = 0
	}
	units["input_tokens"] = 1000
	units["output_tokens"] = 4096
	_, want, err := model.ZTAPIFrozenGuardQuote(snapshot, snapshot.AllowedChannelIDs[0], units)
	require.NoError(t, err)

	price, err := helper.ModelPriceHelper(ctx, info, 1000, req.GetTokenCountMeta())
	require.NoError(t, err)
	require.Equal(t, want, int64(price.QuotaToPreConsume))
	require.Nil(t, req.MaxTokens)
}

type nativeGuardBalance struct {
	rc.BillingSettler
	held, available, target int
}

func (b *nativeGuardBalance) GetPreConsumedQuota() int { return b.held }
func (b *nativeGuardBalance) Reserve(target int) error {
	b.target = target
	if target > b.available {
		return model.ErrInsufficientTokenQuota
	}
	b.held = target
	return nil
}

type guardTransport func(*http.Request) (*http.Response, error)

func (f guardTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGuardNativeClaudeRejectsShortfallBeforeTransport(t *testing.T) {
	const initial = `{"max_tokens":4,"messages":[{"role":"user","content":"prefix"}]}`
	const body = `{"max_tokens":4,"messages":[{"role":"user","content":"prefix"}],"cache_control":{"type":"ephemeral","ttl":"1h"}}`
	ctx, info, req := guardClaudeRequest(t, "claude-haiku-5-5", initial)
	common.SetContextKey(ctx, constant.ContextKeyOriginalModel, info.ZTAPIPublicationSnapshot.SourceModel)
	info.SetEstimatePromptTokens(6324)
	price, err := helper.ModelPriceHelper(ctx, info, 6324, req.GetTokenCountMeta())
	require.NoError(t, err)
	require.Equal(t, 202, price.QuotaToPreConsume)
	common.SetContextKey(ctx, constant.ContextKeyChannelParamOverride, map[string]any{"cache_control": map[string]any{"type": "ephemeral", "ttl": "1h"}})
	b := &nativeGuardBalance{held: price.QuotaToPreConsume, available: 402}
	info.Billing = b
	if service.GetHttpClient() == nil {
		service.InitHttpClient()
	}
	client := service.GetHttpClient()
	old := client.Transport
	t.Cleanup(func() { client.Transport = old })
	calls := 0
	var sent []byte
	client.Transport = guardTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		sent, _ = io.ReadAll(r.Body)
		return nil, errors.New("offline transport: no upstream")
	})
	apiErr := ClaudeHelper(ctx, info)
	require.NotNil(t, apiErr)
	require.Equal(t, http.StatusForbidden, apiErr.StatusCode, "%v", apiErr)
	require.Equal(t, types.ErrorCodePreConsumeTokenQuotaFailed, apiErr.GetErrorCode())
	require.Equal(t, 403, b.target)
	require.Equal(t, 202, b.held)
	require.Zero(t, calls)

	b.available = 403
	require.Nil(t, helper.ReserveNativeClaudeGuardDispatch(info, []byte(body), service.CountTextToken))
	require.Equal(t, 403, b.held)
	b.target = 0
	require.Nil(t, helper.ReserveNativeClaudeGuardDispatch(info, []byte(body), service.CountTextToken))
	require.Zero(t, b.target, "the same reservation is not added again")

	// Changing the prompt after admission must not reuse the old 6324-token
	// estimate unchanged while pricing a larger, cacheable outbound prefix.
	common.SetContextKey(ctx, constant.ContextKeyChannelParamOverride, map[string]any{
		"cache_control": map[string]any{"type": "ephemeral", "ttl": "1h"},
		"system":        strings.Repeat("additional server context ", 12000),
	})
	b.available = b.held
	apiErr = ClaudeHelper(ctx, info)
	require.NotNil(t, apiErr)
	require.Equal(t, http.StatusForbidden, apiErr.StatusCode)
	require.Greater(t, b.target, 403)
	require.Zero(t, calls)

	common.SetContextKey(ctx, constant.ContextKeyChannelParamOverride, map[string]any{
		"cache_control": map[string]any{"type": "ephemeral", "ttl": "1h"},
		"system":        []any{map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": "YQ=="}}},
	})
	apiErr = ClaudeHelper(ctx, info)
	require.NotNil(t, apiErr)
	require.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	require.ErrorContains(t, apiErr, "rewritten media")
	require.Zero(t, calls)

	ctx, info, req = guardClaudeRequest(t, "claude-sonnet-5-5", `{"max_tokens":1,"messages":[{"role":"user","content":"hi"}]}`)
	common.SetContextKey(ctx, constant.ContextKeyOriginalModel, info.ZTAPIPublicationSnapshot.SourceModel)
	info.SetEstimatePromptTokens(500)
	price, err = helper.ModelPriceHelper(ctx, info, 500, req.GetTokenCountMeta())
	require.NoError(t, err)
	require.Equal(t, 319, price.QuotaToPreConsume)
	const credential = "offline-sonnet-fixture"
	db := setupZTAPIImageBillingChain(t, ctx, info, 319, -1)
	require.NoError(t, model.MigrateZTAPIXcloudSampleMargin(db))
	common.SetContextKey(ctx, constant.ContextKeyChannelId, 4)
	common.SetContextKey(ctx, constant.ContextKeyChannelKey, credential)
	common.SetContextKey(ctx, constant.ContextKeyOriginalModel, info.ZTAPIPublicationSnapshot.SourceModel)
	require.NoError(t, model.ObserveXcloudSamplePoll(db, info.ZTAPIPublicationSnapshot.SourceModel, 4, fmt.Sprintf("%x", sha256.Sum256([]byte(credential))), time.Now()))
	require.Nil(t, service.PreConsumeBilling(ctx, 319, info))
	apiErr = ClaudeHelper(ctx, info)
	require.NotNil(t, apiErr)
	require.NotContains(t, apiErr.Error(), "offline transport", "do not leak transport details")
	require.Equal(t, 1, calls, "a funded short native request must reach the offline transport")
	var row model.ZTAPIRequestSettlement
	require.NoError(t, db.Where("request_id = ?", info.RequestId).Take(&row).Error)
	var registered int64
	require.NoError(t, db.Table("ztapi_xcloud_sample_requests").Where("settlement_id = ? AND channel_id = ? AND status = ?", row.ID, 4, "pending").Count(&registered).Error)
	require.EqualValues(t, 1, registered)
	var wire dto.ClaudeRequest
	require.NoError(t, json.Unmarshal(sent, &wire))
	require.Equal(t, uint(1), *wire.MaxTokens)
}

func TestGuardNativeClaudeScopeAndMissingEstimate(t *testing.T) {
	ctx, info, req := guardClaudeRequest(t, "claude-haiku-5-5", `{"max_tokens":4,"cache_control":{"type":"ephemeral","ttl":"1h"},"messages":[{"role":"user","content":"hi"}]}`)
	_, err := helper.ModelPriceHelper(ctx, info, 0, req.GetTokenCountMeta())
	require.ErrorContains(t, err, "requires an input estimate")
	info.ZTAPIPublicationSnapshot.PricePolicy = types.ZTAPIXcloudPricePolicy20261128
	_, err = helper.ModelPriceHelper(ctx, info, 0, req.GetTokenCountMeta())
	require.NoError(t, err, "the guard cannot impose a new admission rule on an old snapshot")

	ctx, info, req = guardClaudeRequest(t, "claude-sonnet-5-5", `{"max_tokens":1,"messages":[{"role":"user","content":"hi"}]}`)
	info.RelayFormat = types.RelayFormatOpenAI
	info.Request = &dto.GeneralOpenAIRequest{Model: req.Model, MaxTokens: req.MaxTokens}
	bridged, err := helper.ModelPriceHelper(ctx, info, 500, info.Request.GetTokenCountMeta())
	require.NoError(t, err)
	require.Equal(t, 2925, bridged.QuotaToPreConsume, "an OpenAI chat bridge reserves the 4096-token Claude reasoning output floor")
}
