package service

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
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
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service/openaicompat"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestZTAPIWorkbenchGenerationV2MessagesWithAndWithoutImages(t *testing.T) {
	const public = "zt-test-claude"
	const control = `,"thinking":{"type":"adaptive"},"output_config":{"effort":"high"}`
	for _, images := range []bool{false, true} {
		part := `{"type":"text","text":"test"}`
		if images {
			png := base64.StdEncoding.EncodeToString(workbenchVisionPNG(t, 1, 1))
			part = workbenchVisionBlock(types.RelayFormatClaude, "image/png", png)
		}
		wire := func(fields string) []byte {
			return []byte(fmt.Sprintf(`{"model":%q,"stream":true,"max_tokens":512,"messages":[{"role":"user","content":[%s]}]%s}`, public, part, fields))
		}
		validate := func(data []byte, policy *workbenchGenerationWire) (int, error) {
			if images {
				_, output, err := inspectWorkbenchImageWire(data, public, types.RelayFormatClaude, policy)
				return output, err
			}
			output, _, err := workbenchMessagesWire(data, public, policy)
			return output, err
		}
		body := wire(control)
		hash := sha256.Sum256(body)
		policy := &workbenchGenerationWire{adaptiveEfforts: []string{"high", "none"}}
		output, err := validate(body, policy)
		require.NoError(t, err)
		require.Equal(t, 512, output)
		require.Equal(t, hash, sha256.Sum256(body), "validation must not modify original wire")
		outbound := policy.control.outboundWire()
		_, err = validate(body, &outbound)
		require.NoError(t, err)
		require.Equal(t, policy.control, outbound.control)
		_, err = validate(body, nil)
		require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid)
		_, err = validate(wire(""), nil)
		require.NoError(t, err, "legacy request has no controls")
		_, err = validate(wire(`,"thinking":{"type":"disabled"}`), policy)
		require.NoError(t, err)
		require.Equal(t, workbenchGenerationControl{mode: "disabled", effort: "none"}, policy.control)
		for _, fields := range []string{
			`,"thinking":{"type":"adaptive"}`,
			`,"output_config":{"effort":"high"}`,
			`,"thinking":{"type":"disabled"},"output_config":{"effort":"high"}`,
			`,"thinking":{"type":"adaptive","budget_tokens":1024},"output_config":{"effort":"high"}`,
			`,"thinking":{"type":"adaptive"},"output_config":{"effort":"high","effort":"max"}`,
			`,"thinking":{"type":"adaptive"},"output_config":{"effort":"high","format":{}}`,
			strings.ReplaceAll(control, `"high"`, `"max"`),
			control + `,"temperature":0`,
		} {
			_, err = validate(wire(fields), policy)
			require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid, fields)
		}
	}
}

func generationFixture(t *testing.T, public, source, upstream, protocol string, channel int, images bool) (*relaycommon.ZTAPIPublicationSnapshot, model.ZTAPIWorkbenchExecution) {
	t.Helper()
	format, client := types.RelayFormat(types.RelayFormatOpenAIResponses), "responses"
	if protocol == "messages" {
		format, client = types.RelayFormatClaude, "messages"
	}
	price, cap := workbenchVisionPolicy(t, format)
	price.PublicName, price.SourceModel, price.AllowedChannelIDs = public, source, []int{channel}
	price.PublicationID, price.Version = 1, 1
	e := model.ZTAPIWorkbenchExecution{Role: "project", ClientProtocol: client, UpstreamProtocol: protocol,
		SourceModel: source, UpstreamModel: upstream, PinnedChannelID: channel,
		PriceSourceID: price.PriceSourceID, PriceSourceVersion: price.PriceSourceVersion, ReceiptSHA256: strings.Repeat("a", 64)}
	if images {
		e.ImageInputs, e.MaxInputTokensPerImage, e.ImageReceiptSHA256 = model.ZTAPIWorkbenchInlineImageInputs,
			cap.MaxInputTokensPerImage, strings.Repeat("b", 64)
	}
	return price, e
}

