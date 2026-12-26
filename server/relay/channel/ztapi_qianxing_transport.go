package channel

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

var errQianxingJSONShape = errors.New("ambiguous Qianxing JSON object")

func isQianxingTextTransport(req *http.Request) bool {
	if req == nil || req.URL == nil || req.URL.Scheme != "https" {
		return false
	}
	switch strings.ToLower(req.URL.Hostname()) {
	case "fast.qianxing.pro", "qianxing.pro":
	default:
		return false
	}
	return req.URL.Path == "/v1/responses" || req.URL.Path == "/v1/chat/completions" || req.URL.Path == "/v1/messages"
}

// Only the already constructed supplier request is touched. The client wire
// remains available for the Workbench admission hash and replay checks.
func stripQianxingOutboundControls(req *http.Request, rewind bool, metering ...*relaycommon.RelayInfo) *types.NewAPIError {
	invalid := func() *types.NewAPIError {
		return guardWireError("invalid Qianxing upstream JSON request", http.StatusBadRequest)
	}
	if req.Body == nil {
		return invalid()
	}
	original := req.Body
	defer original.Close()
	allowedQuery := req.URL.RawQuery == "" ||
		(req.URL.Path == "/v1/messages" && req.URL.RawQuery == "beta=true")
	if req.Method != http.MethodPost || req.URL.User != nil || req.URL.EscapedPath() != req.URL.Path ||
		(req.URL.Port() != "" && req.URL.Port() != "443") || !allowedQuery ||
		req.URL.ForceQuery || req.URL.Fragment != "" {
		return invalid()
	}
	media, _, err := mime.ParseMediaType(req.Header.Get("Content-Type"))
	if err != nil || media != "application/json" {
		return invalid()
	}
	if encoding := req.Header.Get("Content-Encoding"); encoding != "" && !strings.EqualFold(encoding, "identity") {
		return invalid()
	}
	maxMB := constant.MaxRequestBodyMB
	if maxMB <= 0 {
		maxMB = 128
	}
	limit := int64(maxMB) << 20
	tooLarge := func() *types.NewAPIError {
		return guardWireError("outbound request exceeds the configured body limit", http.StatusRequestEntityTooLarge)
	}
	if req.ContentLength > limit {
		return tooLarge()
	}
	data, err := io.ReadAll(io.LimitReader(original, limit+1))
	if int64(len(data)) > limit {
		return tooLarge()
	}
	if err != nil || !gjson.ValidBytes(data) || !gjson.ParseBytes(data).IsObject() {
		return invalid()
	}
	data, err = stripQianxingFields(data, "service_tier", "prompt_cache_retention", "prompt_cache_options")
	if err != nil {
		return invalid()
	}
	if req.URL.Path == "/v1/responses" {
		data, err = stripQianxingCacheBreakpoints(data)
		if err != nil {
			return invalid()
		}
	}
	req.Body = io.NopCloser(bytes.NewReader(data))
	req.GetBody = nil
	if rewind {
		req.GetBody = service.ZTAPIBufferedBodyFactory(data)
	}
	req.ContentLength = int64(len(data))
	req.Header.Del("Content-Length")
	req.TransferEncoding = nil
	if len(metering) == 1 {
		info := metering[0]
		relaycommon.CaptureZTAPIOutboundRequestMetering(info, req.ContentLength)
		if info != nil && info.ZTAPIMetering != nil && info.ChannelMeta != nil && info.ChannelId == 14 && info.ZTAPIPublicationSnapshot != nil &&
			info.ZTAPIPublicationSnapshot.QianxingCostSourceID > 0 && req.URL.Scheme == "https" && req.URL.Host == "fast.qianxing.pro" &&
			(req.URL.RequestURI() == "/v1/messages" || req.URL.RequestURI() == "/v1/messages?beta=true") &&
			!guardFastBeta(req.Header.Values("Anthropic-Beta")) &&
			req.Method == http.MethodPost && qianxingToolFreeWire(data, info.ZTAPIPublicationSnapshot.SourceModel) {
			info.ZTAPIMetering.QianxingNoToolsWireSHA256 = common.HashZTAPIKey(string(data))
		}
	}
	return nil
}

