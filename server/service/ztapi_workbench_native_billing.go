package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/service/openaicompat"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"gorm.io/gorm"
)

const workbenchRelayHoldKey = "ztapi_workbench_native_hold"
const workbenchPilotPolicyKey = "ztapi_workbench_native_pilot_policy"
const workbenchOpusBetaKey = "ztapi_workbench_native_opus_beta"
const workbenchImagePreflightKey = "ztapi_workbench_image_preflight"

func BindZTAPIWorkbenchOpusBeta(c *gin.Context) {
	c.Set(workbenchOpusBetaKey, true)
}

func IsZTAPIWorkbenchOpusBeta(c *gin.Context) bool {
	return c.GetBool(workbenchOpusBetaKey)
}

func BindZTAPIWorkbenchPilotPolicy(c *gin.Context, policy model.ZTAPIWorkbenchPilotPolicy) {
	c.Set(workbenchPilotPolicyKey, policy)
}

func ZTAPIWorkbenchPilotPolicies(c *gin.Context) []model.ZTAPIWorkbenchPilotPolicy {
	if value, ok := c.Get(workbenchPilotPolicyKey); ok {
		if p, ok := value.(model.ZTAPIWorkbenchPilotPolicy); ok {
			return []model.ZTAPIWorkbenchPilotPolicy{p}
		}
	}
	return nil
}

var workbenchRelayUUID = regexp.MustCompile(`^[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}$`)

type workbenchRelayHold struct {
	task, hold string
	messages   bool
}

type workbenchImageDispatch struct {
	bound          workbenchRelayHold
	authorized     ZTAPIWorkbenchImageAuthorization
	parts          [ZTAPIWorkbenchMaxImageCount]workbenchImagePart
	upstream       string
	protocol       types.RelayFormat
	approvedPath   string
	dispatchedPath string
}

// BindZTAPIWorkbenchRelayHold is an explicit opt-in by an authenticated route.
// Ordinary relay requests cannot opt in by supplying client headers alone.
func BindZTAPIWorkbenchRelayHold(c *gin.Context, task, hold string) {
	c.Set(workbenchRelayHoldKey, workbenchRelayHold{task: task, hold: hold})
}

func BindZTAPIWorkbenchMessagesHold(c *gin.Context, task, hold string) {
	c.Set(workbenchRelayHoldKey, workbenchRelayHold{task: task, hold: hold, messages: true})
}

func IsZTAPIWorkbenchRelay(c *gin.Context) bool {
	if c == nil {
		return false
	}
	_, ok := c.Get(workbenchRelayHoldKey)
	return ok
}

func IsZTAPIWorkbenchMessagesRelay(c *gin.Context) bool {
	if c == nil {
		return false
	}
	v, _ := c.Get(workbenchRelayHoldKey)
	hold, ok := v.(workbenchRelayHold)
	return ok && hold.messages
}

func workbenchRelayError(status int) *types.NewAPIError {
	return types.NewErrorWithStatusCode(errors.New("workbench reservation unavailable"), types.ErrorCodeInvalidRequest, status, types.ErrOptionWithSkipRetry())
}

func workbenchPinnedDeepSeek(c *gin.Context, price *relaycommon.ZTAPIPublicationSnapshot) bool {
	if c == nil || c.Request == nil {
		return false
	}
	execution, ok := model.ZTAPIWorkbenchExecutionFromContext(c.Request.Context())
	policies := ZTAPIWorkbenchPilotPolicies(c)
	return ok && !IsZTAPIWorkbenchOpusBeta(c) &&
		(len(policies) == 0 || policies[0].Native && !policies[0].MeteringSample) &&
		execution.UsesNativeDeepSeekResponses() && price != nil && strings.HasPrefix(price.PublicName, "zt-deepseek-") &&
		price.SourceModel == execution.SourceModel && price.PriceSourceID > 0 && price.PriceSourceID == execution.PriceSourceID &&
		price.PriceSourceVersion > 0 && price.PriceSourceVersion == execution.PriceSourceVersion &&
		execution.MatchesAllowedChannels(price.AllowedChannelIDs)
}

// ZTAPIWorkbenchPinnedResponsesWireOutput is for the authenticated Workbench
// routes. The public model alias alone is not permission to replay reasoning.
func ZTAPIWorkbenchPinnedResponsesWireOutput(c *gin.Context, data []byte, price *relaycommon.ZTAPIPublicationSnapshot) (int, error) {
	if price == nil {
		return 0, model.ErrZTAPISettlementInvalid
	}
	generation := workbenchGenerationForContext(c, price, types.RelayFormatOpenAIResponses)
	output, _, err := workbenchResponsesWire(data, price.PublicName, workbenchPinnedDeepSeek(c, price), &generation)
	return output, err
}

// ZTAPIWorkbenchMessagesThinkingAllowed is stricter than a Messages client
// endpoint: an approved native upstream Messages route is required.
func ZTAPIWorkbenchMessagesThinkingAllowed(c *gin.Context, price *relaycommon.ZTAPIPublicationSnapshot) bool {
	if c == nil || c.Request == nil || price == nil || IsZTAPIWorkbenchOpusBeta(c) {
		return false
	}
	native := ZTAPIWorkbenchNativeClaudeMessages(c.Request.Context(), price)
	policies := ZTAPIWorkbenchPilotPolicies(c)
	if len(policies) == 0 {
		return native
	}
	pilot := policies[0]
	return pilot.BatchID != "" && pilot.PublicModel == price.PublicName &&
		slices.Contains(price.AllowedChannelIDs, pilot.ChannelID) && pilot.ExpectedUpstreamPath() == model.ZTAPIWorkbenchMessagesPath &&
		pilot.ExpectedWirePath() == model.ZTAPIWorkbenchMessagesPath &&
		(!pilot.Native || native && pilot.ChannelID == model.ZTAPIWorkbenchNativeSonnetChannel)
}