func TestZTAPIWorkbenchQianxingAstraSummaryIsOutboundOnly(t *testing.T) {
	const public, source, origin = "zt-gpt-6.3-astra", "gpt-6.3-astra", "https://fast.qianxing.pro"
	const format = types.RelayFormatOpenAIResponses
	price, execution := generationFixture(t, public, source, source, "responses", 41, false)
	execution.PinnedUpstreamOrigin = origin
	frozen, err := common.Marshal(price)
	require.NoError(t, err)
	wire := func(alias, reasoning string) string {
		return fmt.Sprintf(`{"model":%q,"input":"fixture","stream":true,"store":false,"max_output_tokens":2048%s}`, alias, reasoning)
	}
	hold := &model.ZTAPIRequestSettlement{WorkbenchTaskID: "test", PublicModel: public, PriceSnapshotJSON: string(frozen), WorkbenchOutputMax: 2048}
	info := &relaycommon.RelayInfo{RelayFormat: format, ZTAPIPublicationSnapshot: price,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelId: execution.PinnedChannelID, ChannelType: constant.ChannelTypeOpenAI,
			UpstreamModelName: source, ChannelBaseUrl: origin}}
	control := `,"reasoning":{"effort":"high"}`
	session := &ztapiDurableBilling{row: hold, info: info, workbenchExecution: execution,
		workbenchGeneration: workbenchGenerationControl{effort: "high"}}
	info.Billing = session
	original := wire(public, control)
	hold.WorkbenchBodySHA256 = common.HashZTAPIKey(original)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Request = c.Request.WithContext(model.WithZTAPIWorkbenchExecution(c.Request.Context(), execution))
	check := func(input string, limit int) (string, error) {
		hold.WorkbenchOutboundMax = limit
		req := httptest.NewRequest(http.MethodPost, origin+"/v1/responses", strings.NewReader(input))
		req.Header.Set("Content-Type", "application/json")
		if err := CheckZTAPIWorkbenchOutbound(info, req); err != nil {
			return "", err
		}
		out, err := io.ReadAll(req.Body)
		require.Equal(t, int64(len(out)), req.ContentLength)
		return string(out), err
	}
	upstream := wire(source, control)
	withSummary := strings.Replace(upstream, `"effort":"high"`, `"effort":"high","summary":"auto"`, 1)
	t.Setenv("ZTAPI_WORKBENCH_QIANXING_ASTRA_REASONING_SUMMARY", "false")
	got, err := check(upstream, len(withSummary))
	require.NoError(t, err)
	require.Equal(t, upstream, got)
	t.Setenv("ZTAPI_WORKBENCH_QIANXING_ASTRA_REASONING_SUMMARY", "true")
	got, err = check(upstream, len(withSummary))
	require.NoError(t, err)
	require.Equal(t, withSummary, got)
	require.Equal(t, common.HashZTAPIKey(original), hold.WorkbenchBodySHA256)
	got, err = check(upstream, len(withSummary)-1)
	require.NoError(t, err)
	require.Equal(t, upstream, got, "summary cannot grow the adopted wire budget")
	_, err = check(withSummary, len(withSummary))
	require.Error(t, err, "preexisting summary must fail before the trusted transform")
	_, err = ZTAPIWorkbenchPinnedResponsesWireOutput(c, []byte(strings.Replace(withSummary, source, public, 1)), price)
	require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid, "client ingress shape stays strict")
	for _, level := range []string{"none", ""} {
		session.workbenchGeneration.effort = level
		payload := wire(source, "")
		if level != "" {
			payload = wire(source, strings.Replace(control, "high", level, 1))
		}
		got, err = check(payload, len(withSummary))
		require.NoError(t, err)
		require.Equal(t, payload, got)
	}
}

