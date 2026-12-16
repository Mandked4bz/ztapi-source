package channel

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/constant"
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
func stripQianxingOutboundControls(req *http.Request, rewind bool) *types.NewAPIError {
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
	return nil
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
