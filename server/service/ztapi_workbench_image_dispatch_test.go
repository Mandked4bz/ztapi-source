package service

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"testing/iotest"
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

func TestZTAPIWorkbenchImageHoldRequiresPreflightAndPreservesOutboundMedia(t *testing.T) {
	for _, format := range []types.RelayFormat{types.RelayFormatOpenAIResponses, types.RelayFormatClaude} {
		t.Run(string(format), func(t *testing.T) { testWorkbenchImageDispatch(t, format, false) })
	}
}

func TestZTAPIWorkbenchPlatformBridgedImageDispatch(t *testing.T) {
	for _, format := range []types.RelayFormat{types.RelayFormatOpenAIResponses, types.RelayFormatClaude} {
		t.Run(string(format), func(t *testing.T) { testWorkbenchImageDispatch(t, format, true) })
	}
}

func TestZTAPIWorkbenchImageSettlementRequiresReceiptWithinHold(t *testing.T) {
	verified := model.ZTAPIRequestAttempt{HTTPStatus: http.StatusOK, UpstreamRequestID: "req_fixture_123"}
	require.Empty(t, workbenchImagePendingReason(100, 100, verified, nil))
	require.Equal(t, "workbench_wallet_cap_exceeded", workbenchImagePendingReason(100, 101, verified, nil))
	require.Equal(t, "dispatch_evidence_missing", workbenchImagePendingReason(100, 10, verified, model.ErrZTAPISettlementInvalid))
	for _, missing := range []model.ZTAPIRequestAttempt{
		{HTTPStatus: http.StatusOK},
		{HTTPStatus: http.StatusBadRequest, UpstreamRequestID: "req_fixture_123"},
		{HTTPStatus: http.StatusOK, UpstreamRequestID: "not a receipt"},
	} {
		require.Equal(t, "dispatch_evidence_missing", workbenchImagePendingReason(100, 10, missing, nil))
	}
}