func TestZTAPIWorkbenchQianxingWebSocketRequiresFrozenRoute(t *testing.T) {
	const public, source, origin = "zt-gpt-6.3-astra", "gpt-6.3-astra", "https://fast.qianxing.pro"
	price, execution := generationFixture(t, public, source, source, "responses", 13, false)
	price.QianxingCostSourceID = 1
	execution.PinnedUpstreamOrigin = origin
	info := &relaycommon.RelayInfo{
		IsStream: true, RelayMode: relayconstant.RelayModeResponses, RelayFormat: types.RelayFormatOpenAIResponses,
		ZTAPIPublicationSnapshot: price,
		ChannelMeta:              &relaycommon.ChannelMeta{ChannelId: 13, UpstreamModelName: source, ApiKey: "offline"},
	}
	hold := &ztapiDurableBilling{row: &model.ZTAPIRequestSettlement{PublicModel: public, WorkbenchTaskID: "hold"}, workbenchExecution: execution}
	info.Billing = hold
	req, err := http.NewRequest(http.MethodPost, origin+"/v1/responses", strings.NewReader("{}"))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer offline")
	t.Setenv("ZTAPI_WORKBENCH_QIANXING_RESPONSES_WEBSOCKET", "false")
	require.False(t, ZTAPIWorkbenchQianxingWebSocket(info, req))
	t.Setenv("ZTAPI_WORKBENCH_QIANXING_RESPONSES_WEBSOCKET", "true")
	require.True(t, ZTAPIWorkbenchQianxingWebSocket(info, req))
	info.ChannelId = 14
	require.False(t, ZTAPIWorkbenchQianxingWebSocket(info, req))
	info.ChannelId = 13
	req.URL.RawQuery = "unapproved=1"
	require.False(t, ZTAPIWorkbenchQianxingWebSocket(info, req))
	req.URL.RawQuery = ""
	req.Header.Set("Authorization", "Bearer spoofed")
	require.False(t, ZTAPIWorkbenchQianxingWebSocket(info, req))
	req.Header.Set("Authorization", "Bearer offline")
	price.QianxingCostSourceID = 0
	require.False(t, ZTAPIWorkbenchQianxingWebSocket(info, req))
	price.QianxingCostSourceID = 1
	price.AllowedChannelIDs = []int{13, 2}
	require.False(t, ZTAPIWorkbenchQianxingWebSocket(info, req))
	price.AllowedChannelIDs = []int{13}
	info.Billing = nil
	require.False(t, ZTAPIWorkbenchQianxingWebSocket(info, req))
}

