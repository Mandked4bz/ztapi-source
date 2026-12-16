package dto

import "encoding/json"

const (
	ResponsesCodexMetadata   = "codex.response.metadata"
	ResponsesWebsocketTiming = "responsesapi.websocket_timing"
)

// ValidResponsesVendorTelemetry checks the envelope of the observed diagnostic
// events. Callers reject duplicate keys before using this result. These events
// never establish a response ID or provide usage, errors, or a terminal state.
func ValidResponsesVendorTelemetry(kind string, obj map[string]json.RawMessage, responseID string) bool {
	if obj == nil || obj["id"] != nil || obj["response"] != nil || obj["error"] != nil ||
		obj["usage"] != nil || !matchesOptionalResponsesTelemetryID(obj["response_id"], responseID) {
		return false
	}
	switch kind {
	case ResponsesCodexMetadata:
		// Codex sends connection metadata before response.created.
		return true
	case ResponsesWebsocketTiming:
		if responseID == "" {
			return false
		}
		if obj["timing_metrics"] == nil {
			return true
		}
		var timing map[string]json.RawMessage
		return json.Unmarshal(obj["timing_metrics"], &timing) == nil && timing != nil &&
			timing["error"] == nil && timing["usage"] == nil &&
			matchesOptionalResponsesTelemetryID(timing["response_id"], responseID)
	default:
		return false
	}
}

func matchesOptionalResponsesTelemetryID(raw json.RawMessage, responseID string) bool {
	if raw == nil {
		return true
	}
	var id string
	return responseID != "" && json.Unmarshal(raw, &id) == nil && id == responseID
}
