package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
)

var workbenchImageReceipt = regexp.MustCompile(`^[a-f0-9]{64}$`)

// SHA-256 of the RC39 fixture: a generated, single green pixel PNG.
const workbenchRC39SyntheticImageSHA256 = "d72136ae3422209f03d41accf83e95cd0cba9b469cc4861faf28f60eb029bd8f"

// SHA-256 of the separate RC39 V2 fixture: 2048x2048, left blue, right green.
const workbenchRC39HDImageSHA256 = "7b2d9bc66a820c6d1fea60a707502e974370d9d9aa2261cb5b26182973f9ef02"

const (
	ZTAPIWorkbenchMaxImageCount        = model.ZTAPIWorkbenchMaxImageCount
	ZTAPIWorkbenchMaxImageDecodedBytes = model.ZTAPIWorkbenchMaxImageDecodedBytes
	ZTAPIWorkbenchMaxImageWire         = model.ZTAPIWorkbenchMaxImageWire
	// Outer JSON ceiling accounts for the single image payload and up to two
	// text-sized wire envelopes. The reserve stage rules still apply.
	ZTAPIWorkbenchMaxImageReserveBody = model.ZTAPIWorkbenchMaxImageBase64 + 6*2*ZTAPIWorkbenchMaxWire + 8192
)

// ZTAPIWorkbenchImageCapability must be resolved by trusted route policy, never
// request JSON. The token bound must cover all accepted dimensions and detail
// modes on the pinned route, with image usage included in ordinary input tokens.
type ZTAPIWorkbenchImageCapability struct {
	PublicModel            string
	SourceModel            string
	Protocol               types.RelayFormat
	MaxInputTokensPerImage int
	execution              model.ZTAPIWorkbenchExecution
	messagesThinking       bool
	rc39VisionDigest       string
	rc39VisionWireLimit    int
	rc39VisionHD           bool
}

// ZTAPIWorkbenchImageAuthorization describes the exact validated request. Its
// native bounds are for a hash-bound hold, never an unbound continuation.
// OutboundBytes remains the exact input length, not an allowance for rewrites.
type ZTAPIWorkbenchImageAuthorization struct {
	model.ZTAPIWorkbenchNativeBounds
	ReservedQuota       int64
	ImageCount          int
	ImageDecodedBytes   int
	HasMessagesThinking bool
	generation          workbenchGenerationControl
	entryQuota          int64
	outboundNonImageMax int
	encodedImageBytes   int
}

func ZTAPIWorkbenchNativeClaudeMessages(ctx context.Context, snapshot *relaycommon.ZTAPIPublicationSnapshot) bool {
	execution, ok := model.ZTAPIWorkbenchExecutionFromContext(ctx)
	if ok && execution.PinnedUpstreamOrigin != "" && execution.UsesNativeClaudeMessages() &&
		workbenchExecutionMatchesSnapshot(execution, snapshot) {
		family, approved := model.ApprovedJointPlatformExecutionPin(snapshot.PublicName, execution.PinnedChannelID, execution.PinnedUpstreamOrigin, execution)
		return approved && family == model.ZTAPIProviderAnthropic
	}
	return ok && execution.UsesNativeClaudeMessages() && workbenchExecutionMatchesSnapshot(execution, snapshot) &&
		strings.HasPrefix(snapshot.PublicName, "zt-claude-") &&
		(execution.PinnedChannelID == 0 || execution.PinnedChannelID == model.ZTAPIWorkbenchNativeSonnetChannel) &&
		slices.Contains(snapshot.AllowedChannelIDs, model.ZTAPIWorkbenchNativeSonnetChannel)
}

func ZTAPIWorkbenchNativeSonnetMessages(ctx context.Context, snapshot *relaycommon.ZTAPIPublicationSnapshot) bool {
	return ZTAPIWorkbenchNativeClaudeMessages(ctx, snapshot)
}

func ZTAPIWorkbenchBridgedClaudeMessages(ctx context.Context, snapshot *relaycommon.ZTAPIPublicationSnapshot) bool {
	execution, ok := model.ZTAPIWorkbenchExecutionFromContext(ctx)
	return ok && execution.UsesBridgedClaudeMessages() && workbenchExecutionMatchesSnapshot(execution, snapshot) &&
		(strings.HasPrefix(snapshot.PublicName, "zt-claude-") || snapshot.QianxingCostSourceID > 0 && execution.PinnedChannelID == types.QianxingGeminiChannel && types.QianxingGeminiBinding(snapshot.SourceModel, snapshot.PublicName, snapshot.AllowedChannelIDs))
}

