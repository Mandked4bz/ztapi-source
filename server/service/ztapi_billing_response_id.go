package service

import (
	"net/http"
	"regexp"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
)

// Xcloud charge-detail IDs use a numeric prefix and an ASCII alphanumeric suffix.
var ztapiXcloudChargeID = regexp.MustCompile(`^[0-9]{27}[A-Za-z0-9]{12}$`)

func ztapiXcloudWorkbenchRequestID(method, scheme, host, path string, values []string) string {
	if method != "POST" || scheme != "https" || host != "www.xcloudtoken.com" ||
		(path != "/v1/chat/completions" && path != "/v1/responses" && path != "/v1/messages") ||
		len(values) != 1 || !ztapiXcloudChargeID.MatchString(values[0]) ||
		!strings.ContainsAny(values[0][27:], "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ") {
		return ""
	}
	return values[0]
}

// The Qianxing billing ID is scoped to the actual outbound HTTP origin, not
// to forwarded client headers or an adapter's generated response ID.
func ztapiQianxingBillingRequestID(resp *http.Response, channel int, path, credential string) (id string, invalid bool) {
	gemini := channel == types.QianxingGeminiChannel
	if gemini && (resp == nil || resp.Request == nil || resp.Request.URL == nil || resp.Request.URL.String() != types.QianxingGeminiOrigin+"/v1/chat/completions" || path != "/v1/chat/completions" || resp.Request.Method != http.MethodPost) {
		return "", true
	}
	if (!gemini && channel != 13 && channel != 14) || resp == nil || resp.Request == nil || resp.Request.URL == nil ||
		resp.Request.Method != http.MethodPost {
		return "", false
	}
	u := resp.Request.URL
	if u.Scheme != "https" || (u.Host != "fast.qianxing.pro" && u.Host != "qianxing.pro") ||
		u.User != nil || u.Opaque != "" || u.EscapedPath() != path ||
		(path != "/v1/responses" && path != "/v1/messages" && path != "/v1/chat/completions") {
		return "", false
	}
	return qianxingHeaderID(resp, credential, gemini)
}

func NanoResponseID(resp *http.Response, source, credential string) (string, bool) {
	if (source != "nano-banana-2" && source != "nano-banana-pro" && source != "nano-banana-3") || resp == nil || resp.Request == nil || resp.Request.Method != "POST" || resp.Request.URL == nil || resp.Request.URL.String() != types.QianxingGeminiOrigin+"/v1beta/models/"+source+":generateContent" {
		return "", true
	}
	return qianxingHeaderID(resp, credential, true)
}

func qianxingHeaderID(resp *http.Response, credential string, requireOne bool) (id string, invalid bool) {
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
	if requireOne && !seenOneAPI {
		return "", true
	}
	return id, false
}