func testWorkbenchImageDispatch(t *testing.T, format types.RelayFormat, bridge bool) {
	t.Helper()
	const task, hold = "9f1039cf-53b8-442d-af65-550f68a156fe", "8194d472-e6be-4453-87b3-abfc60db22b1"
	snapshot, cap := workbenchVisionPolicy(t, format)
	path, channel, mode, protocol, upstream := "/v1/responses", 7, relayconstant.RelayModeResponses, "responses", "vision-upstream"
	if bridge && format == types.RelayFormatClaude {
		path, channel, mode, protocol, upstream = model.ZTAPIWorkbenchMessagesPath, 2,
			relayconstant.RelayModeChatCompletions, "messages", "claude-sonnet-5-5-hc"
		snapshot.PublicName, snapshot.SourceModel = model.ZTAPIWorkbenchNativeSonnetModel, model.ZTAPIWorkbenchNativeSonnetSource
	} else if bridge {
		channel, upstream = 2, "kimi-k2.5"
		snapshot.PublicName, snapshot.SourceModel = "zt-kimi-k2.5", upstream
	} else if format == types.RelayFormatClaude {
		path, channel, mode, protocol, upstream = model.ZTAPIWorkbenchMessagesPath, model.ZTAPIWorkbenchNativeSonnetChannel,
			relayconstant.RelayModeChatCompletions, "messages", model.ZTAPIWorkbenchNativeSonnetSource
		snapshot.PublicName, snapshot.SourceModel, snapshot.AllowedChannelIDs = model.ZTAPIWorkbenchNativeSonnetModel, upstream, []int{channel}
	}
	cap.PublicModel, cap.SourceModel = snapshot.PublicName, snapshot.SourceModel
	snapshot.AllowedChannelIDs = []int{channel}
	wire := func(blocks ...string) []byte {
		return bytes.Replace(m2ImageHistory(format, blocks...), []byte(workbenchVisionPublic), []byte(snapshot.PublicName), 1)
	}
	db, user, token := setupServiceTokenQuotaTest(t)
	require.NoError(t, db.Model(user).Updates(map[string]any{"quota": 100000, "role": common.RoleCommonUser}).Error)
	require.NoError(t, db.Model(token).Updates(map[string]any{"unlimited_quota": false, "remain_quota": 100000,
		"expired_time": time.Now().Add(10 * time.Minute).Unix(), "model_limits_enabled": true,
		"model_limits": snapshot.PublicName, "workbench_only": true}).Error)
	require.NoError(t, db.AutoMigrate(&model.ZTAPIRequestSettlement{}, &model.ZTAPIRequestAttempt{}, &model.ZTAPIWorkbenchTask{}))
	if format == types.RelayFormatClaude && !bridge {
		require.NoError(t, model.MigrateZTAPIXcloudSampleMargin(db))
		require.NoError(t, model.ObserveXcloudSamplePoll(db, model.ZTAPIWorkbenchNativeSonnetSource, channel, common.HashZTAPIKey("fixture-key"), time.Now()))
	}
	snapshot.PublicationID, snapshot.Version = 1, 1
	pin := model.ZTAPIWorkbenchExecution{Role: "project", SourceModel: snapshot.SourceModel, UpstreamModel: upstream,
		ClientProtocol: protocol, UpstreamProtocol: protocol, ImageInputs: model.ZTAPIWorkbenchInlineImageInputs,
		MaxInputTokensPerImage: cap.MaxInputTokensPerImage, ReceiptSHA256: strings.Repeat("a", 64), ImageReceiptSHA256: strings.Repeat("b", 64),
		PriceSourceID: snapshot.PriceSourceID, PriceSourceVersion: snapshot.PriceSourceVersion, PinnedChannelID: channel}
	wirePath, origin := path, "https://provider.invalid"
	if bridge {
		snapshot.AllowedChannelIDs = []int{7, channel}
		pin.UpstreamProtocol = "chat-completions"
		wirePath, origin = model.ZTAPIWorkbenchHubChatPath, model.ZTAPIWorkbenchOpusBetaOrigin
	}
	pngBytes := workbenchVisionPNGSize(t, 1<<20)
	png64 := base64.StdEncoding.EncodeToString(pngBytes)
	first, second := workbenchVisionBlock(format, "image/png", png64), workbenchVisionBlock(format, "image/webp", workbenchVisionWebP)
	raw := wire(first, second)
	if bridge {
		var jpg bytes.Buffer
		require.NoError(t, jpeg.Encode(&jpg, image.NewRGBA(image.Rect(0, 0, 2, 2)), nil))
		raw = wire(first, second, workbenchVisionBlock(format, "image/jpeg", base64.StdEncoding.EncodeToString(jpg.Bytes())))
	}
	// A small amount of original JSON whitespace leaves room for model mapping.
	raw = append(raw, []byte(strings.Repeat(" ", 32))...)
	auth, err := ZTAPIWorkbenchAuthorizeImageWire(raw, snapshot, format, cap)
	require.NoError(t, err)
	require.Greater(t, auth.OutboundBytes, ZTAPIWorkbenchMaxWire)
	price, err := common.Marshal(snapshot)
	require.NoError(t, err)
	_, err = model.BeginZTAPIWorkbenchBatch(task, 90000, []model.ZTAPIWorkbenchLeg{{Stage: "main",
		Native: &auth.ZTAPIWorkbenchNativeBounds, Settlement: model.ZTAPIRequestSettlement{
			OperationID: hold, RequestID: hold, UserID: user.Id, TokenID: token.Id, PublicModel: snapshot.PublicName,
			PriceSnapshotJSON: string(price), ReservedQuota: auth.ReservedQuota,
		}}})
	require.NoError(t, err)
	ctxFor := func(body []byte, pinned bool) (*gin.Context, *relaycommon.RelayInfo) {
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		ctx.Request = httptest.NewRequest("POST", path, bytes.NewReader(body))
		ctx.Request.Header.Set("Content-Type", "application/json")
		if pinned {
			ctx.Request = ctx.Request.WithContext(model.WithZTAPIWorkbenchExecution(ctx.Request.Context(), pin))
		}
		ctx.Set("id", user.Id)
		ctx.Set("token_id", token.Id)
		relaycommon.SetZTAPIPublicationSnapshot(ctx, snapshot)
		if format == types.RelayFormatClaude {
			BindZTAPIWorkbenchMessagesHold(ctx, task, hold)
		} else {
			BindZTAPIWorkbenchRelayHold(ctx, task, hold)
		}
		t.Cleanup(func() { common.CleanupBodyStorage(ctx) })
		return ctx, &relaycommon.RelayInfo{UserId: user.Id, TokenId: token.Id, OriginModelName: snapshot.PublicName,
			RelayFormat: format, RelayMode: mode, RequestURLPath: path, ZTAPIPublicationSnapshot: snapshot,
			ChannelMeta: &relaycommon.ChannelMeta{ChannelId: channel, ChannelType: constant.ChannelTypeOpenAI, ChannelBaseUrl: origin,
				ApiKey: "fixture-key", UpstreamModelName: pin.UpstreamModel}}
	}
	for name, body := range map[string][]byte{
		"different original bytes": bytes.TrimSpace(raw),
		"changed conversation":     bytes.Replace(raw, []byte("prior answer"), []byte("prior answer!"), 1),
		"remote URL":               wire(`{"type":"image","source":{"type":"url","url":"https://provider.invalid/image"}}`),
		"oversized body":           make([]byte, ZTAPIWorkbenchMaxImageWire+1),
	} {
		t.Run(name, func(t *testing.T) {
			ctx, _ := ctxFor(body, true)
			require.NotNil(t, PreflightZTAPIWorkbenchRelay(ctx, format))
		})
	}
	ctx, info := ctxFor(raw, false)
	require.Equal(t, http.StatusRequestEntityTooLarge, PreflightZTAPIWorkbenchRelay(ctx, format).StatusCode)
	ctx, _ = ctxFor([]byte("{"), false)
	require.Equal(t, http.StatusBadRequest, PreflightZTAPIWorkbenchRelay(ctx, format).StatusCode)
	ctx, _ = ctxFor(wire(second), false)
	require.Equal(t, http.StatusConflict, PreflightZTAPIWorkbenchRelay(ctx, format).StatusCode)
	ctx, info = ctxFor(raw, true)
	require.Equal(t, http.StatusConflict, PreConsumeBilling(ctx, 10, info).StatusCode, "adopt must not bypass preflight")
	require.Nil(t, PreflightZTAPIWorkbenchRelay(ctx, format))
	require.Nil(t, PreConsumeBilling(ctx, 10, info))
	require.ErrorIs(t, BeginZTAPIBillingAttempt(info, wirePath), model.ErrZTAPISettlementConflict)

	mapModel := func(body []byte) []byte {
		return bytes.Replace(body, []byte(snapshot.PublicName), []byte(pin.UpstreamModel), 1)
	}
	outbound := func(data []byte) error {
		req := httptest.NewRequest("POST", strings.TrimSuffix(origin, "/hub")+wirePath, bytes.NewReader(data))
		req.Header.Set("Content-Type", "application/json")
		return CheckZTAPIWorkbenchOutbound(info, req)
	}
	if bridge {
		var chat *dto.GeneralOpenAIRequest
		if format == types.RelayFormatClaude {
			var in dto.ClaudeRequest
			require.NoError(t, common.Unmarshal(mapModel(raw), &in))
			chat, err = ClaudeToOpenAIRequest(in, info)
		} else {
			var in dto.OpenAIResponsesRequest
			require.NoError(t, common.Unmarshal(mapModel(raw), &in))
			var converted *openaicompat.ResponsesChatConversion
			converted, err = openaicompat.ResponsesRequestToChatCompletionsRequest(&in)
			require.NoError(t, err)
			chat = converted.Request
		}
		require.NoError(t, err)
		chat.StreamOptions = &dto.StreamOptions{IncludeUsage: true}
		converted, err := common.Marshal(chat)
		require.NoError(t, err)
		require.NoError(t, outbound(converted))
		pngURL, webpURL := "data:image/png;base64,"+png64, "data:image/webp;base64,"+workbenchVisionWebP
		swapped := strings.NewReplacer(pngURL, webpURL, webpURL, pngURL).Replace(string(converted))
		changedPNG := bytes.Replace(pngBytes, []byte("Comment"), []byte("CommEnt"), 1)
		chunk := bytes.Index(changedPNG, []byte("tEXtCommEnt"))
		require.Greater(t, chunk, 0)
		crc := len(changedPNG) - 16 // Ancillary CRC followed by the twelve-byte IEND.
		binary.BigEndian.PutUint32(changedPNG[crc:], crc32.ChecksumIEEE(changedPNG[chunk:crc]))
		require.True(t, validWorkbenchRaster("image/png", changedPNG))
		require.Len(t, changedPNG, len(pngBytes))
		for name, data := range map[string][]byte{
			"changed bytes":                bytes.Replace(converted, []byte(workbenchVisionWebP), []byte(workbenchVisionAlphaWebP), 1),
			"same length different digest": bytes.Replace(converted, []byte(png64), []byte(base64.StdEncoding.EncodeToString(changedPNG)), 1),
			"remote image":                 bytes.Replace(converted, []byte("data:image/webp;base64,"+workbenchVisionWebP), []byte("https://media.invalid/image"), 1),
			"wrong MIME":                   bytes.Replace(converted, []byte("image/webp"), []byte("image/jpeg"), 1),
			"wrong role":                   bytes.Replace(converted, []byte(`"role":"user"`), []byte(`"role":"assistant"`), 1),
			"duplicate key":                bytes.Replace(converted, []byte(`"url":`), []byte(`"url":"https://media.invalid","url":`), 1),
			"reordered":                    []byte(swapped),
			"beyond quoted framing":        append(bytes.Clone(converted), bytes.Repeat([]byte(" "), 1024)...),
		} {
			t.Run(name, func(t *testing.T) {
				require.NotEqual(t, converted, data)
				require.Error(t, outbound(data))
				require.ErrorIs(t, BeginZTAPIBillingAttempt(info, wirePath), model.ErrZTAPISettlementConflict)
			})
		}
		info.ChannelId = 7 // Still published, but not the execution pin.
		require.ErrorIs(t, outbound(converted), model.ErrZTAPISettlementConflict)
		require.ErrorIs(t, BeginZTAPIBillingAttempt(info, wirePath), model.ErrZTAPISettlementConflict)
		info.ChannelId = channel
		require.NoError(t, outbound(converted))
		require.NoError(t, BeginZTAPIBillingAttempt(info, wirePath))
		return
	}
	out := func(body []byte) error { return outbound(mapModel(body)) }
	changedImage := workbenchVisionBlock(format, "image/webp", workbenchVisionAlphaWebP)
	invalidOut := map[string][]byte{
		"dropped":           wire(first),
		"changed":           wire(first, changedImage),
		"reordered":         wire(second, first),
		"over byte limit":   append(bytes.Clone(raw), []byte(strings.Repeat(" ", 1024))...),
		"over output limit": bytes.Replace(bytes.TrimSpace(raw), []byte(`tokens":64`), []byte(`tokens":65`), 1),
	}
	if format == types.RelayFormatOpenAIResponses {
		invalidOut["changed detail"] = bytes.Replace(raw, []byte(`"auto"`), []byte(`"high"`), 1)
	}
	for name, body := range invalidOut {
		t.Run(name, func(t *testing.T) {
			require.Error(t, out(body))
			require.ErrorIs(t, BeginZTAPIBillingAttempt(info, path), model.ErrZTAPISettlementConflict)
		})
	}
	var attempts int64
	require.NoError(t, db.Model(&model.ZTAPIRequestAttempt{}).Count(&attempts).Error)
	require.Zero(t, attempts)
	require.NoError(t, out(bytes.TrimSpace(raw)))
	require.Error(t, out(wire(second, first)))
	require.ErrorIs(t, BeginZTAPIBillingAttempt(info, path), model.ErrZTAPISettlementConflict)
	require.NoError(t, out(bytes.TrimSpace(raw)))
	require.NoError(t, BeginZTAPIBillingAttempt(info, path))
	require.Error(t, BeginZTAPIBillingAttempt(info, path))
	ctx, _ = ctxFor(raw, true)
	require.Equal(t, http.StatusConflict, PreflightZTAPIWorkbenchRelay(ctx, format).StatusCode)
}

