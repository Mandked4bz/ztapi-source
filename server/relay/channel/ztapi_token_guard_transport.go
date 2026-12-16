package channel

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"

	base "github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/tidwall/gjson"
)

type tokenGuardBorrowedBody struct{ base.BodyStorage }

func (tokenGuardBorrowedBody) Close() error { return nil }

// Only the six version-bound publications can carry this policy. Neither the
// client model name nor the request body/headers are a pricing authority.
func usesTokenGuardTransport(info *rc.RelayInfo) bool {
	return info != nil && info.ZTAPIPublicationSnapshot != nil && info.ZTAPIPublicationSnapshot.PricePolicy == types.ZTAPITokenQuotaGuardPolicyV1
}

func guardWireError(msg string, status int) *types.NewAPIError {
	return types.NewErrorWithStatusCode(errors.New(msg), types.ErrorCodeInvalidRequest, status, types.ErrOptionWithLocalOrigin(), types.ErrOptionWithSkipRetry())
}

func guardFastBeta(values []string) bool {
	for _, v := range values {
		for _, part := range strings.Split(v, ",") {
			flag := strings.ToLower(strings.TrimSpace(part))
			if flag == "fast-mode" || strings.HasPrefix(flag, "fast-mode-") {
				return true
			}
		}
	}
	return false
}

// Inspect only actual upstream option selectors, not prompt text, schemas or tool arguments.
func guardPriceSelector(name string) bool {
	switch strings.ToLower(name) {
	case "service_tier", "speed", "inference_geo":
		return true
	}
	return false
}

// Called on the final outbound request, after adapter conversion and both overrides.
func validateTokenGuardWire(req *http.Request) *types.NewAPIError {
	return validateTokenGuardWireForTransport(req, false)
}

func validateTokenGuardWireForTransport(req *http.Request, rewind bool) *types.NewAPIError {
	unsupported := func() *types.NewAPIError {
		return guardWireError("the frozen token price does not cover this upstream request option", http.StatusBadRequest)
	}
	if req == nil || req.URL == nil || req.Method != http.MethodPost || req.Body == nil {
		return unsupported()
	}
	native := req.URL.Path == "/v1/messages"
	if !native && req.URL.Path != "/v1/chat/completions" && req.URL.Path != "/v1/responses" {
		return unsupported()
	}
	if v := req.Header.Get("Content-Type"); v != "" {
		media, _, err := mime.ParseMediaType(v)
		if err != nil || media != "application/json" {
			return unsupported()
		}
	}
	if v := req.Header.Get("Content-Encoding"); v != "" && !strings.EqualFold(v, "identity") {
		return unsupported()
	}
	for name, values := range req.Header {
		if strings.EqualFold(name, "anthropic-beta") && guardFastBeta(values) {
			return unsupported()
		}
	}
	query, err := url.ParseQuery(req.URL.RawQuery)
	if err != nil {
		return unsupported()
	}
	for k, values := range query {
		if guardPriceSelector(k) || (strings.EqualFold(k, "beta") && guardFastBeta(values)) {
			return unsupported()
		}
	}
	maxMB := constant.MaxRequestBodyMB
	// Same fallback as common.GetBodyStorage.
	if maxMB <= 0 {
		maxMB = 128
	}
	limit := int64(maxMB) << 20
	if req.ContentLength > limit {
		return guardWireError("outbound request exceeds the configured body limit", http.StatusRequestEntityTooLarge)
	}
	storage, ok := req.Body.(base.BodyStorage)
	if !ok {
		// Only unowned, forward-only bodies need an independent replay store.
		storage, err = base.CreateBodyStorageFromReader(req.Body, req.ContentLength, limit)
		if base.IsRequestBodyTooLargeError(err) {
			return guardWireError("outbound request exceeds the configured body limit", http.StatusRequestEntityTooLarge)
		}
		if err != nil {
			return guardWireError("cannot spool the final token pricing request", http.StatusBadRequest)
		}
		_ = req.Body.Close()
		req.Body = storage
	}
	if storage.Size() > limit {
		return guardWireError("outbound request exceeds the configured body limit", http.StatusRequestEntityTooLarge)
	}
	pos, err := storage.Seek(0, io.SeekCurrent)
	if err != nil || pos < 0 || pos > storage.Size() || (req.ContentLength > 0 && req.ContentLength != storage.Size()-pos) {
		return guardWireError("final token pricing body length mismatch", http.StatusBadRequest)
	}
	// Bytes preserves the current offset. A spilled body is materialized only for this check;
	// the HTTP request keeps the original spill file, never this temporary inspection buffer.
	body, err := storage.Bytes()
	if err != nil || int64(len(body)) != storage.Size() {
		return guardWireError("cannot read the final token pricing request", http.StatusBadRequest)
	}
	body = body[pos:]
	if !gjson.ValidBytes(body) {
		return unsupported()
	}
	root := gjson.ParseBytes(body)
	if !root.IsObject() {
		return unsupported()
	}
	seen := map[string]bool{}
	valid := true
	root.ForEach(func(key, value gjson.Result) bool {
		name := key.String()
		if !guardPriceSelector(name) {
			return true
		}
		if seen[name] || value.Type != gjson.String {
			valid = false
			return false
		}
		seen[name] = true
		switch name {
		case "service_tier":
			valid = native && value.Str == "standard_only" || !native && value.Str == "default"
		case "speed":
			valid = native && value.Str == "standard"
		default:
			valid = false // No regional tariff, alternate casing, or other mode was frozen.
		}
		return valid
	})
	if !valid {
		return unsupported()
	}
	// Never replay an alternate factory that wasn't inspected.
	req.GetBody = nil
	if rewind && !storage.IsDisk() {
		req.GetBody = service.ZTAPIBufferedBodyFactory(body)
		req.ContentLength = int64(len(body))
	}
	return nil
}
