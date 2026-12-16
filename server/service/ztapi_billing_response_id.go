package service

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// The Qianxing billing ID is scoped to the actual outbound HTTP origin, not
// to forwarded client headers or an adapter's generated response ID.
func ztapiQianxingBillingRequestID(resp *http.Response, channel int, path, credential string) (id string, invalid bool) {
	if (channel != 13 && channel != 14) || resp == nil || resp.Request == nil || resp.Request.URL == nil ||
		resp.Request.Method != http.MethodPost {
		return "", false
	}
	u := resp.Request.URL
	if u.Scheme != "https" || (u.Host != "fast.qianxing.pro" && u.Host != "qianxing.pro") ||
		u.User != nil || u.Opaque != "" || u.EscapedPath() != path ||
		(path != "/v1/responses" && path != "/v1/messages" && path != "/v1/chat/completions") {
		return "", false
	}
	var seenOneAPI, seenNewAPI bool
	for name, values := range resp.Header {
		var seen *bool
		switch {
		case strings.EqualFold(name, common.RequestIdKey):
			seen = &seenOneAPI
		case strings.EqualFold(name, "X-New-Api-Request-Id"):
			seen = &seenNewAPI
		default:
			continue
		}
		if *seen || len(values) != 1 {
			return "", true
		}
		*seen = true
		value := values[0]
		lower := strings.ToLower(value)
		if len(value) > 200 || !safeUpstreamRequestID(value) || strings.HasPrefix(lower, "sk-") ||
			strings.HasPrefix(lower, "sk_") || strings.HasPrefix(lower, "bearer") ||
			credential != "" && strings.Contains(value, credential) || id != "" && id != value {
			return "", true
		}
		id = value
	}
	return id, false
}