func TestZTAPIWorkbenchRC39SSEReceiptSettlement(t *testing.T) {
	codexFixture, err := os.ReadFile("../testdata/qianxing_codex_responses_22373.sse")
	require.NoError(t, err)
	const codexResponseID = "resp_0e5c70e63f8d6d8a016b2203b1dcd887d297543d332818859d"
	const codexStatementID = "202612160317101944525968268d9d6AP8YPEtC"
	const created = "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_fixture\"}}\n\n"
	const completed = "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_fixture\",\"status\":\"completed\"}}\n\n"
	const start = "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"type\":\"message\",\"id\":\"msg_fixture\"}}\n\n"
	const stop = "event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
	const ping = "event: ping\n\n"
	const jsonPing = "event: ping\ndata: {\"type\":\"ping\"}\n\n"
	const comment = ": keepalive\n\n"
	const chunk = "data: {\"object\":\"chat.completion.chunk\",\"id\":\"chatcmpl-fixture\",\"choices\":[{\"finish_reason\":\"stop\"}]}\n\n"
	const usageChunk = "data: {\"object\":\"chat.completion.chunk\",\"id\":\"chatcmpl-fixture\",\"choices\":[],\"usage\":{\"prompt_tokens\":1,\"completion_tokens\":1,\"total_tokens\":2}}\n\n"
	const done = "data: [DONE]\n\n"
	for _, tc := range []struct{ name, path, wire, want string }{
		{"Responses stable", "/v1/responses", created + completed, "resp_fixture"},
		{"Responses authoritative header", "/v1/responses", created + completed, "header-fixture"},
		{"Responses Qianxing Codex without header", "/v1/responses", string(codexFixture), codexResponseID},
		{"Responses Qianxing Codex with Oneapi header", "/v1/responses", string(codexFixture), codexStatementID},
		{"Responses different terminal ID", "/v1/responses", created + strings.ReplaceAll(completed, "resp_fixture", "resp_other"), ""},
		{"Responses wrong namespace", "/v1/responses", strings.ReplaceAll(created+completed, "resp_fixture", "msg_fixture"), ""},
		{"Responses incomplete frame", "/v1/responses", created + strings.TrimSuffix(completed, "\n"), ""},
		{"Responses unfinished stream", "/v1/responses", created, ""},
		{"Responses duplicate key", "/v1/responses", strings.Replace(created, `"id":`, `"id":"resp_other","id":`, 1) + completed, ""},
		{"Responses forged event", "/v1/responses", strings.Replace(created, "event: response.created", "event: error", 1) + completed, ""},
		{"Messages stable", model.ZTAPIWorkbenchMessagesPath, start + stop, "msg_fixture"},
		{"Messages event-only ping", model.ZTAPIWorkbenchMessagesPath, ping + start + ping + stop, "msg_fixture"},
		{"Messages keepalives after stop", model.ZTAPIWorkbenchMessagesPath, start + stop + comment + ping + jsonPing, "msg_fixture"},
		{"Messages ping with conflicting ID", model.ZTAPIWorkbenchMessagesPath, start + stop + "event: ping\ndata: {\"type\":\"ping\",\"message_id\":\"msg_other\"}\n\n", ""},
		{"Messages ping with conflicting SSE ID", model.ZTAPIWorkbenchMessagesPath, start + stop + "event: ping\nid: msg_other\n\n", ""},
		{"Messages ping with conflicting payload", model.ZTAPIWorkbenchMessagesPath, start + "event: ping\ndata: {\"type\":\"message_stop\"}\n\n" + stop, ""},
		{"Messages delayed duplicate terminal", model.ZTAPIWorkbenchMessagesPath, start + stop + jsonPing + "event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n", ""},
		{"Messages mismatched ID", model.ZTAPIWorkbenchMessagesPath, start + strings.Replace(stop, `"type":"message_stop"`, `"type":"message_stop","message_id":"msg_other"`, 1), ""},
		{"Messages wrong namespace", model.ZTAPIWorkbenchMessagesPath, strings.ReplaceAll(start, "msg_fixture", "resp_fixture") + stop, ""},
		{"Chat stable", model.ZTAPIWorkbenchHubChatPath, chunk + usageChunk + done, "chatcmpl-fixture"},
		{"Chat same-price image usage", model.ZTAPIWorkbenchHubChatPath, chunk + usageChunk + done, "chatcmpl-fixture"},
		{"Chat same-price image usage without authorization", model.ZTAPIWorkbenchHubChatPath, chunk + usageChunk + done, "chatcmpl-fixture"},
		{"Chat same-price image usage with different rate", model.ZTAPIWorkbenchHubChatPath, chunk + usageChunk + done, "chatcmpl-fixture"},
		{"Chat same-price image usage with separate dimension", model.ZTAPIWorkbenchHubChatPath, chunk + usageChunk + done, "chatcmpl-fixture"},
		{"Chat same-price image usage with inconsistent totals", model.ZTAPIWorkbenchHubChatPath, chunk + usageChunk + done, "chatcmpl-fixture"},
		{"Chat mismatched usage ID", model.ZTAPIWorkbenchHubChatPath, chunk + strings.ReplaceAll(usageChunk, "chatcmpl-fixture", "chatcmpl-other") + done, ""},
		{"Chat only transport ID", model.ZTAPIWorkbenchHubChatPath, "id: chatcmpl-fixture\n" + strings.ReplaceAll(chunk, "chatcmpl-fixture", "") + done, ""},
		{"Chat invalid terminal", model.ZTAPIWorkbenchHubChatPath, chunk + usageChunk + "data: [DONE]extra\n\n", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			qianxing := strings.HasPrefix(tc.name, "Responses Qianxing Codex")
			withSupplierHeader := tc.want == "header-fixture" || tc.want == codexStatementID
			channel := 7
			if qianxing {
				channel = 13
			}
			samePriceImage := strings.HasPrefix(tc.name, "Chat same-price image usage")
			separatelyPriced := strings.HasSuffix(tc.name, "with separate dimension")
			wantPendingDimension := ""
			const task, hold = "9f1039cf-53b8-442d-af65-550f68a156fe", "8194d472-e6be-4453-87b3-abfc60db22b1"
			db, user, token := setupServiceTokenQuotaTest(t)
			logDB := model.LOG_DB
			model.LOG_DB = db
			t.Cleanup(func() { model.LOG_DB = logDB })
			require.NoError(t, db.AutoMigrate(&model.ZTAPIRequestSettlement{}, &model.ZTAPIRequestAttempt{}, &model.ZTAPIWorkbenchTask{},
				&model.ZTAPISettlementFinalizationIntent{}, &model.ZTAPISettlementLogOutbox{}, &model.ZTAPISettlementLogReceipt{},
				&model.ZTAPIAttemptBillingReview{}, &model.ZTAPISupplierRefundCharge{}, &model.Channel{}, &model.Log{}))
			require.NoError(t, model.MigrateZTAPIAttemptBilling(db))
			require.NoError(t, db.Create(&model.Channel{Id: channel, Type: constant.ChannelTypeOpenAI, Name: "offline-fixture"}).Error)
			snapshot, _ := workbenchVisionPolicy(t, types.RelayFormatOpenAIResponses)
			if qianxing {
				snapshot.AllowedChannelIDs = []int{channel}
			}
			snapshot.Version, snapshot.PublicationID = 1, 1
			if samePriceImage {
				common.QuotaPerUnit = 500000
				snapshot.ImageRatio = 1
				snapshot.SaleUSD["input_tokens"] = "0.5441"
				snapshot.BillingDimensions = append(snapshot.BillingDimensions, "cache_read")
				snapshot.SaleUSD["cache_read"] = "0.05441"
				switch {
				case strings.HasSuffix(tc.name, "with different rate"):
					snapshot.ImageRatio = 2
					wantPendingDimension = "image_input_tokens"
				case separatelyPriced:
					snapshot.BillingDimensions = append(snapshot.BillingDimensions, "image_input_tokens")
					snapshot.SaleUSD["image_input_tokens"] = "1"
				}
			}
			const reserves = 3841
			require.NoError(t, db.Model(user).Update("role", common.RoleCommonUser).Error)
			require.NoError(t, db.Model(user).Update("quota", 5000).Error)
			require.NoError(t, db.Model(token).Updates(map[string]any{"unlimited_quota": false,
				"model_limits_enabled": true, "model_limits": snapshot.PublicName, "workbench_only": true,
				"remain_quota": 5000, "expired_time": time.Now().Add(10 * time.Minute).Unix()}).Error)
			price, err := common.Marshal(snapshot)
			require.NoError(t, err)
			digest := common.HashZTAPIKey("fixture input")
			rows, err := model.BeginZTAPIWorkbenchBatch(task, reserves, []model.ZTAPIWorkbenchLeg{{Stage: "main",
				Native: &model.ZTAPIWorkbenchNativeBounds{BodySHA256: digest, OutboundBytes: 512, MaxOutput: 8},
				Settlement: model.ZTAPIRequestSettlement{OperationID: hold, RequestID: hold, UserID: user.Id,
					TokenID: token.Id, PublicModel: snapshot.PublicName, ReservedQuota: reserves, PriceSnapshotJSON: string(price)},
			}})
			require.NoError(t, err)
			row := &rows[0]
			s := &ztapiDurableBilling{row: row, workbenchImage: &workbenchImageDispatch{}}
			usage := &dto.Usage{UsageSemantic: "openai", UsageSource: "upstream_reported", PromptTokens: 3, CompletionTokens: 1, TotalTokens: 4}
			if samePriceImage {
				s.workbenchExecution = model.ZTAPIWorkbenchExecution{Role: "project", ClientProtocol: "responses", UpstreamProtocol: "chat-completions",
					SourceModel: "kimi-k2.5", UpstreamModel: "kimi-k2.5",
					ImageInputs: model.ZTAPIWorkbenchInlineImageInputs, MaxInputTokensPerImage: 8192, PinnedChannelID: 7,
					ReceiptSHA256: strings.Repeat("a", 64), ImageReceiptSHA256: strings.Repeat("b", 64)}
				s.workbenchImage.approvedPath = tc.path
				s.workbenchImage.authorized.ImageCount = 1
				s.workbenchImage.authorized.ImageInputTokens = 8192
				usage.PromptTokens, usage.CompletionTokens, usage.TotalTokens = 4255, 2, 4257
				usage.PromptTokensDetails.ImageTokens, usage.PromptTokensDetails.TextTokens = 4227, 28
				if strings.HasSuffix(tc.name, "without authorization") {
					s.workbenchImage.approvedPath = ""
					wantPendingDimension = "image_input_tokens"
				}
				if strings.HasSuffix(tc.name, "with inconsistent totals") {
					usage.PromptTokensDetails.ImageTokens = 4256
					wantPendingDimension = "input_tokens"
				}
			}
			info := &relaycommon.RelayInfo{Billing: s, IsStream: true, StreamStatus: relaycommon.NewStreamStatus(),
				OriginModelName: snapshot.PublicName, ZTAPIPublicationSnapshot: snapshot,
				UserId: user.Id, TokenId: token.Id, RequestId: row.RequestID}
			if samePriceImage && s.workbenchImage.approvedPath != "" {
				info.ChannelMeta = &relaycommon.ChannelMeta{ChannelId: 7, ApiKey: "test supplier", ChannelType: constant.ChannelTypeOpenAI}
				require.NoError(t, BeginZTAPIBillingAttempt(info, tc.path))
				require.Empty(t, s.workbenchImage.approvedPath, "one-shot authorization must be consumed")
				require.Equal(t, tc.path, s.workbenchImage.dispatchedPath)
				require.ErrorIs(t, BeginZTAPIBillingAttempt(info, tc.path), model.ErrZTAPISettlementConflict)
			} else {
				attempt, err := model.ClaimZTAPIWorkbenchPinnedAttempt(task, user.Id, token.Id, hold, channel, common.HashZTAPIKey("test supplier"),
					tc.path, snapshot.PublicName)
				require.NoError(t, err)
				s.attempt = attempt
			}
			info.StreamStatus.SetEndReason(relaycommon.StreamEndReasonDone, nil)
			resp := &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}},
				Body: io.NopCloser(iotest.OneByteReader(strings.NewReader(tc.wire)))}
			if tc.want == "header-fixture" {
				resp.Header.Set("X-Request-Id", tc.want)
			}
			if qianxing {
				resp.Request = httptest.NewRequest(http.MethodPost, "https://fast.qianxing.pro"+tc.path, nil)
				if withSupplierHeader {
					resp.Header.Set(common.RequestIdKey, tc.want)
				}
			}
			require.NoError(t, ObserveZTAPIBillingResponse(info, resp))
			if qianxing {
				require.Equal(t, withSupplierHeader, s.qianxingReceiptAttempts[s.attempt.Attempt])
				require.Equal(t, !withSupplierHeader, s.workbenchSSEReceipt != nil)
			}
			var forwarded bytes.Buffer
			// The relay can stop at the terminal data line, before reading the
			// blank line itself. The upstream observer must still see it.
			n := len(tc.wire)
			if tc.want != "" || strings.Contains(tc.name, "delayed duplicate terminal") {
				n--
			}
			if i := strings.Index(tc.wire, "event: message_stop\ndata:"); i >= 0 &&
				(tc.want != "" || strings.Contains(tc.name, "delayed duplicate terminal")) {
				n = i + len("event: message_stop\ndata: {\"type\":\"message_stop\"}\n")
			}
			_, err = io.CopyN(&forwarded, resp.Body, int64(n))
			require.NoError(t, err)
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest(http.MethodPost, "/", nil)
			require.True(t, postZTAPIDurableTextQuota(ctx, info, usage))
			var persisted model.ZTAPIRequestSettlement
			require.NoError(t, db.First(&persisted, row.ID).Error)
			if wantPendingDimension != "" {
				require.Equal(t, model.ZTAPISettlementPending, persisted.Status)
				require.Contains(t, persisted.MissingDimensionsJSON, `"`+wantPendingDimension+`"`)
				require.Zero(t, persisted.ChargedQuota)
				return
			} else if tc.want == "" {
				require.Equal(t, model.ZTAPISettlementPending, persisted.Status)
				require.JSONEq(t, `["dispatch_evidence_missing"]`, persisted.MissingDimensionsJSON)
				require.Zero(t, persisted.ChargedQuota)
			} else {
				require.Equal(t, model.ZTAPISettlementSettled, persisted.Status, "pending dimensions: %s", persisted.MissingDimensionsJSON)
				if separatelyPriced {
					require.Contains(t, persisted.ChargeDimensionsJSON, `"image_input_tokens"`)
					require.EqualValues(t, 2125, persisted.ChargedQuota)
				} else if samePriceImage {
					require.EqualValues(t, 1162, persisted.ChargedQuota)
					require.Contains(t, persisted.UsageJSON, `"image_tokens":4227`)
					require.NotContains(t, persisted.ChargeDimensionsJSON, `"image_input_tokens"`)
				} else {
					require.EqualValues(t, 10, persisted.ChargedQuota)
				}
				logs, err := model.GetLogByTokenId(token.Id)
				require.NoError(t, err)
				require.Len(t, logs, 1)
				if withSupplierHeader {
					require.Equal(t, tc.want, logs[0].UpstreamRequestId)
				} else {
					require.Empty(t, logs[0].UpstreamRequestId, "SSE-derived supplier IDs are internal evidence")
					require.NotContains(t, logs[0].Other, tc.want)
				}
			}
			_, err = io.Copy(&forwarded, resp.Body)
			require.NoError(t, err)
			require.Equal(t, tc.wire, forwarded.String())
			require.NoError(t, resp.Body.Close())
			var stored model.ZTAPIRequestAttempt
			require.NoError(t, db.First(&stored, s.attempt.ID).Error)
			require.Equal(t, tc.want, stored.UpstreamRequestID)
		})
	}
}

