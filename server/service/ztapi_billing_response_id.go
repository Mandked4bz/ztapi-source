package service

import (
	"net/http"
	"strings"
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
	count := 0
	for name, values := range resp.Header {
		if !strings.EqualFold(name, "X-New-Api-Request-Id") {
			continue
		}
		count++
		if count != 1 || len(values) != 1 {
			return "", true
		}
		id = values[0]
	}
	if count == 0 {
		return "", false
	}
	lower := strings.ToLower(id)
	if len(id) > 200 || !safeUpstreamRequestID(id) || strings.HasPrefix(lower, "sk-") ||
		strings.HasPrefix(lower, "sk_") || strings.HasPrefix(lower, "bearer") ||
		credential != "" && strings.Contains(id, credential) {
		return "", true
	}
	return id, false
}
