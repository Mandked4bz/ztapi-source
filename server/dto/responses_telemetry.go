package dto

import (
	"bytes"
	"encoding/json"
)

const (
	ResponsesCodexMetadata   = "codex.response.metadata"
	ResponsesWebsocketTiming = "responsesapi.websocket_timing"
)

// ValidResponsesVendorTelemetry is only for decoded, duplicate-free SSE
// objects. Proxies can rewrite business IDs without rewriting diagnostics.
// No telemetry ID is evidence of a response, usage or completion.
func ValidResponsesVendorTelemetry(kind string, obj map[string]json.RawMessage) bool {
	if obj == nil || (kind != ResponsesCodexMetadata && kind != ResponsesWebsocketTiming) {
		return false
	}
	for key, raw := range obj {
		value := bytes.TrimSpace(raw)
		if bytes.Equal(value, []byte("null")) {
			continue
		}
		if key == "usage" || key == "error" || len(value) == 0 {
			return false
		}
		if (key == "timing_metrics" || key == "response") && value[0] != '{' {
			return false
		}
		if value[0] == '{' || value[0] == '[' {
			var nested any
			decoder := json.NewDecoder(bytes.NewReader(value))
			decoder.UseNumber()
			if decoder.Decode(&nested) != nil || telemetryContainsEvidence(nested) {
				return false
			}
		}
	}
	return true
}

func telemetryContainsEvidence(value any) bool {
	switch v := value.(type) {
	case map[string]any:
		if v["usage"] != nil || v["error"] != nil {
			return true
		}
		for _, child := range v {
			if telemetryContainsEvidence(child) {
				return true
			}
		}
	case []any:
		for _, child := range v {
			if telemetryContainsEvidence(child) {
				return true
			}
		}
	}
	return false
}