// Only attest the final sent bytes, never an earlier DTO or a client claim.
// Client-side custom function declarations (name + input_schema, optional type=="custom")
// cannot trigger paid Anthropic server-side tools; any server tool type or unknown
// top-level/tool control field fails closed and withholds attestation.
func qianxingToolFreeWire(data []byte, source string) bool {
	if !types.IsZTAPIQianxingClaudeModel(source) || common.RejectDuplicateJsonObjectMembers(bytes.NewReader(data)) != nil {
		return false
	}
	body := gjson.ParseBytes(data)
	if body.Get("model").String() != source || !body.Get("messages").IsArray() || len(body.Get("messages").Array()) == 0 {
		return false
	}
	var (
		hasTools      bool
		toolNames     map[string]bool
		hasToolChoice bool
		toolChoiceRaw gjson.Result
	)
	valid := true
	body.ForEach(func(key, val gjson.Result) bool {
		k := key.String()
		if k != strings.ToLower(k) {
			valid = false
			return false
		}
		switch k {
		case "tools":
			names, ok := qianxingCustomToolsOnly(val)
			if !ok {
				valid = false
				return false
			}
			hasTools, toolNames = true, names
		case "tool_choice":
			hasToolChoice, toolChoiceRaw = true, val
		case "model", "messages", "system", "max_tokens", "stream", "thinking", "output_config", "temperature", "top_k", "top_p", "stop_sequences", "metadata", "cache_control":
		default:
			valid = false
			return false
		}
		return true
	})
	if !valid {
		return false
	}
	if hasToolChoice && !qianxingClientToolChoice(toolChoiceRaw, toolNames, hasTools) {
		return false
	}
	return true
}

func qianxingCustomToolsOnly(val gjson.Result) (map[string]bool, bool) {
	if !val.IsArray() {
		return nil, false
	}
	items := val.Array()
	if len(items) > 512 {
		return nil, false
	}
	names := make(map[string]bool, len(items))
	for _, item := range items {
		if !item.IsObject() {
			return nil, false
		}
		var (
			name      string
			hasName   bool
			hasSchema bool
			ok        = true
		)
		item.ForEach(func(k, v gjson.Result) bool {
			field := k.String()
			if field != strings.ToLower(field) {
				ok = false
				return false
			}
			switch field {
			case "name":
				s := v.String()
				if v.Type != gjson.String || s == "" || len(s) > 128 || strings.TrimSpace(s) != s {
					ok = false
					return false
				}
				name, hasName = s, true
			case "description":
				if v.Type != gjson.String {
					ok = false
					return false
				}
			case "input_schema":
				if !v.IsObject() {
					ok = false
					return false
				}
				if schemaType := v.Get("type"); schemaType.Exists() && (schemaType.Type != gjson.String || schemaType.String() != "object") {
					ok = false
					return false
				}
				hasSchema = true
			case "type":
				if v.Type != gjson.String || v.String() != "custom" {
					ok = false
					return false
				}
			case "cache_control":
				if !qianxingValidCacheControl(v) {
					ok = false
					return false
				}
			case "strict":
				if v.Type != gjson.True && v.Type != gjson.False {
					ok = false
					return false
				}
			default:
				ok = false
				return false
			}
			return true
		})
		if !ok || !hasName || !hasSchema || names[name] {
			return nil, false
		}
		names[name] = true
	}
	return names, true
}

