package service

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

const workbenchReceiptStreamLimit = 8 * 1024 * 1024

var workbenchSSEIDSuffix = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

// Observe complete supplier frames without rewriting their response bytes.
// In particular, a client-facing ID made by a protocol adapter cannot be
// used as supplier evidence.
type workbenchSSEReceipt struct {
	io.ReadCloser
	reader                            *bufio.Reader
	output                            []byte
	readErr                           error
	closeOnce                         sync.Once
	closeErr                          error
	mu                                sync.Mutex
	path, credential                  string
	id, event                         string
	line, data                        []byte
	total                             int
	invalid, stopped, done, sawFinish bool
	transportID, eof                  bool
	localTerminalClose                bool
	responsesCreated, responsesQueued bool
}

func (s *workbenchSSEReceipt) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.localTerminalClose = (s.path == "/v1/responses" || s.path == model.ZTAPIWorkbenchHubResponsesPath) &&
			s.stopped && s.id != "" && !s.invalid
		s.mu.Unlock()
		// Read may be blocked in the transport; never hold the observer lock here.
		s.closeErr = s.ReadCloser.Close()
	})
	return s.closeErr
}

func (s *workbenchSSEReceipt) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if len(s.output) == 0 && s.readErr == nil {
		s.mu.Lock()
		invalid := s.invalid
		s.mu.Unlock()
		if invalid {
			return s.reader.Read(p)
		}
		// The relay scanner may stop at a terminal data line. Wait for its
		// frame's blank line, which may arrive in a separate transport read.
		for {
			fragment, err := s.reader.ReadSlice('\n')
			s.output = append(s.output, fragment...)
			if err != bufio.ErrBufferFull {
				s.readErr = err
			}
			if s.observe(fragment, err) && !s.awaitMessagesEOF() {
				break
			}
		}
	}
	if n := copy(p, s.output); n > 0 {
		s.output = s.output[n:]
		return n, nil
	}
	return 0, s.readErr
}

func (s *workbenchSSEReceipt) awaitMessagesEOF() bool {
	if s.path != model.ZTAPIWorkbenchMessagesPath || s.readErr != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// The native relay stops at message_stop. Validate trailing keepalives
	// and reject a later payload or duplicate stop before exposing that line.
	return s.stopped && !s.invalid
}

func (s *workbenchSSEReceipt) observe(fragment []byte, err error) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.eof = err == io.EOF
	if len(fragment) > workbenchReceiptStreamLimit-s.total {
		s.invalid = true
		return true
	}
	if err != nil && err != io.EOF && err != bufio.ErrBufferFull {
		if s.discardLocallyClosedTail(fragment, err) {
			s.line, s.data, s.output = nil, nil, nil
			s.readErr = io.EOF
		} else {
			s.invalid = true
		}
		return true
	}
	s.total += len(fragment)
	line, complete := bytes.CutSuffix(fragment, []byte("\n"))
	s.line = append(s.line, line...)
	if !complete {
		return err != bufio.ErrBufferFull
	}
	line = bytes.TrimSuffix(s.line, []byte("\r"))
	s.invalid = !s.readLine(line)
	s.line = s.line[:0]
	return len(line) == 0 || s.invalid
}

// Only a local, post-terminal close can cut a legal Responses tail short.
// Messages still require a real EOF, and a malformed frame is never forgiven.
func (s *workbenchSSEReceipt) discardLocallyClosedTail(fragment []byte, err error) bool {
	if !s.localTerminalClose || s.invalid || s.event != "" || s.transportID ||
		(!errors.Is(err, io.ErrClosedPipe) && !errors.Is(err, http.ErrBodyReadAfterClose) &&
			err.Error() != "http2: response body closed") {
		return false
	}
	tail := bytes.TrimSuffix(append(s.line, fragment...), []byte("\r"))
	if bytes.ContainsRune(tail, '\n') {
		return false
	}
	if len(s.data) != 0 && (s.done || !bytes.Equal(s.data, []byte("[DONE]"))) {
		return false
	}
	if len(bytes.TrimSpace(tail)) == 0 || bytes.HasPrefix(tail, []byte(":")) {
		return true
	}
	return !s.done && len(s.data) == 0 &&
		(bytes.HasPrefix([]byte("data: [DONE]"), tail) || bytes.HasPrefix([]byte("data:[DONE]"), tail))
}