// Compare against the effective request snapshot, not the static pin from
// before publication selection. The router binds the execution to that price.
func workbenchExecutionMatchesSnapshot(e model.ZTAPIWorkbenchExecution, snapshot *relaycommon.ZTAPIPublicationSnapshot) bool {
	return snapshot != nil && e.MatchesAllowedChannels(snapshot.AllowedChannelIDs) &&
		e.SourceModel == snapshot.SourceModel &&
		e.PriceSourceID == snapshot.PriceSourceID && e.PriceSourceVersion == snapshot.PriceSourceVersion
}

// ZTAPIWorkbenchApprovedResponsesChatRoute enables only the selected exact
// bridge pin. A model name alone must not switch Gemini/Qwen to Chat.
func ZTAPIWorkbenchApprovedResponsesChatRoute(info *relaycommon.RelayInfo, e model.ZTAPIWorkbenchExecution) bool {
	if info == nil || info.ChannelMeta == nil || info.RelayFormat != types.RelayFormatOpenAIResponses ||
		info.ChannelType != constant.ChannelTypeOpenAI || !e.UsesBridgedResponsesViaChat() || e.IsRC39VisionMetering() ||
		e.PinnedChannelID <= 0 || e.PinnedChannelID != info.ChannelId || e.UpstreamModel != info.UpstreamModelName ||
		!workbenchExecutionMatchesSnapshot(e, info.ZTAPIPublicationSnapshot) {
		return false
	}
	snapshot := info.ZTAPIPublicationSnapshot
	_, ok := model.ApprovedJointPlatformExecutionPin(snapshot.PublicName, info.ChannelId, strings.TrimSuffix(info.ChannelBaseUrl, "/"), e)
	return ok
}

// ZTAPIWorkbenchImageCapabilityForContext resolves only pinned
// execution capabilities. Converted routes cannot opt in by parsing images.
func ZTAPIWorkbenchImageCapabilityForContext(ctx context.Context, snapshot *relaycommon.ZTAPIPublicationSnapshot, protocol types.RelayFormat) (ZTAPIWorkbenchImageCapability, bool) {
	execution, ok := model.ZTAPIWorkbenchExecutionFromContext(ctx)
	if !ok || !execution.UsesInlineImages() || execution.Role != "project" ||
		execution.UpstreamModel == "" || !workbenchImageReceipt.MatchString(execution.ReceiptSHA256) ||
		(execution.ImageProbeBodySHA256 == "" && (!workbenchImageReceipt.MatchString(execution.ImageReceiptSHA256) || execution.ImageReceiptSHA256 == execution.ReceiptSHA256) ||
			execution.ImageProbeBodySHA256 != "" && (!workbenchImageReceipt.MatchString(execution.ImageProbeBodySHA256) || execution.ImageReceiptSHA256 != "")) ||
		!workbenchExecutionMatchesSnapshot(execution, snapshot) {
		return ZTAPIWorkbenchImageCapability{}, false
	}
	if execution.ClientProtocol == "messages" {
		if protocol != types.RelayFormatClaude || !(ZTAPIWorkbenchNativeClaudeMessages(ctx, snapshot) || ZTAPIWorkbenchBridgedClaudeMessages(ctx, snapshot)) {
			return ZTAPIWorkbenchImageCapability{}, false
		}
	} else if protocol != types.RelayFormatOpenAIResponses {
		return ZTAPIWorkbenchImageCapability{}, false
	}
	capability := ZTAPIWorkbenchImageCapability{PublicModel: snapshot.PublicName, SourceModel: snapshot.SourceModel,
		Protocol: protocol, MaxInputTokensPerImage: execution.MaxInputTokensPerImage, execution: execution,
		messagesThinking: protocol == types.RelayFormatClaude && ZTAPIWorkbenchNativeClaudeMessages(ctx, snapshot)}
	if execution.IsRC39VisionMetering() {
		capability.rc39VisionDigest = execution.ImageProbeBodySHA256
		capability.rc39VisionWireLimit = execution.RC39VisionWireLimit()
		capability.rc39VisionHD = execution.IsRC39VisionHD()
	}
	return capability, true
}