func TestZTAPIWorkbenchGenerationResponsesWireIsStrictAndPinned(t *testing.T) {
	price, e := generationFixture(t, "zt-gpt-6.1-sol", "gpt-6.1-sol", "gpt-6.1-sol-hc", "responses", 2, true)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	baseCtx := c.Request.Context()
	c.Request = c.Request.WithContext(model.WithZTAPIWorkbenchExecution(baseCtx, e))
	wire := func(control string) []byte {
		return []byte(fmt.Sprintf(`{"model":%q,"input":"fixture","stream":true,"store":false,"max_output_tokens":2048%s}`, price.PublicName, control))
	}
	for _, value := range []string{"low", "medium", "high"} {
		data := wire(fmt.Sprintf(`,"reasoning":{"effort":%q}`, value))
		output, err := ZTAPIWorkbenchPinnedResponsesWireOutput(c, data, price)
		require.NoError(t, err)
		require.Equal(t, 2048, output)
		_, err = ZTAPIWorkbenchWireOutput(data, price.PublicName)
		require.Error(t, err, "pure validation cannot opt in")
	}
	for _, bad := range []string{
		`,"reasoning":null`, `,"reasoning":{}`, `,"reasoning":{"effort":null}`, `,"reasoning":{"effort":1}`,
		`,"reasoning":{"effort":"xhigh"}`, `,"reasoning":{"effort":" High "}`, `,"reasoning":{"effort":"high","summary":"auto"}`,
		`,"reasoning":{"effort":"low","effort":"high"}`, `,"reasoning":{"Effort":"high"}`, `,"Reasoning":{"effort":"high"}`,
		`,"reasoning":{"effort":"low"},"reasoning":{"effort":"high"}`, `,"reasoning_effort":"high"`,
		`,"thinking":{"type":"enabled","budget_tokens":1024}`, `,"temperature":0`,
	} {
		t.Run(bad, func(t *testing.T) {
			_, err := ZTAPIWorkbenchPinnedResponsesWireOutput(c, wire(bad), price)
			require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid)
		})
	}
	data := wire(`,"reasoning":{"effort":"high"}`)
	for _, mutate := range []func(*model.ZTAPIWorkbenchExecution){
		func(e *model.ZTAPIWorkbenchExecution) { e.PinnedChannelID = 0 },
		func(e *model.ZTAPIWorkbenchExecution) { e.PinnedChannelID = 7 },
		func(e *model.ZTAPIWorkbenchExecution) { e.UpstreamProtocol = "chat-completions" },
		func(e *model.ZTAPIWorkbenchExecution) { e.UpstreamModel = e.SourceModel },
		func(e *model.ZTAPIWorkbenchExecution) { e.PriceSourceVersion++ },
	} {
		wrong := e
		mutate(&wrong)
		c.Request = c.Request.WithContext(model.WithZTAPIWorkbenchExecution(baseCtx, wrong))
		_, err := ZTAPIWorkbenchPinnedResponsesWireOutput(c, data, price)
		require.Error(t, err)
		_, err = ZTAPIWorkbenchPinnedResponsesWireOutput(c, wire(""), price)
		require.NoError(t, err, "no-control legacy text remains valid")
	}
}