func (s *workbenchSSEReceipt) readLine(line []byte) bool {
	if len(line) == 0 {
		event, data, transportID := s.event, s.data, s.transportID
		s.event, s.data, s.transportID = "", s.data[:0], false
		if len(data) == 0 {
			return event == "" || s.path == model.ZTAPIWorkbenchMessagesPath && event == "ping" && !transportID
		}
		return s.frame(event, data, transportID)
	}
	if line[0] == ':' {
		return true
	}
	field, value, ok := bytes.Cut(line, []byte(":"))
	if !ok {
		return false
	}
	value = bytes.TrimPrefix(value, []byte(" "))
	switch string(field) {
	case "event":
		if s.event != "" || len(value) == 0 || len(value) > 100 {
			return false
		}
		s.event = string(value)
	case "data":
		if len(value) == 0 {
			return false
		}
		if len(s.data) > 0 {
			s.data = append(s.data, '\n')
		}
		s.data = append(s.data, value...)
	case "id":
		s.transportID = true // Not a supplier request identity.
	case "retry":
	default:
		return false
	}
	return true
}

func (s *workbenchSSEReceipt) bindID(id string, prefixes ...string) bool {
	matched := len(prefixes) == 0
	for _, prefix := range prefixes {
		if suffix, ok := strings.CutPrefix(id, prefix); ok && workbenchSSEIDSuffix.MatchString(suffix) {
			matched = true
			break
		}
	}
	lower := strings.ToLower(id)
	if !matched || len(id) > 200 || strings.HasPrefix(lower, "sk-") ||
		strings.HasPrefix(lower, "sk_") || strings.HasPrefix(lower, "bearer") ||
		!safeUpstreamRequestID(id) || s.credential != "" && strings.Contains(id, s.credential) ||
		s.id != "" && s.id != id {
		return false
	}
	s.id = id
	return true
}