func ZTAPIWorkbenchPinnedMessagesWireOutput(c *gin.Context, data []byte, price *relaycommon.ZTAPIPublicationSnapshot) (int, error) {
	if price == nil {
		return 0, model.ErrZTAPISettlementInvalid
	}
	generation := workbenchGenerationForContext(c, price, types.RelayFormatClaude)
	return workbenchPinnedMessagesWireOutput(c, data, price, &generation)
}

func workbenchPinnedMessagesWireOutput(c *gin.Context, data []byte, price *relaycommon.ZTAPIPublicationSnapshot, generation *workbenchGenerationWire) (int, error) {
	output, thinking, err := workbenchMessagesWire(data, price.PublicName, generation)
	if err == nil && thinking && !ZTAPIWorkbenchMessagesThinkingAllowed(c, price) {
		return 0, model.ErrZTAPISettlementInvalid
	}
	return output, err
}

// PreflightZTAPIWorkbenchRelay runs after the hold is bound but before Relay
// parses token/media metadata. It does not claim or debit a hold.
func PreflightZTAPIWorkbenchRelay(c *gin.Context, format types.RelayFormat) *types.NewAPIError {
	if c == nil || c.Request == nil {
		return workbenchRelayError(http.StatusBadRequest)
	}
	c.Set(workbenchImagePreflightKey, nil)
	value, _ := c.Get(workbenchRelayHoldKey)
	bound, ok := value.(workbenchRelayHold)
	if !ok || !workbenchRelayUUID.MatchString(bound.task) || !workbenchRelayUUID.MatchString(bound.hold) ||
		(bound.messages && format != types.RelayFormatClaude) || (!bound.messages && format != types.RelayFormatOpenAIResponses) {
		return workbenchRelayError(http.StatusBadRequest)
	}
	price := relaycommon.GetZTAPIPublicationSnapshot(c)
	if price == nil || price.PublicName == "" {
		return workbenchRelayError(http.StatusConflict)
	}
	if err := model.CheckZTAPIClientTrial(c.GetInt("id"), !bound.messages, price.PublicName, false); err != nil {
		if model.IsZTAPIClientTrialDenied(err) {
			return types.NewErrorWithStatusCode(err, types.ErrorCodeAccessDenied, http.StatusForbidden, types.ErrOptionWithSkipRetry())
		}
		return workbenchRelayError(http.StatusServiceUnavailable)
	}
	capability, imageEnabled := ZTAPIWorkbenchImageCapabilityForContext(c.Request.Context(), price, format)
	textOnly := common.ZTAPIRC70TextOnlyPublic(price.PublicName)
	limit := int64(ZTAPIWorkbenchMaxWire)
	if imageEnabled || textOnly {
		limit = ZTAPIWorkbenchMaxImageWire
	}
	if capability.rc39VisionWireLimit > 0 {
		limit = int64(capability.rc39VisionWireLimit)
	}
	if c.Request.ContentLength > limit {
		return workbenchRelayError(http.StatusRequestEntityTooLarge)
	}
	if c.Request.Body == nil {
		return workbenchRelayError(http.StatusBadRequest)
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		if common.IsRequestBodyTooLargeError(err) {
			return workbenchRelayError(http.StatusRequestEntityTooLarge)
		}
		return workbenchRelayError(http.StatusBadRequest)
	}
	if storage.Size() > limit {
		return workbenchRelayError(http.StatusRequestEntityTooLarge)
	}
	body, err := storage.Bytes()
	if err != nil {
		return workbenchRelayError(http.StatusBadRequest)
	}
	if textOnly && common.ZTAPIRC70WireHasImage(body) {
		if _, err := model.ReleaseZTAPIWorkbenchRejectedImage(bound.hold, bound.task, c.GetInt("id"), c.GetInt("token_id"), price.PublicName, common.HashZTAPIKey(string(body))); err != nil {
			if errors.Is(err, model.ErrZTAPISettlementConflict) || errors.Is(err, model.ErrZTAPISettlementInvalid) {
				return workbenchRelayError(http.StatusConflict)
			}
			return workbenchRelayError(http.StatusServiceUnavailable)
		}
		c.Header("X-ZTAPI-Budget-Hold", bound.hold)
		c.Header("X-ZTAPI-Workbench-Settlement", model.ZTAPISettlementReleased)
		c.Header("X-ZTAPI-Workbench-Dispatched", "false")
		c.Header("X-ZTAPI-Workbench-Error", "image-input-unsupported")
		return workbenchRelayError(http.StatusBadRequest)
	}
	if textOnly && !imageEnabled && len(body) > ZTAPIWorkbenchMaxWire {
		return workbenchRelayError(http.StatusRequestEntityTooLarge)
	}
	marked := false
	if bound.messages {
		var allowed bool
		marked, allowed = workbenchCacheWire(c, price, body)
		if !allowed {
			c.Header("X-ZTAPI-Workbench-Dispatched", "false")
			return workbenchRelayError(http.StatusForbidden)
		}
	}
	generation := workbenchGenerationForContext(c, price, format)
	var output int
	var validationErr error
	if bound.messages {
		output, validationErr = workbenchPinnedMessagesWireOutput(c, body, price, &generation)
	} else {
		output, _, validationErr = workbenchResponsesWire(body, price.PublicName, workbenchPinnedDeepSeek(c, price), &generation)
	}
	if validationErr == nil {
		if marked || generation.control != (workbenchGenerationControl{}) {
			row, err := workbenchPreflightHold(c, bound, price, body)
			if err != nil {
				return err
			}
			if marked && row.WorkbenchStage != "main" {
				return workbenchRelayError(http.StatusConflict)
			}
			if len(body) > row.WorkbenchOutboundMax || output > row.WorkbenchOutputMax || bound.messages && output != row.WorkbenchOutputMax {
				return workbenchRelayError(http.StatusConflict)
			}
		}
		return nil
	}
	if !json.Valid(body) {
		return workbenchRelayError(http.StatusBadRequest)
	}
	policies := ZTAPIWorkbenchPilotPolicies(c)
	execution, _ := model.ZTAPIWorkbenchExecutionFromContext(c.Request.Context())
	if !imageEnabled || IsZTAPIWorkbenchOpusBeta(c) || len(policies) != 0 && !policies[0].Native ||
		execution.IsRC39VisionMetering() && (len(policies) != 1 || !execution.MatchesRC39VisionMetering(policies[0])) ||
		execution.ImageProbeBodySHA256 != "" && (len(policies) != 1 || policies[0].ProbeBodySHA256 != execution.ImageProbeBodySHA256 ||
			common.HashZTAPIKey(string(body)) != execution.ImageProbeBodySHA256) {
		return workbenchRelayError(http.StatusConflict)
	}
	row, holdErr := workbenchPreflightHold(c, bound, price, body)
	if holdErr != nil {
		return holdErr
	}
	if (row.WorkbenchStage != "main" && (marked || row.WorkbenchStage != "child")) || row.WorkbenchOutboundMax != len(body) {
		return workbenchRelayError(http.StatusConflict)
	}
	auth, images, err := authorizeWorkbenchImageWire(body, price, format, capability)
	if err != nil || auth.MaxOutput != row.WorkbenchOutputMax ||
		auth.HasMessagesThinking && !ZTAPIWorkbenchMessagesThinkingAllowed(c, price) {
		return workbenchRelayError(http.StatusBadRequest)
	}
	// A blue-side hold can predate the new serialization allowance. It can
	// still be adopted, but the final outbound quote must fit the frozen hold.
	if auth.entryQuota > row.ReservedQuota {
		return workbenchRelayError(http.StatusPaymentRequired)
	}
	if execution.ImageProbeBodySHA256 != "" && (auth.ImageCount != 1 || !execution.IsRC39VisionHD() && auth.ImageDecodedBytes > 4096) {
		return workbenchRelayError(http.StatusBadRequest)
	}
	c.Set(workbenchImagePreflightKey, &workbenchImageDispatch{bound: bound, authorized: auth, parts: images.parts,
		upstream: execution.UpstreamModel, protocol: format})
	return nil
}