func TestZTAPIWorkbenchGenerationResponsesAdoptionAndOutbound(t *testing.T) {
	const task, hold = "9f1039cf-53b8-442d-af65-550f68a156fe", "8194d472-e6be-4453-87b3-abfc60db22b1"
	const format, maxOutput = types.RelayFormatOpenAIResponses, 2048
	for _, tc := range []struct {
		name, public, source, upstream, protocol, level string
		images                                          bool
	}{
		{"native-text", "zt-gpt-6.1-sol", "gpt-6.1-sol", "gpt-6.1-sol-hc", "responses", "medium", false},
		{"native-image", "zt-gpt-6.1-sol", "gpt-6.1-sol", "gpt-6.1-sol-hc", "responses", "medium", true},
		{"chat-text", "zt-glm-5", "glm-5", "glm-5", "chat-completions", "medium", false},
		{"chat-image", "zt-kimi-k2.5", "kimi-k2.5", "kimi-k2.5", "chat-completions", "medium", true},
		{"v2-native-text", "zt-gpt-5.6-luna", "gpt-5.6-luna", "gpt-5.6-luna-hc", "responses", "xhigh", false},
		{"v2-native-image", "zt-gpt-5.6-luna", "gpt-5.6-luna", "gpt-5.6-luna-hc", "responses", "none", true},
		{"deepseek-prime-bridge", "zt-deepseek-v4-pro", "deepseek-v4-pro", "deepseek-v4-pro-prime", "chat-completions", "high", false},
		{"kimi-prime-bridge", "zt-kimi-k3.1-pro-highspeed", "kimi-k3.1-pro-highspeed", "kimi-k3.1-pro-highspeed-prime", "chat-completions", "high", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The approved sol pin requires an independently attested image
			// capability, even when the particular request contains only text.
			price, e := generationFixture(t, tc.public, tc.source, tc.upstream, tc.protocol, 2, tc.images || tc.protocol == "responses")
			value := fmt.Sprintf(`{"effort":%q}`, tc.level)
			control := `,"reasoning":` + value
			raw := fmt.Sprintf(`{"model":%q,"input":"fixture","stream":true,"store":false,"max_output_tokens":2048%s}`, tc.public, control)
			current := func() *gin.Context {
				c, _ := gin.CreateTestContext(httptest.NewRecorder())
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(raw))
				c.Request = c.Request.WithContext(model.WithZTAPIWorkbenchExecution(c.Request.Context(), e))
				t.Cleanup(func() { common.CleanupBodyStorage(c) })
				return c
			}
			var bounds model.ZTAPIWorkbenchNativeBounds
			var quota int64
			if tc.images {
				block := workbenchVisionBlock(format, "image/png", base64.StdEncoding.EncodeToString(workbenchVisionPNG(t, 1, 1)))
				raw = fmt.Sprintf(`{"model":%q,"input":[{"role":"user","content":[%s]}],"stream":true,"store":false,"max_output_tokens":2048%s}  `, tc.public, block, control)
				cap, ok := ZTAPIWorkbenchImageCapabilityForContext(current().Request.Context(), price, format)
				require.True(t, ok)
				reject := cap
				reject.execution = model.ZTAPIWorkbenchExecution{}
				_, err := ZTAPIWorkbenchAuthorizeImageWire([]byte(raw), price, format, reject)
				require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid)
				for _, bad := range []string{`{"effort":"unverified"}`, `null`, `{"effort":"low","effort":"medium"}`} {
					_, err := ZTAPIWorkbenchAuthorizeImageWire([]byte(strings.Replace(raw, value, bad, 1)), price, format, cap)
					require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid)
				}
				auth, err := ZTAPIWorkbenchAuthorizeImageWire([]byte(raw), price, format, cap)
				require.NoError(t, err)
				bounds, quota = auth.ZTAPIWorkbenchNativeBounds, auth.ReservedQuota
			} else {
				output, err := ZTAPIWorkbenchPinnedResponsesWireOutput(current(), []byte(raw), price)
				require.NoError(t, err)
				require.Equal(t, maxOutput, output)
				bounds = model.ZTAPIWorkbenchNativeBounds{BodySHA256: common.HashZTAPIKey(raw), OutboundBytes: 2*len(raw) + 512, MaxOutput: output}
				quota, err = ZTAPIWorkbenchQuote(price, bounds.OutboundBytes, output)
				require.NoError(t, err)
			}
			require.Equal(t, common.HashZTAPIKey(raw), bounds.BodySHA256)
			db, user, token := setupServiceTokenQuotaTest(t)
			require.NoError(t, db.Model(user).Update("quota", 100000).Error)
			require.NoError(t, db.Model(token).Updates(map[string]any{"unlimited_quota": false, "remain_quota": 100000,
				"expired_time": time.Now().Add(10 * time.Minute).Unix(), "model_limits_enabled": true,
				"model_limits": tc.public, "workbench_only": true}).Error)
			require.NoError(t, db.AutoMigrate(&model.ZTAPIRequestSettlement{}, &model.ZTAPIRequestAttempt{}, &model.ZTAPIWorkbenchTask{}))
			frozen, err := common.Marshal(price)
			require.NoError(t, err)
			_, err = model.BeginZTAPIWorkbenchBatch(task, 90000, []model.ZTAPIWorkbenchLeg{{Stage: "main", Native: &bounds,
				Settlement: model.ZTAPIRequestSettlement{OperationID: hold, RequestID: hold, UserID: user.Id, TokenID: token.Id,
					PublicModel: tc.public, PriceSnapshotJSON: string(frozen), ReservedQuota: quota}}})
			require.NoError(t, err)
			contextFor := func(request string, snapshot *relaycommon.ZTAPIPublicationSnapshot, execution model.ZTAPIWorkbenchExecution) *gin.Context {
				c := current()
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(request)).
					WithContext(model.WithZTAPIWorkbenchExecution(c.Request.Context(), execution))
				c.Set("id", user.Id)
				c.Set("token_id", token.Id)
				relaycommon.SetZTAPIPublicationSnapshot(c, snapshot)
				BindZTAPIWorkbenchRelayHold(c, task, hold)
				return c
			}
			c := contextFor(raw, price, e)
			require.Nil(t, PreflightZTAPIWorkbenchRelay(c, format))
			require.NotNil(t, PreflightZTAPIWorkbenchRelay(contextFor(strings.Replace(raw, value, `{"effort":"low"}`, 1), price, e), format))
			changed := price.Clone()
			changed.Version++
			require.NotNil(t, PreflightZTAPIWorkbenchRelay(contextFor(raw, changed, e), format))
			infoFor := func() *relaycommon.RelayInfo {
				return &relaycommon.RelayInfo{UserId: user.Id, TokenId: token.Id, OriginModelName: tc.public,
					RelayFormat: format, RelayMode: relayconstant.RelayModeResponses, ZTAPIPublicationSnapshot: price,
					ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 2, ChannelType: constant.ChannelTypeOpenAI,
						UpstreamModelName: tc.upstream, ChannelBaseUrl: model.ZTAPIWorkbenchOpusBetaOrigin}}
			}
			wrong := e
			wrong.PriceSourceVersion++
			badInfo := infoFor()
			c.Request = c.Request.WithContext(model.WithZTAPIWorkbenchExecution(c.Request.Context(), wrong))
			require.NotNil(t, adoptZTAPIWorkbenchHold(c, 1, badInfo))
			require.Nil(t, badInfo.Billing)
			c.Request = c.Request.WithContext(model.WithZTAPIWorkbenchExecution(c.Request.Context(), e))
			info := infoFor()
			require.Nil(t, adoptZTAPIWorkbenchHold(c, 1, info))
			require.True(t, info.ZTAPIWorkbenchBoundOutput)

			path, outbound, field := "/v1/responses", strings.Replace(raw, tc.public, tc.upstream, 1), control
			if tc.protocol == "chat-completions" {
				path, field = model.ZTAPIWorkbenchChatPath, fmt.Sprintf(`,"reasoning_effort":%q`, tc.level)
				var request dto.OpenAIResponsesRequest
				require.NoError(t, common.Unmarshal([]byte(outbound), &request))
				converted, err := openaicompat.ResponsesRequestToChatCompletionsRequest(&request)
				require.NoError(t, err)
				converted.Request.StreamOptions = &dto.StreamOptions{IncludeUsage: true}
				encoded, err := common.Marshal(converted.Request)
				require.NoError(t, err)
				outbound = string(encoded)
			}
			check := func(data string) error {
				req := httptest.NewRequest(http.MethodPost, info.ChannelBaseUrl+path, strings.NewReader(data))
				req.Header.Set("Content-Type", "application/json")
				err := CheckZTAPIWorkbenchOutbound(info, req)
				if err == nil {
					got, readErr := io.ReadAll(req.Body)
					require.NoError(t, readErr)
					require.Equal(t, data, string(got), "guard must not rewrite admitted bytes")
				}
				return err
			}
			require.Contains(t, outbound, field)
			require.NoError(t, check(outbound))
			require.Error(t, check(strings.Replace(outbound, field, "", 1)))
			require.Error(t, check(strings.Replace(outbound, field, strings.Replace(field, `"`+tc.level+`"`, `"low"`, 1), 1)))
			require.Error(t, check(strings.Replace(outbound, field, field+field, 1)))
			require.Error(t, check(strings.Replace(outbound, field, field+`,"temperature":0`, 1)))
			info.ChannelBaseUrl = "https://different.invalid/hub"
			require.Error(t, check(outbound), "the final destination must still match the adopted execution pin")
			info.ChannelBaseUrl = model.ZTAPIWorkbenchOpusBetaOrigin
			session := info.Billing.(*ztapiDurableBilling)
			session.workbenchGeneration = workbenchGenerationControl{}
			require.Error(t, check(outbound), "a legacy hold cannot inject a control")
			require.NoError(t, check(strings.Replace(outbound, field, "", 1)))
		})
	}
}