func TestZTAPIWorkbenchOpusImageConversionIsNotEvidenceOfBilling(t *testing.T) {
	snapshot, _ := workbenchVisionPolicy(t, types.RelayFormatClaude)
	snapshot.PublicName, snapshot.SourceModel = model.ZTAPIWorkbenchOpusBetaModel, model.ZTAPIWorkbenchOpusBetaSource
	png64 := base64.StdEncoding.EncodeToString(workbenchVisionPNG(t, 1, 1))
	block := workbenchVisionBlock(types.RelayFormatClaude, "image/png", png64)
	var claude dto.ClaudeRequest
	require.NoError(t, common.Unmarshal(workbenchVisionWire(types.RelayFormatClaude, block), &claude))
	claude.Model = model.ZTAPIWorkbenchOpusBetaMapping
	info := &relaycommon.RelayInfo{ZTAPIPublicationSnapshot: snapshot, OriginModelName: snapshot.PublicName,
		ChannelMeta: &relaycommon.ChannelMeta{ChannelType: constant.ChannelTypeOpenAI, UpstreamModelName: claude.Model}}
	chat, err := ClaudeToOpenAIRequest(claude, info)
	require.NoError(t, err)
	require.Len(t, chat.Messages, 1)
	require.Len(t, chat.Messages[0].ParseContent(), 1)
	image := chat.Messages[0].ParseContent()[0]
	require.Equal(t, "image_url", image.Type)
	require.Equal(t, "data:image/png;base64,"+png64, image.GetImageMedia().Url)

	usage := &dto.Usage{UsageSemantic: "openai", UsageSource: "upstream_reported", PromptTokens: 700, CompletionTokens: 10, TotalTokens: 710}
	require.False(t, relaycommon.ValidateZTAPIUsageDimensions(nil, info, usage).Pending)
	usage.PromptTokensDetails.ImageTokens = 600
	dimensions := relaycommon.ValidateZTAPIUsageDimensions(nil, info, usage)
	require.True(t, dimensions.Pending)
	require.Equal(t, []string{"image_input_tokens"}, dimensions.MissingDimensions)
}