func workbenchPreflightHold(c *gin.Context, bound workbenchRelayHold, price *relaycommon.ZTAPIPublicationSnapshot, body []byte) (*model.ZTAPIRequestSettlement, *types.NewAPIError) {
	if c.GetInt("id") < 1 || c.GetInt("token_id") < 1 {
		return nil, workbenchRelayError(http.StatusConflict)
	}
	if model.DB == nil {
		return nil, workbenchRelayError(http.StatusServiceUnavailable)
	}
	var row model.ZTAPIRequestSettlement
	err := model.DB.Where("operation_id = ? AND workbench_task_id = ? AND user_id = ? AND token_id = ? AND public_model = ?",
		bound.hold, bound.task, c.GetInt("id"), c.GetInt("token_id"), price.PublicName).Take(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, workbenchRelayError(http.StatusConflict)
		}
		return nil, workbenchRelayError(http.StatusServiceUnavailable)
	}
	frozen, err := common.Marshal(price)
	if err != nil || string(frozen) != row.PriceSnapshotJSON || row.Status != model.ZTAPISettlementReserved || row.Dispatched ||
		row.TokenUnlimited || row.TokenReservedQuota != row.ReservedQuota || row.WorkbenchBodySHA256 != common.HashZTAPIKey(string(body)) {
		return nil, workbenchRelayError(http.StatusConflict)
	}
	return &row, nil
}