func (s *workbenchSSEReceipt) frame(event string, data []byte, transportID bool) bool {
	chat := s.path == model.ZTAPIWorkbenchChatPath || s.path == model.ZTAPIWorkbenchHubChatPath
	if event == "" && bytes.Equal(data, []byte("[DONE]")) {
		if s.path == model.ZTAPIWorkbenchMessagesPath || s.done || !(s.stopped || chat && s.id != "" && s.sawFinish) {
			return false
		}
		s.done, s.stopped = true, true
		return true
	}
	var obj map[string]json.RawMessage
	if !utf8.Valid(data) || !workbenchImageWireDepthOK(data) ||
		common.RejectDuplicateJsonObjectMembers(bytes.NewReader(data)) != nil ||
		common.Unmarshal(data, &obj) != nil || obj == nil ||
		(obj["error"] != nil && !bytes.Equal(obj["error"], []byte("null"))) {
		return false
	}
	kind := workbenchImageString(obj["type"])
	if s.path == model.ZTAPIWorkbenchMessagesPath && kind == "ping" {
		return !transportID && (event == "" || event == "ping") && len(obj) == 1
	}
	if kind == dto.ResponsesCodexMetadata || kind == dto.ResponsesWebsocketTiming {
		return (s.path == "/v1/responses" || s.path == model.ZTAPIWorkbenchHubResponsesPath) &&
			!transportID && !s.stopped && (event == "" || event == kind || event == "message") &&
			dto.ValidResponsesVendorTelemetry(kind, obj)
	}
	if kind == "response.keepalive" && (s.path == "/v1/responses" || s.path == model.ZTAPIWorkbenchHubResponsesPath) {
		return !transportID && !s.stopped && (event == "" || event == kind) &&
			obj["id"] == nil && obj["response"] == nil && obj["usage"] == nil &&
			(obj["response_id"] == nil || s.id != "" && workbenchImageString(obj["response_id"]) == s.id)
	}
	if s.stopped {
		return false
	}
	if chat {
		var choices []struct {
			FinishReason string `json:"finish_reason"`
		}
		if event != "" || workbenchImageString(obj["object"]) != "chat.completion.chunk" ||
			common.Unmarshal(obj["choices"], &choices) != nil ||
			!s.bindID(workbenchImageString(obj["id"])) {
			return false
		}
		if choices == nil {
			var usage map[string]json.RawMessage
			// Only an explicit post-finish usage frame may omit choices.
			return s.sawFinish && bytes.Equal(obj["choices"], []byte("null")) &&
				common.Unmarshal(obj["usage"], &usage) == nil && len(usage) > 0
		}
		for _, choice := range choices {
			switch choice.FinishReason {
			case "":
			case "stop", "tool_calls", "function_call", "length", "content_filter":
				s.sawFinish = true
			default:
				return false
			}
		}
		return true
	}
	if kind == "" || event != "" && event != kind || obj["id"] != nil {
		return false
	}
	if s.path == model.ZTAPIWorkbenchMessagesPath {
		switch kind {
		case "message_start":
			var message map[string]json.RawMessage
			return s.id == "" && common.Unmarshal(obj["message"], &message) == nil &&
				workbenchImageString(message["type"]) == "message" &&
				s.bindID(workbenchImageString(message["id"]), "msg_") &&
				(obj["message_id"] == nil || workbenchImageString(obj["message_id"]) == s.id)
		case "message_delta", "message_stop", "content_block_start", "content_block_delta", "content_block_stop":
			if s.id == "" || obj["message"] != nil || obj["message_id"] != nil && workbenchImageString(obj["message_id"]) != s.id {
				return false
			}
			if kind == "message_delta" {
				var delta map[string]json.RawMessage
				if common.Unmarshal(obj["delta"], &delta) != nil || delta == nil {
					return false
				}
				var reason string
				if raw := delta["stop_reason"]; len(raw) > 0 && common.Unmarshal(raw, &reason) != nil {
					return false
				}
				switch reason {
				case "":
				case "end_turn", "tool_use", "stop_sequence", "max_tokens", "pause_turn", "refusal", "model_context_window_exceeded":
					s.sawFinish = true
				default:
					return false
				}
			}
			if kind == "message_stop" {
				s.stopped = s.sawFinish
				return s.stopped
			}
			return true
		}
		return false
	}
	switch kind {
	case "response.queued", "response.created", "response.in_progress", "response.completed", "response.incomplete":
		var response map[string]json.RawMessage
		if s.id == "" && kind != "response.created" && kind != "response.queued" ||
			common.Unmarshal(obj["response"], &response) != nil ||
			!s.bindID(workbenchImageString(response["id"]), "resp_") ||
			obj["response_id"] != nil && workbenchImageString(obj["response_id"]) != s.id ||
			response["error"] != nil && !bytes.Equal(response["error"], []byte("null")) {
			return false
		}
		switch kind {
		case "response.queued":
			if s.responsesQueued {
				return false
			}
			s.responsesQueued = true
		case "response.created":
			if s.responsesCreated {
				return false
			}
			s.responsesCreated = true
		case "response.completed":
			s.stopped = workbenchImageString(response["status"]) == "completed"
			return s.stopped
		case "response.incomplete":
			var body dto.OpenAIResponsesResponse
			s.stopped = common.Unmarshal(obj["response"], &body) == nil && body.IsMeteredTruncation()
			return s.stopped
		}
		return true
	case "response.metadata":
		if s.id == "" || obj["response_id"] != nil && workbenchImageString(obj["response_id"]) != s.id {
			return false
		}
		if obj["response"] == nil {
			return true
		}
		var response map[string]json.RawMessage
		return common.Unmarshal(obj["response"], &response) == nil &&
			workbenchImageString(response["id"]) == s.id &&
			(response["error"] == nil || bytes.Equal(response["error"], []byte("null")))
	case "response.failed", "response.error":
		return false
	default:
		return strings.HasPrefix(kind, "response.") && s.id != "" && obj["response"] == nil &&
			(obj["response_id"] == nil || workbenchImageString(obj["response_id"]) == s.id)
	}
}

// Called under the billing lock only after the relay validates reported usage.
func persistWorkbenchSSEReceipt(s *ztapiDurableBilling, status *relaycommon.StreamStatus) error {
	r := s.workbenchSSEReceipt
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if status == nil || !status.IsNormalEnd() || status.HasErrors() || status.EndError != nil ||
		r.invalid || !r.stopped || r.id == "" || r.event != "" || r.transportID ||
		len(r.data) != 0 || len(bytes.TrimSpace(r.line)) != 0 || r.path == model.ZTAPIWorkbenchMessagesPath && !r.eof {
		return model.ErrZTAPISettlementInvalid
	}
	return model.RecordZTAPIRequestAttemptResponse(s.row.OperationID, s.attempt.Attempt, s.attempt.ChannelID, http.StatusOK, r.id)
}