// ZTAPIWorkbenchAuthorizeImageWire validates an embedded-image request and
// quotes its frozen token prices. It neither writes a hold nor dispatches.
func ZTAPIWorkbenchAuthorizeImageWire(data []byte, snapshot *relaycommon.ZTAPIPublicationSnapshot, protocol types.RelayFormat, capability ZTAPIWorkbenchImageCapability) (ZTAPIWorkbenchImageAuthorization, error) {
	auth, _, err := authorizeWorkbenchImageWire(data, snapshot, protocol, capability)
	return auth, err
}

func authorizeWorkbenchImageWire(data []byte, snapshot *relaycommon.ZTAPIPublicationSnapshot, protocol types.RelayFormat, capability ZTAPIWorkbenchImageCapability) (ZTAPIWorkbenchImageAuthorization, workbenchImageTotals, error) {
	var result ZTAPIWorkbenchImageAuthorization
	var images workbenchImageTotals
	invalid := model.ErrZTAPISettlementInvalid
	if snapshot == nil || capability.PublicModel == "" || capability.PublicModel != snapshot.PublicName ||
		capability.SourceModel == "" || capability.SourceModel != snapshot.SourceModel || capability.Protocol != protocol ||
		capability.MaxInputTokensPerImage < 1 || capability.MaxInputTokensPerImage > model.ZTAPIWorkbenchMaxInputTokensPerImage {
		return result, images, invalid
	}
	if capability.rc39VisionDigest != "" && (len(data) > capability.rc39VisionWireLimit || common.HashZTAPIKey(string(data)) != capability.rc39VisionDigest) {
		return result, images, invalid
	}
	generation := newWorkbenchGenerationWire(snapshot, capability.execution, protocol)
	images, output, err := inspectWorkbenchImageWire(data, snapshot.PublicName, protocol, &generation)
	if err != nil {
		return result, images, err
	}
	if images.messagesThinking && !capability.messagesThinking {
		return result, images, invalid
	}
	if capability.rc39VisionDigest != "" {
		sha, maxBytes := workbenchRC39SyntheticImageSHA256, 4096
		if capability.rc39VisionHD {
			sha, maxBytes = workbenchRC39HDImageSHA256, (32<<10)-1
		}
		if images.count != 1 || images.decodedBytes > maxBytes || images.parts[0].mime != "image/png" ||
			hex.EncodeToString(images.parts[0].digest[:]) != sha || output < 1 || output > model.ZTAPIWorkbenchRC39VisionMaxOutput {
			return result, images, invalid
		}
	}
	imageTokens := images.count * capability.MaxInputTokensPerImage
	nonImage := len(data) - images.encodedBytes
	// Base64 cannot contain these characters. The same bound is used for
	// Messages, Responses and Chat; the latter can also change framing.
	maxNonImage := workbenchImageNonImageLimit(protocol)
	outboundNonImage := min(nonImage+workbenchImageJSONEscapeGrowth(data)+workbenchInputQuotePadding,
		maxNonImage, ZTAPIWorkbenchMaxImageWire-images.encodedBytes)
	entryQuota, err := workbenchQuote(snapshot, nonImage, output, imageTokens)
	if err != nil {
		return result, images, err
	}
	quota, err := workbenchQuote(snapshot, outboundNonImage, output, imageTokens)
	if err != nil {
		return result, images, err
	}
	return ZTAPIWorkbenchImageAuthorization{
		ZTAPIWorkbenchNativeBounds: model.ZTAPIWorkbenchNativeBounds{
			BodySHA256: common.HashZTAPIKey(string(data)), OutboundBytes: len(data), MaxOutput: output, ImageInputTokens: imageTokens,
		},
		ReservedQuota:       quota,
		ImageCount:          images.count,
		ImageDecodedBytes:   images.decodedBytes,
		HasMessagesThinking: images.messagesThinking,
		generation:          generation.control,
		entryQuota:          entryQuota,
		outboundNonImageMax: outboundNonImage,
		encodedImageBytes:   images.encodedBytes,
	}, images, nil
}

func workbenchImageNonImageLimit(protocol types.RelayFormat) int {
	if protocol == types.RelayFormatClaude {
		return ztapiWorkbenchMessagesWireLimit
	}
	return ZTAPIWorkbenchMaxWire
}

// Count the incremental bytes of Go JSON's HTML/line-separator escapes in
// validated JSON. Already escaped sequences do not contribute to growth.
func workbenchImageJSONEscapeGrowth(data []byte) int {
	growth := 0
	for i, b := range data {
		switch b {
		case '<', '>', '&':
			growth += 5
		case 0xe2:
			if i+2 < len(data) && data[i+1] == 0x80 && (data[i+2] == 0xa8 || data[i+2] == 0xa9) {
				growth += 3
			}
		}
	}
	return growth
}