func adoptZTAPIWorkbenchHold(c *gin.Context, amount int, info *relaycommon.RelayInfo) *types.NewAPIError {
	value, _ := c.Get(workbenchRelayHoldKey)
	bound, ok := value.(workbenchRelayHold)
	if !ok || !workbenchRelayUUID.MatchString(bound.task) || !workbenchRelayUUID.MatchString(bound.hold) || info == nil ||
		info.UserId < 1 || info.TokenId < 1 || info.TokenUnlimited || info.Billing != nil || amount < 0 || info.IsChannelTest ||
		info.UserSetting.BillingPreference == "subscription_only" {
		return workbenchRelayError(http.StatusBadRequest)
	}
	policy, _ := c.Get(workbenchPilotPolicyKey)
	pilot, _ := policy.(model.ZTAPIWorkbenchPilotPolicy)
	execCtx, _ := model.ZTAPIWorkbenchExecutionFromContext(c.Request.Context())
	opusBeta := IsZTAPIWorkbenchOpusBeta(c)
	nativeSonnet := bound.messages && !opusBeta && (pilot.BatchID == "" || pilot.Native) &&
		ZTAPIWorkbenchNativeClaudeMessages(c.Request.Context(), info.ZTAPIPublicationSnapshot)
	rc39Vision := execCtx.MatchesRC39VisionMetering(pilot)
	bridgedClaude := bound.messages && !opusBeta && !nativeSonnet && (pilot.BatchID == "" || rc39Vision) &&
		ZTAPIWorkbenchBridgedClaudeMessages(c.Request.Context(), info.ZTAPIPublicationSnapshot)
	if bound.messages {
		valid := nativeSonnet || bridgedClaude || pilot.BatchID != "" && pilot.UserID == info.UserId && pilot.PublicModel != "" && pilot.PublicModel == info.OriginModelName
		if opusBeta {
			valid = pilot.BatchID == "" && info.OriginModelName == model.ZTAPIWorkbenchOpusBetaModel
		}
		if info.RelayFormat != types.RelayFormatClaude || info.RequestURLPath != "/v1/messages" ||
			!valid {
			return workbenchRelayError(http.StatusBadRequest)
		}
	} else if info.RelayMode != relayconstant.RelayModeResponses || pilot.PublicModel != "" && !pilot.Native || opusBeta {
		return workbenchRelayError(http.StatusBadRequest)
	}
	price := info.ZTAPIPublicationSnapshot
	if price == nil || price.Modality != model.ZTAPIModalityText || price.PublicationID <= 0 || price.Version == 0 ||
		price.PublicName != info.OriginModelName || price.SourceModel == "" || len(price.AllowedChannelIDs) == 0 {
		return workbenchRelayError(http.StatusConflict)
	}
	var row model.ZTAPIRequestSettlement
	if model.DB == nil {
		return workbenchRelayError(http.StatusServiceUnavailable)
	}
	err := model.DB.Where("operation_id = ? AND workbench_task_id = ? AND user_id = ? AND token_id = ? AND public_model = ?", bound.hold, bound.task, info.UserId, info.TokenId, price.PublicName).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return workbenchRelayError(http.StatusConflict)
	}
	if err != nil {
		return workbenchRelayError(http.StatusServiceUnavailable)
	}
	preflight, _ := c.Get(workbenchImagePreflightKey)
	image, _ := preflight.(*workbenchImageDispatch)
	if (pilot.RC39VisionMetering || execCtx.IsRC39VisionMetering()) && (!rc39Vision || image == nil || !pilot.ValidAt(time.Now())) {
		return workbenchRelayError(http.StatusConflict)
	}
	limit := ZTAPIWorkbenchMaxWire
	if image != nil {
		if bound.messages && !nativeSonnet && !bridgedClaude || image.bound != bound || opusBeta || pilot.BatchID != "" && !pilot.Native || info.RelayFormat != image.protocol ||
			(row.WorkbenchStage != "main" && row.WorkbenchStage != "child") || image.authorized.BodySHA256 != row.WorkbenchBodySHA256 ||
			image.authorized.OutboundBytes != row.WorkbenchOutboundMax || image.authorized.MaxOutput != row.WorkbenchOutputMax ||
			image.authorized.entryQuota > row.ReservedQuota {
			return workbenchRelayError(http.StatusConflict)
		}
		limit = ZTAPIWorkbenchMaxImageWire
	}
	if row.OperationID != bound.hold || row.WorkbenchTaskID != bound.task || row.Status != model.ZTAPISettlementReserved || row.Dispatched || row.TokenUnlimited ||
		row.TokenReservedQuota != row.ReservedQuota || row.WorkbenchOutboundMax < 1 || row.WorkbenchOutboundMax > limit ||
		row.WorkbenchOutputMax < 1 || row.WorkbenchOutputMax > model.ZTAPIWorkbenchMaxOutput {
		return workbenchRelayError(http.StatusConflict)
	}
	if int64(amount) > row.ReservedQuota {
		return workbenchRelayError(http.StatusPaymentRequired)
	}
	frozen, err := common.Marshal(price)
	if err != nil || string(frozen) != row.PriceSnapshotJSON {
		return workbenchRelayError(http.StatusConflict)
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil || storage.Size() > int64(limit) {
		return workbenchRelayError(http.StatusBadRequest)
	}
	body, err := storage.Bytes()
	if err != nil {
		return workbenchRelayError(http.StatusConflict)
	}
	digest := common.HashZTAPIKey(string(body))
	format := types.RelayFormat(types.RelayFormatOpenAIResponses)
	if bound.messages {
		format = types.RelayFormatClaude
	}
	generation := workbenchGenerationForContext(c, price, format)
	nativeDeepSeek := !bound.messages && image == nil && workbenchPinnedDeepSeek(c, price)
	var deepSeekInput json.RawMessage
	thinking := image != nil && image.authorized.HasMessagesThinking
	if bound.messages && image == nil {
		output, hasThinking, parseErr := workbenchMessagesWire(body, price.PublicName, &generation)
		if parseErr != nil || output != row.WorkbenchOutputMax || row.WorkbenchBodySHA256 == "" ||
			(row.WorkbenchStage != "main" && row.WorkbenchStage != "child") {
			return workbenchRelayError(http.StatusConflict)
		}
		thinking = hasThinking
	} else if image == nil {
		output, input, parseErr := workbenchResponsesWire(body, price.PublicName, nativeDeepSeek, &generation)
		if parseErr != nil || output > row.WorkbenchOutputMax {
			return workbenchRelayError(http.StatusConflict)
		}
		if len(input) != 0 && (row.WorkbenchBodySHA256 == "" || row.WorkbenchStage != "main" && row.WorkbenchStage != "child") {
			return workbenchRelayError(http.StatusConflict)
		}
		deepSeekInput = input
		if row.WorkbenchBodySHA256 == "" && row.WorkbenchStage == "continuation" {
			if generation.control != (workbenchGenerationControl{}) {
				return workbenchRelayError(http.StatusConflict)
			}
			if err := model.BindZTAPIWorkbenchContinuation(bound.task, bound.hold, info.UserId, info.TokenId, digest, string(frozen), int64(len(body))); err != nil {
				return workbenchRelayError(http.StatusConflict)
			}
			row.WorkbenchBodySHA256 = digest
		}
	} else {
		control := image.authorized.generation
		allowedEfforts := generation.efforts
		if control.mode != "" {
			allowedEfforts = generation.adaptiveEfforts
		}
		if control.effort != "" && !slices.Contains(allowedEfforts, control.effort) ||
			control.budget != 0 && !generation.allowsBudget(control.budget) {
			return workbenchRelayError(http.StatusConflict)
		}
		generation.control = control
	}
	if digest != row.WorkbenchBodySHA256 || thinking && !ZTAPIWorkbenchMessagesThinkingAllowed(c, price) {
		return workbenchRelayError(http.StatusConflict)
	}
	messagesReplay, err := workbenchMessagesReplayDigest(body, thinking)
	if err != nil {
		return workbenchRelayError(http.StatusConflict)
	}
	info.RequestId = row.RequestID
	info.FinalPreConsumedQuota = int(row.ReservedQuota)
	info.BillingSource = BillingSourceWallet
	// Generic relay normalization must not raise an adopted wire-v1 cap.
	info.ZTAPIWorkbenchBoundOutput = generation.control != (workbenchGenerationControl{})
	info.Billing = &ztapiDurableBilling{row: &row, info: info, pilot: pilot, opusBeta: opusBeta,
		workbenchNativeSonnet: nativeSonnet, workbenchBridgedClaude: bridgedClaude,
		workbenchNativeDeepSeek: nativeDeepSeek, workbenchExecution: execCtx,
		workbenchDeepSeekInput: deepSeekInput, workbenchMessagesReplay: messagesReplay, workbenchImage: image,
		workbenchGeneration: generation.control}
	return nil
}

