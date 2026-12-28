package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const workbenchStreamHeader = "X-ZTAPI-Workbench-Stream"
const workbenchStreamProtocol = "provisional-v1"
const workbenchResponseLimit = service.ZTAPIWorkbenchStreamMaxBytes

var errWorkbenchStream = errors.New("workbench stream invalid or interrupted")

// The hold header identifies the attempt, not a settlement. Only the terminal
// event released by finish proves durable settlement.
type workbenchProvisionalStream struct {
	mu            sync.Mutex
	writer        gin.ResponseWriter
	ctx           context.Context
	hold          string
	terminal      string
	pending       []byte
	receipt       []byte
	scanned       int
	lineStart     int
	total         int
	started       bool
	invalid       bool
	closed        bool
	done          bool
	trialDelivery bool
}

func newWorkbenchProvisionalStream(w gin.ResponseWriter, ctx context.Context, hold, terminal string) *workbenchProvisionalStream {
	return &workbenchProvisionalStream{writer: w, ctx: ctx, hold: hold, terminal: terminal}
}

func (s *workbenchProvisionalStream) size() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.total
}

func (s *workbenchProvisionalStream) consume(data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.invalid || len(data) > workbenchResponseLimit-s.total {
		s.invalid = true
		return errWorkbenchStream
	}
	s.total += len(data)
	if s.ctx.Err() != nil {
		// The existing relay may drain a disconnect for receipt reconciliation.
		// Do not turn a transport disconnect into a fresh retry or a write.
		return nil
	}
	s.pending = append(s.pending, data...)
	for s.scanned < len(s.pending) {
		next := bytes.IndexByte(s.pending[s.scanned:], '\n')
		if next < 0 {
			s.scanned = len(s.pending)
			break
		}
		end := s.scanned + next
		line := bytes.TrimSuffix(s.pending[s.lineStart:end], []byte("\r"))
		s.lineStart, s.scanned = end+1, end+1
		if len(line) != 0 {
			continue
		}
		if err := s.frame(s.pending[:end+1]); err != nil {
			s.invalid = true
			return err
		}
		s.pending = s.pending[end+1:]
		s.scanned, s.lineStart = 0, 0
	}
	if len(s.pending) == 0 {
		s.pending = nil
	}
	return nil
}

func workbenchEventName(name string) bool {
	if name == "" || len(name) > 100 {
		return false
	}
	for _, ch := range name {
		if (ch < 'a' || ch > 'z') && (ch < '0' || ch > '9') && ch != '.' && ch != '_' {
			return false
		}
	}
	return true
}

func workbenchStreamTerminal(event, expected string, response json.RawMessage) (terminal, valid bool) {
	switch event {
	case "error", "response.failed", "response.error":
		return false, false
	case "response.incomplete":
		var body dto.OpenAIResponsesResponse
		ok := expected == "response.completed" && json.Unmarshal(response, &body) == nil && body.IsMeteredTruncation()
		return ok, ok
	default:
		return event == expected, true
	}
}

func (s *workbenchProvisionalStream) frame(raw []byte) error {
	var event string
	var data []byte
	for _, line := range bytes.Split(raw, []byte("\n")) {
		line = bytes.TrimSuffix(line, []byte("\r"))
		if len(line) == 0 || line[0] == ':' {
			continue
		}
		field, value, ok := bytes.Cut(line, []byte(":"))
		if !ok {
			return errWorkbenchStream
		}
		value = bytes.TrimPrefix(value, []byte(" "))
		switch string(field) {
		case "event":
			if event != "" || !workbenchEventName(string(value)) {
				return errWorkbenchStream
			}
			event = string(value)
		case "data":
			if data != nil {
				data = append(data, '\n')
			}
			data = append(data, value...)
		default:
			return errWorkbenchStream
		}
	}
	if event == "" && len(data) == 0 {
		if s.started && s.receipt == nil && bytes.Equal(raw, []byte(": PING\n\n")) {
			return s.emit(raw)
		}
		return nil // Don't commit HTTP 200 on a keepalive before supplier admission.
	}
	if event == "" && string(data) == "[DONE]" && s.receipt != nil && !s.done {
		s.done = true
		return nil // Only the verified protocol terminal is emitted to the client.
	}
	var envelope struct {
		Type     string          `json:"type"`
		Response json.RawMessage `json:"response"`
	}
	if event == "" || s.receipt != nil || json.Unmarshal(data, &envelope) != nil || envelope.Type != event {
		return errWorkbenchStream
	}
	terminal, valid := workbenchStreamTerminal(event, s.terminal, envelope.Response)
	if !valid {
		return errWorkbenchStream
	}
	if terminal {
		// Keep the exact audited frame, but never send it in the upstream loop.
		s.receipt = append([]byte(nil), raw...)
		return nil
	}
	return s.emit(raw)
}

// Gin's Flush drops transport errors. Prefer net/http's FlushError after
// a successful write; keep the usual flusher path for test/legacy writers.
func flushWorkbenchWrite(w gin.ResponseWriter) bool {
	if outer, ok := w.(interface{ Unwrap() http.ResponseWriter }); ok {
		if f, ok := outer.Unwrap().(interface{ FlushError() error }); ok {
			return f.FlushError() == nil
		}
	}
	w.Flush()
	return true
}

func (s *workbenchProvisionalStream) emit(raw []byte) error {
	if s.ctx.Err() != nil {
		return nil
	}
	if !s.started {
		h := s.writer.Header()
		h.Del("Content-Length")
		h.Set("Content-Type", "text/event-stream")
		h.Set("Cache-Control", "no-store")
		h.Set("X-Accel-Buffering", "no")
		h.Set("X-ZTAPI-Budget-Hold", s.hold)
		h.Set(workbenchStreamHeader, workbenchStreamProtocol)
		s.writer.WriteHeader(http.StatusOK)
		s.started = true
	}
	if n, err := s.writer.Write(raw); err != nil || n != len(raw) {
		return errWorkbenchStream
	}
	if !s.trialDelivery {
		s.writer.Flush()
	} else if !flushWorkbenchWrite(s.writer) {
		return errWorkbenchStream
	}
	return nil
}

func (s *workbenchProvisionalStream) finish(settled func() bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.closed = true
	if !s.started || s.invalid || s.receipt == nil || s.ctx.Err() != nil {
		return false
	}
	if len(bytes.TrimSpace(s.pending)) != 0 || !settled() || s.ctx.Err() != nil {
		return false
	}
	return s.emit(s.receipt) == nil
}
