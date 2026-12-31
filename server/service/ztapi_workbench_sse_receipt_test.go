package service

import (
	"bufio"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

const workbenchResponsesCompleted = "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_fixture\",\"status\":\"completed\"}}\n\n"
const workbenchResponsesPrelude = "data: {\"type\":\"response.queued\",\"response\":{\"id\":\"resp_fixture\",\"status\":\"queued\"}}\n\n" +
	"data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_fixture\"}}\n\n" +
	"data: {\"type\":\"response.metadata\",\"response\":{\"id\":\"resp_fixture\"},\"metadata\":{\"fixture\":true}}\n\n"

type workbenchTailSignal struct {
	io.ReadCloser
	once sync.Once
	seen chan struct{}
}

func (r *workbenchTailSignal) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	if n > 0 {
		r.once.Do(func() { close(r.seen) })
	}
	return n, err
}

func TestZTAPIWorkbenchHTTP2ReceiptSurvivesLocalCloseInPartialTail(t *testing.T) {
	for _, tail := range []string{": partial keepalive", "data: [DO", "data: [DONE]\n: partial keepalive"} {
		t.Run(tail, func(t *testing.T) {
			const prefix = workbenchResponsesPrelude + workbenchResponsesCompleted
			sendTail := make(chan struct{})
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, prefix)
				w.(http.Flusher).Flush()
				select {
				case <-sendTail:
					_, _ = io.WriteString(w, tail)
					w.(http.Flusher).Flush()
				case <-r.Context().Done():
					return
				}
				<-r.Context().Done()
			}))
			server.EnableHTTP2 = true
			server.StartTLS()
			defer server.Close()
			resp, err := server.Client().Get(server.URL)
			require.NoError(t, err)
			defer resp.Body.Close()
			require.Equal(t, 2, resp.ProtoMajor)

			s := &workbenchSSEReceipt{ReadCloser: resp.Body, reader: bufio.NewReader(resp.Body), path: "/v1/responses"}
			out := make([]byte, len(prefix))
			_, err = io.ReadFull(s, out)
			require.NoError(t, err)
			require.Equal(t, prefix, string(out))

			tailReads := &workbenchTailSignal{ReadCloser: resp.Body, seen: make(chan struct{})}
			s.reader.Reset(tailReads)
			errs := make(chan error, 1)
			close(sendTail)
			go func() {
				_, err := s.Read(make([]byte, 1024))
				errs <- err
			}()
			select {
			case <-tailReads.seen:
			case <-time.After(3 * time.Second):
				t.Fatal("HTTP/2 reader did not receive partial tail")
			}
			require.NoError(t, s.Close())
			select {
			case err := <-errs:
				require.ErrorIs(t, err, io.EOF)
			case <-time.After(3 * time.Second):
				t.Fatal("local close did not unblock HTTP/2 read")
			}
			require.True(t, s.stopped)
			require.False(t, s.invalid)
			require.Equal(t, "resp_fixture", s.id)
			require.Empty(t, s.line)
			require.Empty(t, s.data)
		})
	}
}

func TestZTAPIWorkbenchReceiptRejectsTruncationAndMalformedTail(t *testing.T) {
	for _, tc := range []struct {
		name, prefix, tail string
		local              bool
		err                error
	}{
		{"close before complete", workbenchResponsesPrelude, "", true, io.ErrClosedPipe},
		{"remote close after complete", workbenchResponsesPrelude + workbenchResponsesCompleted, "", false, errors.New("http2: response body closed")},
		{"real truncation despite local close", workbenchResponsesPrelude + workbenchResponsesCompleted, "", true, io.ErrUnexpectedEOF},
		{"partial unexpected payload", workbenchResponsesPrelude + workbenchResponsesCompleted, "data: {\"type\":", true, io.ErrClosedPipe},
		{"duplicate complete", workbenchResponsesPrelude + workbenchResponsesCompleted + workbenchResponsesCompleted, "", true, io.ErrClosedPipe},
		{"metadata with conflicting ID", workbenchResponsesPrelude + "data: {\"type\":\"response.metadata\",\"response_id\":\"resp_other\"}\n\n", "", true, io.ErrClosedPipe},
		{"incomplete terminal frame", workbenchResponsesPrelude + strings.TrimSuffix(workbenchResponsesCompleted, "\n"), "", true, io.ErrClosedPipe},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := io.NopCloser(strings.NewReader(tc.prefix))
			s := &workbenchSSEReceipt{ReadCloser: body, reader: bufio.NewReader(body), path: "/v1/responses"}
			_, _ = io.ReadAll(s)
			if tc.local {
				require.NoError(t, s.Close())
			}
			s.observe([]byte(tc.tail), tc.err)
			require.True(t, s.invalid)
		})
	}
}

