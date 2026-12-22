package service

import (
	"context"
	"encoding/json"
	"regexp"

	"github.com/QuantumNous/new-api/model"
)

type workbenchUpstreamErrorKey struct{}

type workbenchUpstreamError struct {
	status   int
	metadata model.ZTAPIWorkbenchUpstreamError
}

func WithZTAPIWorkbenchUpstreamError(ctx context.Context) context.Context {
	return context.WithValue(ctx, workbenchUpstreamErrorKey{}, &workbenchUpstreamError{})
}

func ZTAPIWorkbenchUpstreamError(ctx context.Context) (int, model.ZTAPIWorkbenchUpstreamError) {
	if capture, ok := ctx.Value(workbenchUpstreamErrorKey{}).(*workbenchUpstreamError); ok {
		return capture.status, capture.metadata
	}
	return 0, model.ZTAPIWorkbenchUpstreamError{}
}

func workbenchErrorCapture(ctx context.Context, status int) *workbenchUpstreamError {
	capture, _ := ctx.Value(workbenchUpstreamErrorKey{}).(*workbenchUpstreamError)
	if capture == nil || status < 400 || status > 599 {
		return nil
	}
	capture.status = status
	capture.metadata = model.ZTAPIWorkbenchUpstreamError{Status: status, Category: "body_unavailable"}
	return capture
}

var workbenchErrorParam = regexp.MustCompile(`^(?:input|messages|tools|tool_choice|reasoning|reasoning_content|reasoning_effort|thinking|output_config|system|store|stream|instructions|model|previous_response_id|max_output_tokens|max_tokens|parallel_tool_calls|call_id|tool_call_id|function_call|function_call_output)(?:\[[0-9]{1,4}\]|\.[0-9]{1,4}|\.(?:type|role|content|text|name|arguments|output|id|function|function_call|function_call_output|call_id|tool_call_id|tool_calls|tool_use_id|reasoning|reasoning_content|thinking|redacted_thinking|signature|data|budget_tokens|effort|parameters|input_schema|image_url|source|media_type|detail|strict))*$`)

// Provider values are untrusted, even under structured field names.
func workbenchErrorLabel(raw json.RawMessage) string {
	var label string
	if json.Unmarshal(raw, &label) != nil {
		return ""
	}
	switch label {
	case "invalid_request_error", "invalid_request", "bad_request", "invalid_parameter",
		"missing_required_parameter", "unsupported_parameter", "unknown_parameter", "invalid_value",
		"unsupported_value", "invalid_type", "invalid_tool_call", "invalid_function_call",
		"tool_use_error", "unsupported_tool", "unsupported_operation", "context_length_exceeded",
		"authentication_error", "permission_error", "not_found", "rate_limit_error",
		"rate_limit_exceeded", "model_not_found", "model_not_granted", "insufficient_quota",
		"validation_error", "invalid_argument", "invalid_json", "invalid_messages", "invalid_thinking",
		"invalid_signature", "invalid_image", "api_error", "overloaded_error", "internal_server_error",
		"server_error", "service_unavailable", "request_too_large", "unprocessable_entity":
		return label
	}
	return ""
}

func (capture *workbenchUpstreamError) read(body []byte) {
	capture.metadata = model.ZTAPIWorkbenchUpstreamError{Status: capture.status, Category: "unclassified"}
	if len(body) > 32<<10 {
		capture.metadata.Category = "body_too_large"
		return
	}
	var response struct {
		Error struct {
			Type  json.RawMessage `json:"type"`
			Code  json.RawMessage `json:"code"`
			Param json.RawMessage `json:"param"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &response) != nil {
		capture.metadata.Category = "invalid_error_json"
		return
	}
	capture.metadata.Type = workbenchErrorLabel(response.Error.Type)
	capture.metadata.Code = workbenchErrorLabel(response.Error.Code)
	var param string
	if json.Unmarshal(response.Error.Param, &param) == nil && len(param) <= 96 && workbenchErrorParam.MatchString(param) {
		capture.metadata.Param = param
	}
	if capture.metadata.Type != "" || capture.metadata.Code != "" || capture.metadata.Param != "" {
		capture.metadata.Category = "structured_error"
	}
}