func inspectWorkbenchImageWire(data []byte, expectedModel string, protocol types.RelayFormat, generation *workbenchGenerationWire) (workbenchImageTotals, int, error) {
	var images workbenchImageTotals
	invalid := model.ErrZTAPISettlementInvalid
	if protocol != types.RelayFormatClaude && protocol != types.RelayFormatOpenAIResponses {
		return images, 0, invalid
	}
	// Bound recursion in the shared duplicate-member scanner before it walks
	// the JSON, including opaque tool schemas and arguments.
	if len(data) > ZTAPIWorkbenchMaxImageWire || !utf8.Valid(data) || !workbenchImageWireDepthOK(data) ||
		common.RejectDuplicateJsonObjectMembers(bytes.NewReader(data)) != nil {
		return images, 0, invalid
	}
	messages := protocol == types.RelayFormatClaude
	projected, projectionErr := images.project(data, messages, nil, generation)
	nonImage := len(data) - images.encodedBytes
	if projectionErr != nil || images.count == 0 || nonImage > workbenchImageNonImageLimit(protocol) {
		return images, 0, invalid
	}
	if messages {
		output, thinking, err := workbenchMessagesOutput(projected, expectedModel, generation)
		images.messagesThinking = thinking
		return images, output, err
	}
	body, err := workbenchResponsesOutput(projected, expectedModel, false, generation)
	return images, body.Output, err
}

type workbenchImagePart struct {
	digest   [sha256.Size]byte
	size     int
	mime     string
	detail   string
	item     int
	part     int
	chatUser int
	chatPart int
}

type workbenchImageTotals struct {
	count            int
	decodedBytes     int
	encodedBytes     int
	parts            [ZTAPIWorkbenchMaxImageCount]workbenchImagePart
	messagesThinking bool
}

func (total *workbenchImageTotals) add(mime, encoded string, part workbenchImagePart) bool {
	switch mime {
	case "image/png", "image/jpeg", "image/webp":
	default:
		return false
	}
	remaining := ZTAPIWorkbenchMaxImageDecodedBytes - total.decodedBytes
	if total.count == ZTAPIWorkbenchMaxImageCount || remaining == 0 || len(encoded) == 0 ||
		len(encoded) > base64.StdEncoding.EncodedLen(remaining) || strings.ContainsAny(encoded, "\r\n") {
		return false
	}
	decoded, err := base64.StdEncoding.Strict().DecodeString(encoded)
	if err != nil || len(decoded) > remaining || !validWorkbenchRaster(mime, decoded) {
		return false
	}
	part.digest, part.mime, part.size = sha256.Sum256(decoded), mime, len(decoded)
	total.parts[total.count] = part
	total.count++
	total.decodedBytes += len(decoded)
	total.encodedBytes += len(encoded)
	return true
}

