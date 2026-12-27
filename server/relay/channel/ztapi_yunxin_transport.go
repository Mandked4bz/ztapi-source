package channel

import (
	"bytes"
	"io"
	"net/http"
	"strings"

	base "github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/tidwall/gjson"
)

// Inspect the final provider wire, after hold adoption and parameter overrides.
// Do not rewrite any prompt bytes or make a non-replayable POST replayable.
func checkYunxinCacheWire(req *http.Request, info *rc.RelayInfo) *types.NewAPIError {
	if info == nil {
		return nil
	}
	info.ZTAPIYunxinCachePath = ""
	s := info.ZTAPIPublicationSnapshot
	if info.ChannelMeta == nil || info.ChannelId != 2 || s == nil {
		return nil
	}
	physical, _ := types.ZTAPIYunxinAutoCacheRoute(s.SourceModel)
	if physical == "" {
		return nil
	}
	reject := func() *types.NewAPIError {
		return guardWireError("unsupported cache retention or invalid upstream request", http.StatusBadRequest)
	}
	if req == nil || req.URL == nil || req.Body == nil || req.Method != http.MethodPost ||
		req.URL.Scheme != "https" || req.URL.Host != "ai.yunxinapi.com" || req.URL.User != nil ||
		(req.Host != "" && req.Host != req.URL.Host) || req.URL.RawPath != "" ||
		(req.Header.Get("Content-Encoding") != "" && !strings.EqualFold(req.Header.Get("Content-Encoding"), "identity")) {
		return reject()
	}
	for name := range req.URL.Query() {
		if strings.Contains(strings.ToLower(name), "cache") {
			return reject()
		}
	}
	limit := int64(constant.MaxRequestBodyMB) << 20
	if limit <= 0 {
		limit = 128 << 20
	}
	body, err := io.ReadAll(io.LimitReader(req.Body, limit+1))
	_ = req.Body.Close()
	if err != nil || int64(len(body)) > limit {
		return reject()
	}
	duplicates, err := base.FindDuplicateJsonObjectMembers(bytes.NewReader(body))
	if err != nil || len(duplicates) > 0 {
		return reject()
	}
	root := gjson.ParseBytes(body)
	if !root.IsObject() || root.Get("model").String() != physical || !yunxinCacheOptionsAllowed(root, 0) {
		return reject()
	}
	req.Body = io.NopCloser(bytes.NewReader(body))
	info.ZTAPIYunxinCachePath = req.URL.Path
	return nil
}

func yunxinCacheOptionsAllowed(v gjson.Result, depth int) bool {
	if depth > 64 {
		return false
	}
	if !v.IsObject() && !v.IsArray() {
		return true
	}
	ok := true
	v.ForEach(func(k, child gjson.Result) bool {
		switch strings.ToLower(k.String()) {
		case "prompt_cache_retention", "prompt_cache_options", "prompt_cache_breakpoint", "cache_ttl", "cache_retention":
			ok = false
		case "cache_control":
			ok = child.IsObject() && child.Get("type").String() == "ephemeral"
			child.ForEach(func(key, val gjson.Result) bool {
				ok = ok && (key.String() == "type" || (key.String() == "ttl" && val.String() == "5m"))
				return ok
			})
		case "parameters", "input_schema", "arguments", "schema":
			// JSON schemas and tool arguments are user data, not request controls.
		default:
			ok = yunxinCacheOptionsAllowed(child, depth+1)
		}
		return ok
	})
	return ok
}