func qianxingValidCacheControl(val gjson.Result) bool {
	if val.Type == gjson.Null {
		return true
	}
	if !val.IsObject() {
		return false
	}
	var hasType bool
	ok := true
	val.ForEach(func(k, v gjson.Result) bool {
		field := k.String()
		if field != strings.ToLower(field) {
			ok = false
			return false
		}
		switch field {
		case "type":
			if v.Type != gjson.String || v.String() != "ephemeral" {
				ok = false
				return false
			}
			hasType = true
		case "ttl":
			if v.Type != gjson.String || (v.String() != "5m" && v.String() != "1h") {
				ok = false
				return false
			}
		default:
			ok = false
			return false
		}
		return true
	})
	return ok && hasType
}

func qianxingClientToolChoice(val gjson.Result, toolNames map[string]bool, hasTools bool) bool {
	if !val.IsObject() {
		return false
	}
	var (
		choiceType string
		choiceName string
		ok         = true
	)
	val.ForEach(func(k, v gjson.Result) bool {
		field := k.String()
		if field != strings.ToLower(field) {
			ok = false
			return false
		}
		switch field {
		case "type":
			if v.Type != gjson.String {
				ok = false
				return false
			}
			choiceType = v.String()
		case "name":
			s := v.String()
			if v.Type != gjson.String || s == "" || strings.TrimSpace(s) != s {
				ok = false
				return false
			}
			choiceName = s
		case "disable_parallel_tool_use":
			if v.Type != gjson.True && v.Type != gjson.False {
				ok = false
				return false
			}
		default:
			ok = false
			return false
		}
		return true
	})
	if !ok || choiceType == "" {
		return false
	}
	switch choiceType {
	case "none":
		return choiceName == ""
	case "auto", "any":
		return choiceName == "" && hasTools && len(toolNames) > 0
	case "tool":
		return hasTools && len(toolNames) > 0 && choiceName != "" && toolNames[choiceName]
	default:
		return false
	}
}

func qianxingMember(obj gjson.Result, name string) (key string, value gjson.Result, err error) {
	obj.ForEach(func(member, v gjson.Result) bool {
		if !strings.EqualFold(member.String(), name) {
			return true
		}
		if key != "" {
			err = errQianxingJSONShape
			return false
		}
		key, value = member.String(), v
		return true
	})
	return
}

func stripQianxingFields(data []byte, names ...string) ([]byte, error) {
	for _, name := range names {
		key, _, err := qianxingMember(gjson.ParseBytes(data), name)
		if err != nil {
			return nil, err
		}
		if key == "" {
			continue
		}
		stripped, err := sjson.DeleteBytes(data, key)
		if err != nil || len(stripped) >= len(data) || !gjson.ValidBytes(stripped) {
			return nil, errQianxingJSONShape
		}
		if remains, _, err := qianxingMember(gjson.ParseBytes(stripped), name); err != nil || remains != "" {
			return nil, errQianxingJSONShape
		}
		data = stripped
	}
	return data, nil
}

// The Responses API also allows a TTL override on an input content part.
// Do not remove identically named fields from tool schemas or opaque arguments.
func stripQianxingCacheBreakpoints(data []byte) ([]byte, error) {
	inputKey, input, err := qianxingMember(gjson.ParseBytes(data), "input")
	if err != nil || !input.IsArray() {
		return data, err
	}
	for i, item := range input.Array() {
		contentKey, content, err := qianxingMember(item, "content")
		if err != nil {
			return nil, err
		}
		if !content.IsArray() {
			continue
		}
		for j, part := range content.Array() {
			if !part.IsObject() {
				continue
			}
			clean, err := stripQianxingFields([]byte(part.Raw), "prompt_cache_breakpoint")
			if err != nil {
				return nil, err
			}
			if len(clean) != len(part.Raw) {
				path := fmt.Sprintf("%s.%d.%s.%d", inputKey, i, contentKey, j)
				data, err = sjson.SetRawBytes(data, path, clean)
				if err != nil || !gjson.ValidBytes(data) {
					return nil, errQianxingJSONShape
				}
				actual := gjson.GetBytes(data, path)
				if actual.Raw != string(clean) {
					return nil, errQianxingJSONShape
				}
			}
		}
	}
	return data, nil
}