// Project recognized image blocks to empty text only for the existing
// validators. No projected bytes are hashed, priced as wire, or dispatched.
func (total *workbenchImageTotals) project(data []byte, messages bool, deepSeekReplay *bool, policy ...*workbenchGenerationWire) ([]byte, *ZTAPIWorkbenchWireRejection) {
	qianxingControls := !messages && len(policy) == 1 && policy[0].allowQianxingControls()
	inputKey, textType := "input", "input_text"
	fields := []string{"model", "input", "instructions", "stream", "store", "max_output_tokens", "tools", "tool_choice", "parallel_tool_calls", "prompt_cache_key", "reasoning"}
	toolFields := []string{"type", "name", "description", "parameters", "strict", "arguments", "function"}
	messageFields := []string{"type", "role", "content", "id", "status", "call_id", "name", "arguments", "output", "tool_call_id", "tool_calls"}
	if messages {
		inputKey, textType = "messages", "text"
		fields = []string{"model", "max_tokens", "stream", "system", "messages", "tools", "thinking", "output_config"}
		toolFields = []string{"name", "description", "input_schema"}
		messageFields = []string{"role", "content"}
	} else if qianxingControls {
		fields = append(fields, "service_tier", "prompt_cache_retention", "prompt_cache_options")
	}
	body := workbenchImageObject(data, fields...)
	if body == nil {
		return nil, rejectWorkbenchWire("wire", "invalid_object")
	}
	if !workbenchImageObjectArray(body["tools"], toolFields...) {
		return nil, rejectWorkbenchWire("tools", "unknown_field")
	}
	if messages && !workbenchImageTextKeys(body["system"], true) {
		return nil, rejectWorkbenchWire("system", "invalid_parts")
	}
	if total == nil && !messages && common.GetJsonType(body[inputKey]) == "string" {
		return data, nil
	}
	var items []json.RawMessage
	if common.Unmarshal(body[inputKey], &items) != nil || len(items) == 0 || len(items) > 1024 {
		return nil, rejectWorkbenchWire(inputKey, "invalid_items")
	}
	var chatUser int
	for i, raw := range items {
		var item map[string]json.RawMessage
		if common.Unmarshal(raw, &item) != nil {
			return nil, rejectWorkbenchWire(inputKey, "invalid_item")
		}
		if !messages && workbenchImageString(item["type"]) == "reasoning" {
			if deepSeekReplay == nil {
				return nil, rejectWorkbenchWire("input.reasoning", "not_allowed")
			}
			if err := workbenchDeepSeekReasoningItem(item); err != nil {
				return nil, err
			}
			*deepSeekReplay = true
			continue
		}
		if !workbenchImageObjectFields(item, messageFields...) {
			return nil, rejectWorkbenchWire(inputKey, "unknown_field")
		}
		if !messages && !workbenchImageTextKeys(item["output"], false) {
			return nil, rejectWorkbenchWire("input.output", "invalid_parts")
		}
		user := workbenchImageString(item["role"]) == "user"
		if common.GetJsonType(item["content"]) != "array" {
			if user {
				chatUser++
			}
			continue
		}
		var parts []json.RawMessage
		if common.Unmarshal(item["content"], &parts) != nil {
			return nil, rejectWorkbenchWire(inputKey+".content", "invalid_parts")
		}
		found := false
		chatPart := 0
		for j, partRaw := range parts {
			fields := []string{"type", "text", "image_url", "detail"}
			if messages {
				fields = []string{"type", "text", "id", "name", "input", "tool_use_id", "content", "is_error", "cache_control", "source", "thinking", "signature", "data"}
			} else if qianxingControls {
				fields = append(fields, "prompt_cache_breakpoint")
			}
			part := workbenchImageObject(partRaw, fields...)
			if part == nil {
				return nil, rejectWorkbenchWire(inputKey+".content", "unknown_field")
			}
			kind := workbenchImageString(part["type"])
			if rawBreakpoint, exists := part["prompt_cache_breakpoint"]; exists {
				breakpoint := workbenchImageObject(rawBreakpoint, "mode", "ttl")
				ttl := workbenchImageString(breakpoint["ttl"])
				if kind != "input_text" || workbenchImageString(breakpoint["mode"]) != "explicit" ||
					(breakpoint["ttl"] != nil && ttl != "30m" && ttl != "12h") {
					return nil, rejectWorkbenchWire(inputKey+".content", "invalid_cache_breakpoint")
				}
				delete(part, "prompt_cache_breakpoint")
				withoutControl, err := common.Marshal(part)
				if err != nil {
					return nil, rejectWorkbenchWire(inputKey+".content", "invalid_parts")
				}
				parts[j] = withoutControl
				found = true
			}
			if messages && !workbenchMessagesThinkingKeys(part, kind) {
				return nil, rejectWorkbenchWire(inputKey+".content", "invalid_parts")
			}
			if messages && kind == "image" || !messages && kind == "input_image" {
				position := workbenchImagePart{item: i, part: j, chatUser: chatUser, chatPart: chatPart}
				if total == nil || !user || !total.addPart(part, messages, position) {
					return nil, rejectWorkbenchWire(inputKey+".content", "image_not_allowed")
				}
				parts[j] = json.RawMessage(`{"type":"` + textType + `","text":""}`)
				found = true
			} else if messages && (part["source"] != nil || !workbenchImageTextKeys(part["content"], true) ||
				!workbenchImageCacheKeys(part["cache_control"])) {
				return nil, rejectWorkbenchWire(inputKey+".content", "invalid_parts")
			}
			if user {
				if messages && kind == "tool_result" {
					// The Messages bridge emits tool results as their own
					// Chat messages, separating any surrounding user content.
					if chatPart > 0 {
						chatUser++
						chatPart = 0
					}
				} else {
					chatPart++
				}
			}
		}
		if user && chatPart > 0 {
			chatUser++
		}
		if found {
			var err error
			item["content"], err = common.Marshal(parts)
			if err != nil {
				return nil, rejectWorkbenchWire(inputKey+".content", "invalid_parts")
			}
			items[i], err = common.Marshal(item)
			if err != nil {
				return nil, rejectWorkbenchWire(inputKey, "invalid_item")
			}
		}
	}
	if total == nil && !qianxingControls {
		return data, nil
	}
	input, err := common.Marshal(items)
	if err != nil {
		return nil, rejectWorkbenchWire(inputKey, "invalid_items")
	}
	body[inputKey] = input
	projected, err := common.Marshal(body)
	if err != nil {
		return nil, rejectWorkbenchWire("wire", "invalid_object")
	}
	return projected, nil
}