func TestZTAPIWorkbenchProtocolReceiptVariants(t *testing.T) {
	for _, reason := range []string{"max_tokens", "pause_turn", "refusal", "model_context_window_exceeded", "unknown"} {
		t.Run("messages/"+reason, func(t *testing.T) {
			s := &workbenchSSEReceipt{path: "/v1/messages"}
			require.True(t, s.frame("message_start", []byte(`{"type":"message_start","message":{"type":"message","id":"msg_fixture"}}`), false))
			require.True(t, s.frame("ping", []byte(`{"type":"ping"}`), false))
			for _, block := range []string{"thinking", "redacted_thinking", "server_tool_use"} {
				require.True(t, s.frame("content_block_start", []byte(`{"type":"content_block_start","content_block":{"type":"`+block+`"}}`), false))
			}
			ok := s.frame("message_delta", []byte(`{"type":"message_delta","delta":{"stop_reason":"`+reason+`"}}`), false)
			require.Equal(t, reason != "unknown", ok)
			require.Equal(t, ok, s.frame("message_stop", []byte(`{"type":"message_stop"}`), false))
		})
	}
	for _, id := range []string{"msg_test", "cmpl-test", "req_test", "550e8400-e29b-41d4-a716-446655440000", "20261216", "sk-test"} {
		t.Run("chat/"+id, func(t *testing.T) {
			s := &workbenchSSEReceipt{path: "/v1/chat/completions"}
			choice := []byte(`{"object":"chat.completion.chunk","id":"` + id + `","choices":[{"finish_reason":"length"}]}`)
			require.Equal(t, id != "sk-test", s.frame("", choice, false))
			if id == "sk-test" {
				return
			}
			require.False(t, s.frame("", []byte(`{"object":"chat.completion.chunk","id":"`+id+`","choices":null}`), false))
			require.True(t, s.frame("", []byte(`{"object":"chat.completion.chunk","id":"`+id+`","choices":null,"usage":{"prompt_tokens":4,"completion_tokens":2,"total_tokens":6}}`), false))
			require.False(t, s.frame("", []byte(`{"object":"chat.completion.chunk","id":"req_conflict","choices":[]}`), false))
			require.True(t, s.frame("", []byte("[DONE]"), false))
		})
	}
}

func TestZTAPIWorkbenchVendorTelemetryCannotBecomeReceipt(t *testing.T) {
	const meta = "codex.response.metadata"
	const timing = "responsesapi.websocket_timing"
	for _, tc := range []struct {
		name, path, id, event, body string
		transportID, stopped, ok    bool
	}{
		{"pre-created", "/v1/responses", "", meta, `{"type":"codex.response.metadata","headers":{"x-models-etag":"fixture"}}`, false, false, true},
		{"correct timing", "/v1/responses", "resp_fixture", timing, `{"type":"responsesapi.websocket_timing","timing_metrics":{"response_id":"resp_fixture"}}`, false, false, true},
		{"missing timing ID", "/v1/responses", "resp_fixture", timing, `{"type":"responsesapi.websocket_timing","timing_metrics":{"timing_scope":"logical_turn"}}`, false, false, true},
		{"before timing ID", "/v1/responses", "", timing, `{"type":"responsesapi.websocket_timing","timing_metrics":{"response_id":"resp_fixture"}}`, false, false, true},
		{"mismatched timing ID", "/v1/responses", "resp_fixture", timing, `{"type":"responsesapi.websocket_timing","timing_metrics":{"response_id":"resp_other"}}`, false, false, true},
		{"duplicate timing ID", "/v1/responses", "resp_fixture", timing, `{"type":"responsesapi.websocket_timing","timing_metrics":{"response_id":"resp_other","response_id":"resp_fixture"}}`, false, false, false},
		{"not usage", "/v1/responses", "resp_fixture", timing, `{"type":"responsesapi.websocket_timing","usage":{"input_tokens":3}}`, false, false, false},
		{"not error", "/v1/responses", "", meta, `{"type":"codex.response.metadata","error":{"code":"upstream_error"}}`, false, false, false},
		{"diagnostic wrapper", "/v1/responses", "", meta, `{"type":"codex.response.metadata","response":{"id":"resp_fixture"}}`, false, false, true},
		{"rewritten diagnostics", model.ZTAPIWorkbenchHubResponsesPath, "", "message", `{"type":"responsesapi.websocket_timing","id":"diag","response_id":"resp_other","usage":null,"error":null,"timing_metrics":{"response_id":"resp_inner","usage":null,"error":null}}`, false, false, true},
		{"nested usage", "/v1/responses", "", meta, `{"type":"codex.response.metadata","response":{"usage":{}}}`, false, false, false},
		{"nested error", "/v1/responses", "", timing, `{"type":"responsesapi.websocket_timing","timing_metrics":{"error":false}}`, false, false, false},
		{"real terminal mismatch", "/v1/responses", "resp_fixture", "response.completed", `{"type":"response.completed","response":{"id":"resp_other","status":"completed"}}`, false, false, false},
		{"not prefix", "/v1/responses", "resp_fixture", "codex.response.failed", `{"type":"codex.response.failed"}`, false, false, false},
		{"not mislabeled", "/v1/responses", "", "response.failed", `{"type":"codex.response.metadata"}`, false, false, false},
		{"not transport ID", "/v1/responses", "", meta, `{"type":"codex.response.metadata"}`, true, false, false},
		{"not after terminal", "/v1/responses", "resp_fixture", timing, `{"type":"responsesapi.websocket_timing"}`, false, true, false},
		{"not messages", "/v1/messages", "", meta, `{"type":"codex.response.metadata"}`, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &workbenchSSEReceipt{path: tc.path, id: tc.id, stopped: tc.stopped}
			require.Equal(t, tc.ok, s.frame(tc.event, []byte(tc.body), tc.transportID))
			require.Equal(t, tc.id, s.id)
			require.Equal(t, tc.stopped, s.stopped)
		})
	}
}
