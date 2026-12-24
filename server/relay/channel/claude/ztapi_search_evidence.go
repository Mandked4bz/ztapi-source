package claude

import (
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

// Keep this signal independent of the OpenAI usage integrity flag. Inspect
// the native frame before the general numeric redactor drops server_tool_use.
func captureQianxingSearchEvidence(info *relaycommon.RelayInfo, raw string) {
	if info == nil || info.ZTAPIMetering == nil || info.ZTAPIMetering.QianxingNoToolsWireSHA256 == "" {
		return
	}
	e := info.ZTAPIMetering
	var usage map[string]json.RawMessage
	if len(raw) > 65536 || common.RejectDuplicateJsonObjectMembers(strings.NewReader(raw)) != nil || json.Unmarshal([]byte(raw), &usage) != nil || usage == nil {
		e.QianxingNoToolsWireSHA256 = ""
		return
	}
	for k, v := range usage {
		switch k {
		case "input_tokens", "output_tokens", "cache_read_input_tokens", "cache_creation_input_tokens":
			var n *int64
			if json.Unmarshal(v, &n) != nil || n == nil || *n < 0 {
				e.QianxingNoToolsWireSHA256 = ""
				return
			}
		case "cache_creation", "output_tokens_details":
			var obj map[string]int64
			if json.Unmarshal(v, &obj) != nil {
				e.QianxingNoToolsWireSHA256 = ""
				return
			}
			for field, n := range obj {
				if n < 0 || !(k == "cache_creation" && (field == "ephemeral_5m_input_tokens" || field == "ephemeral_1h_input_tokens") || k == "output_tokens_details" && field == "thinking_tokens") {
					e.QianxingNoToolsWireSHA256 = ""
					return
				}
			}
		case "server_tool_use":
			var tool map[string]int64
			if json.Unmarshal(v, &tool) != nil || len(tool) != 1 {
				e.QianxingNoToolsWireSHA256 = ""
				return
			}
			n, ok := tool["web_search_requests"]
			if !ok || n < e.QianxingSearchCalls || n > 2 {
				e.QianxingNoToolsWireSHA256 = ""
				return
			}
			e.QianxingSearchCalls = n
		case "service_tier", "inference_geo":
			var s string
			if json.Unmarshal(v, &s) != nil || (k == "service_tier" && s != "" && s != "standard" && s != "default") || (k == "inference_geo" && s != "" && s != "global" && s != "not_available") {
				e.QianxingNoToolsWireSHA256 = ""
				return
			}
		default:
			e.QianxingNoToolsWireSHA256 = ""
			return
		}
	}
}