func workbenchExactTextWireKeys(data []byte, messages bool) bool {
	// The caller still checks duplicates, content and request controls. Exact
	// names here prevent an alias from hiding media behind harmless text.
	_, err := (*workbenchImageTotals)(nil).project(data, messages, nil)
	return err == nil
}

func (total *workbenchImageTotals) addPart(part map[string]json.RawMessage, messages bool, position workbenchImagePart) bool {
	if messages {
		if !workbenchImageObjectFields(part, "type", "source") {
			return false
		}
		source := workbenchImageObject(part["source"], "type", "media_type", "data")
		return workbenchImageString(source["type"]) == "base64" &&
			total.add(workbenchImageString(source["media_type"]), workbenchImageString(source["data"]), position)
	}
	if !workbenchImageObjectFields(part, "type", "image_url", "detail") {
		return false
	}
	return total.addDataURL(workbenchImageString(part["image_url"]), part["detail"], position)
}

func (total *workbenchImageTotals) addDataURL(url string, detail json.RawMessage, position workbenchImagePart) bool {
	if detail != nil {
		switch workbenchImageString(detail) {
		case "auto", "low", "high":
			position.detail = workbenchImageString(detail)
		default:
			return false
		}
	}
	uri, ok := strings.CutPrefix(url, "data:")
	mime, encoded, separator := strings.Cut(uri, ";base64,")
	return ok && separator && total.add(mime, encoded, position)
}

// Go's struct decoder accepts case-folded field names. Exact allowlists keep
// the image projection and the provider from interpreting different fields.
func workbenchImageObject(raw json.RawMessage, fields ...string) map[string]json.RawMessage {
	var obj map[string]json.RawMessage
	if common.Unmarshal(raw, &obj) != nil || !workbenchImageObjectFields(obj, fields...) {
		return nil
	}
	return obj
}

func workbenchImageObjectFields(obj map[string]json.RawMessage, fields ...string) bool {
	for key := range obj {
		if !slices.Contains(fields, key) {
			return false
		}
	}
	return obj != nil
}

func workbenchImageObjectArray(raw json.RawMessage, fields ...string) bool {
	if common.GetJsonType(raw) != "array" {
		return true // Non-array values are checked by the protocol validator.
	}
	var parts []json.RawMessage
	if common.Unmarshal(raw, &parts) != nil {
		return false
	}
	for _, part := range parts {
		if workbenchImageObject(part, fields...) == nil {
			return false
		}
	}
	return true
}

func workbenchImageTextKeys(raw json.RawMessage, messages bool) bool {
	if !messages {
		return workbenchImageObjectArray(raw, "type", "text")
	}
	if common.GetJsonType(raw) != "array" {
		return true
	}
	var parts []map[string]json.RawMessage
	if common.Unmarshal(raw, &parts) != nil {
		return false
	}
	for _, part := range parts {
		for key := range part {
			if key != "type" && key != "text" && key != "cache_control" {
				return false
			}
		}
		if !workbenchImageCacheKeys(part["cache_control"]) {
			return false
		}
	}
	return true
}

func workbenchImageCacheKeys(raw json.RawMessage) bool {
	return len(raw) == 0 || bytes.Equal(raw, []byte("null")) || workbenchImageObject(raw, "type", "ttl") != nil
}

func workbenchImageString(raw json.RawMessage) string {
	var value string
	_ = common.Unmarshal(raw, &value)
	return value
}

func workbenchImageWireDepthOK(data []byte) bool {
	var depth int
	var quoted, escaped bool
	for _, b := range data {
		if quoted {
			if escaped {
				escaped = false
			} else if b == '\\' {
				escaped = true
			} else if b == '"' {
				quoted = false
			}
			continue
		}
		switch b {
		case '"':
			quoted = true
		case '[', '{':
			depth++
			if depth > 64 {
				return false
			}
		case ']', '}':
			depth--
			if depth < 0 {
				return false
			}
		}
	}
	return depth == 0 && !quoted
}