func TestZTAPIWorkbenchGenerationNativeMessagesPolicyAndWire(t *testing.T) {
	const format = types.RelayFormatClaude
	const public, source = model.ZTAPIWorkbenchNativeSonnetModel, model.ZTAPIWorkbenchNativeSonnetSource
	price, e := generationFixture(t, public, source, source, "messages", 4, true)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	c.Request = c.Request.WithContext(model.WithZTAPIWorkbenchExecution(c.Request.Context(), e))
	wire := func(alias, extra string, max int) string {
		return fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"fixture"}],"stream":true,"max_tokens":%d%s}`, alias, max, extra)
	}
	enabled := func(budget int) string {
		return fmt.Sprintf(`,"thinking":{"type":"enabled","budget_tokens":%d}`, budget)
	}
	for _, budget := range []int{1024, 2048, 4096} {
		raw := []byte(wire(public, enabled(budget), budget+1))
		_, err := ZTAPIWorkbenchPinnedMessagesWireOutput(c, raw, price)
		require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid, "the live pin does not support the manual budget")
		_, err = ZTAPIWorkbenchMessagesOutput(raw, public)
		require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid)

		// Inject policy only into the private parser, never into a route.
		g := workbenchGenerationWire{efforts: []string{"low", "medium", "high"}}
		output, history, err := workbenchMessagesWire(raw, public, &g)
		require.NoError(t, err)
		require.Equal(t, budget+1, output)
		require.False(t, history, "top-level thinking is not assistant replay")
		require.Equal(t, budget, g.control.budget)
		_, _, err = workbenchMessagesWire([]byte(wire(public, enabled(budget), budget)), public, &g)
		require.Error(t, err)
	}
	g := workbenchGenerationWire{efforts: []string{"medium"}}
	for _, bad := range []string{
		enabled(1023), enabled(1024), enabled(2049), enabled(4096), enabled(8192),
		`,"thinking":null`, `,"Thinking":{"type":"enabled","budget_tokens":2048}`,
		`,"thinking":{"type":"adaptive","budget_tokens":2048}`, `,"thinking":{"type":"enabled","budget_tokens":2e3}`,
		`,"thinking":{"type":"enabled","budget_tokens":"2048"}`, `,"thinking":{"type":"enabled","budget_tokens":2048.0}`,
		`,"thinking":{"type":"enabled","budget_tokens":2048,"budget_tokens":2048}`,
		`,"thinking":{"type":"enabled","budget_tokens":2048,"display":"summarized"}`,
		enabled(2048) + enabled(2048), enabled(2048) + `,"temperature":1`,
	} {
		_, _, err := workbenchMessagesWire([]byte(wire(public, bad, 8192)), public, &g)
		require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid, bad)
	}
	cap, ok := ZTAPIWorkbenchImageCapabilityForContext(c.Request.Context(), price, format)
	require.True(t, ok)
	image := bytes.Replace(workbenchVisionWire(format, workbenchVisionBlock(format, "image/webp", workbenchVisionWebP)),
		[]byte(workbenchVisionPublic), []byte(public), 1)
	image = bytes.Replace(image, []byte(`"max_tokens":64`), []byte(`"max_tokens":8192`+enabled(2048)), 1)
	_, err := ZTAPIWorkbenchAuthorizeImageWire(image, price, format, cap)
	require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid)
	synthetic := workbenchGenerationWire{efforts: []string{"medium"}}
	images, _, err := inspectWorkbenchImageWire(image, public, format, &synthetic)
	require.NoError(t, err)
	require.Equal(t, 1, images.count)
	require.False(t, images.messagesThinking)
	require.Equal(t, 2048, synthetic.control.budget)

	frozen, err := common.Marshal(price)
	require.NoError(t, err)
	// Simulate an adopted exact native hold from a future approving policy.
	session := &ztapiDurableBilling{row: &model.ZTAPIRequestSettlement{WorkbenchTaskID: "fixture",
		PublicModel: public, PriceSnapshotJSON: string(frozen), WorkbenchOutboundMax: 4096, WorkbenchOutputMax: 8192},
		workbenchNativeSonnet: true, workbenchExecution: e, workbenchGeneration: workbenchGenerationControl{budget: 2048}}
	info := &relaycommon.RelayInfo{RelayFormat: format, Billing: session, ZTAPIPublicationSnapshot: price,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 4, ChannelType: constant.ChannelTypeOpenAI, UpstreamModelName: source,
			ChannelBaseUrl: model.ZTAPIWorkbenchXcloudOrigin, ApiType: constant.APITypeAnthropic}}
	check := func(control string, max int) error {
		req := httptest.NewRequest(http.MethodPost, info.ChannelBaseUrl+model.ZTAPIWorkbenchMessagesPath, strings.NewReader(wire(source, control, max)))
		req.Header.Set("Content-Type", "application/json")
		return CheckZTAPIWorkbenchOutbound(info, req)
	}
	require.NoError(t, check(enabled(2048), 8192))
	require.Error(t, check("", 8192))
	require.Error(t, check(enabled(1024), 8192))
	require.Error(t, check(enabled(2048), 2048))
	session.workbenchGeneration = workbenchGenerationControl{}
	require.Error(t, check(enabled(2048), 8192))
	require.NoError(t, check("", 8192))

	// Verified channel 4 native Anthropic Messages routes admit adaptive V2 efforts (low/medium/high/max) and reject none (HTTP 400 upstream).
	for _, effort := range []string{"low", "medium", "high", "max"} {
		adaptive := fmt.Sprintf(`,"thinking":{"type":"adaptive"},"output_config":{"effort":%q}`, effort)
		out, err := ZTAPIWorkbenchPinnedMessagesWireOutput(c, []byte(wire(public, adaptive, 8192)), price)
		require.NoError(t, err, effort)
		require.Equal(t, 8192, out)

		// Outbound text check with adaptive control:
		session.workbenchGeneration = workbenchGenerationControl{mode: "adaptive", effort: effort}
		session.workbenchImage = nil
		require.NoError(t, check(adaptive, 8192), effort)
		require.Error(t, check("", 8192), effort)
		otherEffort := "low"
		if effort == "low" {
			otherEffort = "high"
		}
		require.Error(t, check(fmt.Sprintf(`,"thinking":{"type":"adaptive"},"output_config":{"effort":%q}`, otherEffort), 8192), effort)

		// Image authorization + outbound image check with adaptive control:
		adaptiveImg := bytes.Replace(workbenchVisionWire(format, workbenchVisionBlock(format, "image/webp", workbenchVisionWebP)),
			[]byte(workbenchVisionPublic), []byte(public), 1)
		adaptiveImg = bytes.Replace(adaptiveImg, []byte(`"max_tokens":64`), []byte(`"max_tokens":8192`+adaptive), 1)
		authImg, totals, err := authorizeWorkbenchImageWire(adaptiveImg, price, format, cap)
		require.NoError(t, err, effort)
		require.Equal(t, workbenchGenerationControl{mode: "adaptive", effort: effort}, authImg.generation)
		session.row.ReservedQuota = authImg.ReservedQuota
		session.row.WorkbenchOutboundMax = len(adaptiveImg)
		session.workbenchImage = &workbenchImageDispatch{
			authorized: authImg,
			parts:      totals.parts,
			upstream:   source,
			protocol:   format,
		}
		outImg := bytes.Replace(adaptiveImg, []byte(public), []byte(source), 1)
		imgReq := httptest.NewRequest(http.MethodPost, info.ChannelBaseUrl+model.ZTAPIWorkbenchMessagesPath, bytes.NewReader(outImg))
		imgReq.Header.Set("Content-Type", "application/json")
		require.NoError(t, CheckZTAPIWorkbenchOutbound(info, imgReq), effort)
		session.workbenchImage = nil
	}
	_, err = ZTAPIWorkbenchPinnedMessagesWireOutput(c, []byte(wire(public, `,"thinking":{"type":"disabled"}`, 8192)), price)
	require.ErrorIs(t, err, model.ErrZTAPISettlementInvalid)
}