// PreserveZTAPIWorkbenchDeepSeekInput restores only the hash-bound input. The
// Responses DTO's JSON encoding can compact it and escape literal characters.
func PreserveZTAPIWorkbenchDeepSeekInput(info *relaycommon.RelayInfo, data []byte) ([]byte, error) {
	s, ok := info.Billing.(*ztapiDurableBilling)
	if !ok || len(s.workbenchDeepSeekInput) == 0 {
		return data, nil
	}
	encoded, err := common.Marshal(s.workbenchDeepSeekInput)
	if err != nil || gjson.GetBytes(data, "input").Raw != string(encoded) {
		return nil, model.ErrZTAPISettlementConflict
	}
	return sjson.SetRawBytes(data, "input", s.workbenchDeepSeekInput)
}

// CheckZTAPIWorkbenchOutbound runs against the final, rewritten HTTP request
// before an attempt is recorded. Only preflighted requests can send images.
func CheckZTAPIWorkbenchOutbound(info *relaycommon.RelayInfo, req *http.Request) error {
	if info == nil {
		return model.ErrZTAPISettlementInvalid
	}
	s, ok := info.Billing.(*ztapiDurableBilling)
	if !ok || s == nil || s.row == nil || s.row.WorkbenchTaskID == "" {
		return model.ErrZTAPISettlementInvalid
	}
	image := s.workbenchImage
	if image != nil {
		s.mu.Lock()
		defer s.mu.Unlock()
		image.approvedPath = ""
	}
	if req == nil || req.URL == nil || info.ChannelMeta == nil || info.ZTAPIPublicationSnapshot == nil ||
		req.Method != http.MethodPost || req.URL.RawPath != "" || req.URL.RawQuery != "" || req.URL.ForceQuery || req.URL.Fragment != "" || req.Body == nil ||
		!strings.HasPrefix(req.Header.Get("Content-Type"), "application/json") {
		return fmt.Errorf("workbench outbound route or content type rejected: %w", model.ErrZTAPISettlementInvalid)
	}
	snapshot := info.ZTAPIPublicationSnapshot
	hasGeneration := s.workbenchGeneration != (workbenchGenerationControl{})
	if image != nil || hasGeneration {
		frozen, err := common.Marshal(snapshot)
		if err != nil || string(frozen) != s.row.PriceSnapshotJSON ||
			!workbenchExecutionMatchesSnapshot(s.workbenchExecution, snapshot) {
			return model.ErrZTAPISettlementConflict
		}
	}
	source := snapshot.SourceModel
	upstream := info.UpstreamModelName
	rc39Vision := s.workbenchExecution.MatchesRC39VisionMetering(s.pilot)
	if s.pilot.RC39VisionMetering || s.workbenchExecution.IsRC39VisionMetering() {
		if !rc39Vision || image == nil || !s.pilot.ValidAt(time.Now()) || req.URL.User != nil ||
			s.row.WorkbenchBodySHA256 != s.pilot.ProbeBodySHA256 || s.row.PublicModel != s.pilot.PublicModel ||
			s.row.UserID != s.pilot.UserID || info.ChannelId != s.pilot.ChannelID ||
			source != s.pilot.SourceModel || upstream != s.pilot.UpstreamModel ||
			strings.TrimSuffix(info.ChannelBaseUrl, "/") != s.pilot.UpstreamOrigin || req.URL.Path != s.pilot.ExpectedWirePath() ||
			common.HashZTAPIKey(info.ApiKey) != s.pilot.CredentialSHA256 {
			return model.ErrZTAPISettlementConflict
		}
	}
	if channel := s.workbenchExecution.PinnedChannelID; channel > 0 &&
		(info.ChannelId != channel || !slices.Contains(info.ZTAPIPublicationSnapshot.AllowedChannelIDs, channel)) {
		return model.ErrZTAPISettlementConflict
	}
	if upstream == "" {
		return model.ErrZTAPISettlementInvalid
	}
	chatMode := openaicompat.ShouldResponsesUseChatCompletions(upstream)
	path := "/v1/responses"
	messages := s.pilot.PublicModel != "" && !s.pilot.Native || s.opusBeta || s.workbenchNativeSonnet || s.workbenchBridgedClaude
	geminiMessages := messages && s.workbenchBridgedClaude && s.pilot.BatchID == "" && relaycommon.QianxingGeminiRoute(info) && s.workbenchExecution.UsesBridgedClaudeMessages() && workbenchExecutionMatchesSnapshot(s.workbenchExecution, snapshot)
	approvedResponsesBridge := !messages && s.pilot.BatchID == "" && snapshot.PublicName == s.row.PublicModel &&
		ZTAPIWorkbenchApprovedResponsesChatRoute(info, s.workbenchExecution)
	if messages {
		publicModel, expectedModel, wirePath := s.pilot.PublicModel, s.pilot.UpstreamModel, s.pilot.ExpectedWirePath()
		path = s.pilot.ExpectedUpstreamPath()
		if s.opusBeta {
			publicModel, expectedModel = model.ZTAPIWorkbenchOpusBetaModel, model.ZTAPIWorkbenchOpusBetaMapping
			path, wirePath = model.ZTAPIWorkbenchChatPath, model.ZTAPIWorkbenchHubChatPath
			if source != model.ZTAPIWorkbenchOpusBetaSource || info.ChannelId != model.ZTAPIWorkbenchOpusBetaChannel ||
				strings.TrimSuffix(info.ChannelBaseUrl, "/") != model.ZTAPIWorkbenchOpusBetaOrigin || s.pilot.BatchID != "" {
				return model.ErrZTAPISettlementConflict
			}
		}
		if s.workbenchBridgedClaude {
			publicModel, expectedModel = s.row.PublicModel, s.workbenchExecution.UpstreamModel
			path = model.ZTAPIWorkbenchChatPath
			wirePath = model.ZTAPIWorkbenchChatPath
			if strings.HasSuffix(strings.TrimSuffix(info.ChannelBaseUrl, "/"), "/hub") {
				wirePath = model.ZTAPIWorkbenchHubChatPath
			}
			if source != s.workbenchExecution.SourceModel || s.pilot.BatchID != "" && !rc39Vision {
				return model.ErrZTAPISettlementConflict
			}
		}
		if s.workbenchNativeSonnet {
			publicModel, expectedModel = s.row.PublicModel, source
			path, wirePath = model.ZTAPIWorkbenchMessagesPath, model.ZTAPIWorkbenchMessagesPath
			execution := s.workbenchExecution
			family, approved := model.ApprovedJointPlatformExecutionPin(s.row.PublicModel, info.ChannelId, execution.PinnedUpstreamOrigin, execution)
			qianxing := execution.PinnedUpstreamOrigin != "" && strings.TrimSuffix(info.ChannelBaseUrl, "/") == execution.PinnedUpstreamOrigin &&
				family == model.ZTAPIProviderAnthropic && approved
			if !strings.HasPrefix(source, "claude-") || (info.ChannelId != model.ZTAPIWorkbenchNativeSonnetChannel && !qianxing) || s.pilot.BatchID != "" && !s.pilot.Native {
				return model.ErrZTAPISettlementConflict
			}
		}
		chatMode = path == model.ZTAPIWorkbenchChatPath
		channel := constant.ChannelTypeAnthropic
		if chatMode || s.workbenchNativeSonnet {
			channel = constant.ChannelTypeOpenAI
		}
		if expectedModel == "" {
			expectedModel = source
		}
		if info.RelayFormat != types.RelayFormatClaude || info.ChannelType != channel ||
			req.URL.Path != wirePath || req.Header.Get("anthropic-beta") != "" ||
			(!geminiMessages && !strings.HasPrefix(source, "claude-")) || upstream != expectedModel || publicModel != s.row.PublicModel {
			return model.ErrZTAPISettlementConflict
		}
	} else if chatMode || approvedResponsesBridge {
		chatMode = true
		path = "/v1/chat/completions"
	}
	if image != nil && (s.workbenchExecution.UpstreamProtocol == "chat-completions") != chatMode {
		return model.ErrZTAPISettlementConflict
	}
	if hasGeneration {
		e := s.workbenchExecution
		_, approvedPin := model.ApprovedJointPlatformExecutionPin(s.row.PublicModel, info.ChannelId,
			strings.TrimSuffix(info.ChannelBaseUrl, "/"), e)
		if e.PinnedChannelID <= 0 || !approvedPin || info.ChannelType != constant.ChannelTypeOpenAI ||
			snapshot.PublicName != s.row.PublicModel || upstream != e.UpstreamModel ||
			((s.workbenchGeneration.budget != 0 || s.workbenchGeneration.mode != "") && (!messages || chatMode || e.UpstreamProtocol != "messages" || info.RelayFormat != types.RelayFormatClaude)) ||
			(s.workbenchGeneration.mode == "" && s.workbenchGeneration.effort != "" && (messages || info.RelayFormat != types.RelayFormatOpenAIResponses ||
				chatMode && e.UpstreamProtocol != "chat-completions" || !chatMode && e.UpstreamProtocol != "responses")) {
			return model.ErrZTAPISettlementConflict
		}
	}
	if s.workbenchMessagesReplay != ([32]byte{}) && (!messages || chatMode || info.ApiType != constant.APITypeAnthropic) {
		return model.ErrZTAPISettlementConflict
	}
	if req.URL.String() != relaycommon.GetFullRequestURL(info.ChannelBaseUrl, path, info.ChannelType) {
		return fmt.Errorf("workbench outbound route differs from selected channel: %w", model.ErrZTAPISettlementInvalid)
	}
	deepSeekReplay := len(s.workbenchDeepSeekInput) != 0
	if deepSeekReplay {
		expectedWirePath := model.ZTAPIWorkbenchHubResponsesPath
		if info.ChannelId == 8 {
			expectedWirePath = "/v1/responses"
		}
		_, approvedPin := model.ApprovedJointPlatformPin(
			s.row.PublicModel, info.ChannelId, strings.TrimSuffix(info.ChannelBaseUrl, "/"),
			"responses", "responses", source, upstream, false,
		)
		if !s.workbenchNativeDeepSeek || messages || chatMode || info.RelayFormat != types.RelayFormatOpenAIResponses ||
			info.ChannelType != constant.ChannelTypeOpenAI || !approvedPin ||
			info.ZTAPIPublicationSnapshot.PublicName != s.row.PublicModel ||
			!slices.Contains(info.ZTAPIPublicationSnapshot.AllowedChannelIDs, info.ChannelId) ||
			(s.workbenchExecution.SourceModel != "" && source != s.workbenchExecution.SourceModel) ||
			req.URL.Path != expectedWirePath {
			return model.ErrZTAPISettlementConflict
		}
	}
	limit := int64(s.row.WorkbenchOutboundMax)
	if image != nil {
		limit = int64(image.authorized.encodedImageBytes + image.authorized.outboundNonImageMax)
		if rc39Vision {
			// Keep the fixed metering fixtures on their existing wire limits.
			fixed := int64(s.row.WorkbenchOutboundMax)
			if chatMode {
				fixed += workbenchInputQuotePadding
			}
			limit = min(limit, fixed)
		}
	}
	if s.pilot.IsRC39VisionHD() {
		limit = min(limit, model.ZTAPIWorkbenchRC39VisionHDMaxWire)
	}
	if req.ContentLength > limit {
		return model.ErrZTAPIWorkbenchBudget
	}
	data, err := io.ReadAll(io.LimitReader(req.Body, limit+1))
	closeErr := req.Body.Close()
	if err != nil || closeErr != nil || len(data) == 0 || int64(len(data)) > limit {
		return model.ErrZTAPIWorkbenchBudget
	}
	var output int
	var thinking bool
	generation := s.workbenchGeneration.outboundWire()
	nonImageSize := len(data)
	if image != nil && !chatMode {
		if info.RelayFormat != image.protocol || info.ChannelType != constant.ChannelTypeOpenAI ||
			upstream != image.upstream || messages != s.workbenchNativeSonnet ||
			!messages && openaicompat.ShouldResponsesUseChatCompletions(source) {
			return model.ErrZTAPISettlementConflict
		}
		images, maxOutput, parseErr := inspectWorkbenchImageWire(data, upstream, image.protocol, &generation)
		if parseErr != nil {
			return parseErr
		}
		if images.parts != image.parts || images.count != image.authorized.ImageCount ||
			images.decodedBytes != image.authorized.ImageDecodedBytes {
			return model.ErrZTAPISettlementConflict
		}
		nonImageSize -= images.encodedBytes
		output = maxOutput
		thinking = images.messagesThinking
	} else if messages && !chatMode {
		output, thinking, err = workbenchMessagesWire(data, upstream, &generation)
		if err != nil {
			return err
		}
	} else if chatMode {
		var chat struct {
			Model       string          `json:"model"`
			Messages    json.RawMessage `json:"messages"`
			Stream      bool            `json:"stream"`
			MaxTokens   int             `json:"max_tokens"`
			MaxComplete int             `json:"max_completion_tokens"`
			Tools       json.RawMessage `json:"tools"`
			ToolChoice  string          `json:"tool_choice"`
			Parallel    *bool           `json:"parallel_tool_calls"`
			Effort      json.RawMessage `json:"reasoning_effort"`
			Options     struct {
				IncludeUsage bool `json:"include_usage"`
			} `json:"stream_options"`
		}
		kimi := source == model.ZTAPIWorkbenchKimiResponsesSource && upstream == source && !messages &&
			info.RelayFormat == types.RelayFormatOpenAIResponses && info.ChannelType == constant.ChannelTypeOpenAI &&
			info.ChannelId == model.ZTAPIWorkbenchKimiResponsesChannel && slices.Contains(info.ZTAPIPublicationSnapshot.AllowedChannelIDs, info.ChannelId) &&
			info.ChannelBaseUrl == model.ZTAPIWorkbenchKimiResponsesOrigin && req.URL.Path == model.ZTAPIWorkbenchHubChatPath &&
			s.row.PublicModel == model.ZTAPIWorkbenchKimiResponsesModel && info.ZTAPIPublicationSnapshot.PublicName == s.row.PublicModel &&
			s.pilot.Native && s.pilot.MeteringSample && !s.pilot.MeteringImage && s.pilot.BatchID != ""
		rc39ResponsesBridge := rc39Vision && !messages && s.workbenchExecution.UsesBridgedResponsesViaChat() &&
			info.RelayFormat == types.RelayFormatOpenAIResponses && info.ChannelType == constant.ChannelTypeOpenAI &&
			s.workbenchExecution.MatchesAllowedChannels(info.ZTAPIPublicationSnapshot.AllowedChannelIDs) &&
			source == s.workbenchExecution.SourceModel && upstream == s.workbenchExecution.UpstreamModel &&
			info.ZTAPIPublicationSnapshot.PublicName == s.row.PublicModel
		pinnedChatBridge := approvedResponsesBridge || rc39ResponsesBridge || geminiMessages
		if (!strings.HasPrefix(source, "claude-") && !kimi && !pinnedChatBridge) ||
			(!geminiMessages && !approvedResponsesBridge && !openaicompat.ShouldResponsesUseChatCompletions(source)) ||
			!decodeWorkbenchWire(data, &chat) || chat.Model != upstream || !chat.Stream || !chat.Options.IncludeUsage ||
			(chat.MaxTokens != 0 && chat.MaxComplete != 0) || !workbenchToolChoice(chat.ToolChoice) ||
			!workbenchToolDeclarations(chat.Tools, false) {
			return fmt.Errorf("workbench converted chat shape rejected: %w", model.ErrZTAPISettlementInvalid)
		}
		var wire map[string]json.RawMessage
		if image != nil || chat.Effort != nil {
			wire = workbenchImageObject(data, "model", "messages", "stream", "stream_options", "max_tokens",
				"max_completion_tokens", "tools", "tool_choice", "parallel_tool_calls", "reasoning_effort")
			if wire == nil || chat.Effort != nil && !generation.setEffort(wire["reasoning_effort"]) {
				return model.ErrZTAPISettlementInvalid
			}
		}
		output = max(chat.MaxTokens, chat.MaxComplete)
		if image == nil {
			if !workbenchTextInputForBridge(chat.Messages, false, messages) {
				return model.ErrZTAPISettlementInvalid
			}
		} else {
			_, pinned := model.ApprovedJointPlatformExecutionPin(s.row.PublicModel, info.ChannelId,
				strings.TrimSuffix(info.ChannelBaseUrl, "/"), s.workbenchExecution)
			if (!pinned && !rc39Vision) || !s.workbenchExecution.UsesInlineImages() || s.workbenchExecution.PinnedChannelID != info.ChannelId || info.RelayFormat != image.protocol ||
				upstream != image.upstream || !(s.workbenchBridgedClaude || pinnedChatBridge) {
				return model.ErrZTAPISettlementConflict
			}
			var images workbenchImageTotals
			if !utf8.Valid(data) || !workbenchImageWireDepthOK(data) || common.RejectDuplicateJsonObjectMembers(bytes.NewReader(data)) != nil ||
				!workbenchChatImageHistory(chat.Messages, messages, &images) {
				return model.ErrZTAPISettlementInvalid
			}
			if workbenchImageObject(wire["stream_options"], "include_usage") == nil {
				return model.ErrZTAPISettlementInvalid
			}
			if images.count != image.authorized.ImageCount || images.decodedBytes != image.authorized.ImageDecodedBytes {
				return model.ErrZTAPISettlementConflict
			}
			for i, got := range images.parts[:images.count] {
				want := image.parts[i]
				// Compare bridge-relative positions, ignoring inserted system
				// instructions and the separate Chat tool-result messages.
				if got.digest != want.digest || got.mime != want.mime || got.size != want.size || got.detail != want.detail ||
					got.chatUser != want.chatUser || got.chatPart != want.chatPart {
					return model.ErrZTAPISettlementConflict
				}
			}
			nonImageSize -= images.encodedBytes
		}
	} else {
		if openaicompat.ShouldResponsesUseChatCompletions(source) {
			return model.ErrZTAPISettlementInvalid
		}
		var input json.RawMessage
		output, input, err = workbenchResponsesWire(data, upstream, deepSeekReplay, &generation)
		if err != nil {
			return err
		}
		if deepSeekReplay && !bytes.Equal(input, s.workbenchDeepSeekInput) {
			return model.ErrZTAPISettlementConflict
		}
	}
	if generation.control != s.workbenchGeneration {
		return model.ErrZTAPISettlementConflict
	}
	messagesReplay, err := workbenchMessagesReplayDigest(data, thinking)
	if err != nil || messagesReplay != s.workbenchMessagesReplay {
		return model.ErrZTAPISettlementConflict
	}
	if output > s.row.WorkbenchOutputMax {
		return fmt.Errorf("workbench outbound output limit exceeds hold: %w", model.ErrZTAPIWorkbenchBudget)
	}
	if output < 1 {
		return fmt.Errorf("workbench outbound controls rejected: %w", model.ErrZTAPISettlementInvalid)
	}
	if image != nil {
		if nonImageSize > image.authorized.outboundNonImageMax {
			return model.ErrZTAPIWorkbenchBudget
		}
		quota, err := workbenchQuote(snapshot, nonImageSize, output, image.authorized.ImageInputTokens)
		if err != nil {
			return err
		}
		if quota > s.row.ReservedQuota {
			return model.ErrZTAPIWorkbenchBudget
		}
	}
	if s.pilot.BatchID != "" {
		if s.pilot.UserID != s.row.UserID || s.pilot.ChannelID != info.ChannelId || s.pilot.Native &&
			(req.URL.Path != s.pilot.ExpectedWirePath() || s.row.PublicModel != s.pilot.PublicModel || upstream != s.pilot.UpstreamModel) ||
			!s.pilot.Native && !messages && (source != "claude-fable-5" || upstream != source || !chatMode || req.URL.Path != "/v1/chat/completions") {
			return model.ErrZTAPISettlementConflict
		}
	}
	if (s.pilot.BatchID != "" && !s.pilot.Native || s.opusBeta) && (nonImageSize > 131072 || output > 2048) {
		return model.ErrZTAPIWorkbenchPilotLimit
	}
	// The user wire has already passed the original hash and field checks. Only
	// this supplier request may opt in, and only within the adopted hold limits.
	if os.Getenv("ZTAPI_WORKBENCH_QIANXING_ASTRA_REASONING_SUMMARY") == "true" &&
		!messages && !chatMode && s.pilot.BatchID == "" && !s.opusBeta &&
		s.row.PublicModel == "zt-gpt-6.3-astra" && s.workbenchExecution.AllowsQianxingResponsesControls(s.row.PublicModel) &&
		req.URL.Scheme == "https" && req.URL.Host == "fast.qianxing.pro" && req.URL.Path == "/v1/responses" &&
		s.workbenchGeneration.effort != "" && s.workbenchGeneration.effort != "none" {
		if enhanced, patchErr := sjson.SetBytes(data, "reasoning.summary", "auto"); patchErr == nil && int64(len(enhanced)) <= limit {
			fits := image == nil
			if image != nil {
				enhancedSize := nonImageSize + len(enhanced) - len(data)
				quota, quoteErr := workbenchQuote(snapshot, enhancedSize, output, image.authorized.ImageInputTokens)
				fits = enhancedSize <= image.authorized.outboundNonImageMax && quoteErr == nil && quota <= s.row.ReservedQuota
			}
			if fits {
				data = enhanced
			}
		}
	}
	req.Body = io.NopCloser(bytes.NewReader(data))
	req.ContentLength = int64(len(data))
	req.GetBody = nil
	if ZTAPIQianxingSafeReplay(req, info.ChannelId) {
		req.GetBody = ZTAPIBufferedBodyFactory(data)
	}
	req.Header.Del("Idempotency-Key")
	req.Header.Del("X-Idempotency-Key")
	req.Header.Del("X-ZTAPI-Task")
	req.Header.Del("X-ZTAPI-Hold")
	req.Header.Del("X-ZTAPI-Session")
	req.Header.Del("X-ZTAPI-Workbench-Key")
	if image != nil {
		image.approvedPath = req.URL.Path
	}
	return nil
}
