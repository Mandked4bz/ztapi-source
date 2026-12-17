package channel

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gorilla/websocket"
)

const (
	qianxingWSOrigin      = "wss://fast.qianxing.pro/v1/responses"
	qianxingWSBeta        = "responses_websockets=2026-02-06"
	qianxingWSFrameLimit  = 8 << 20
	qianxingWSPingEvery   = 20 * time.Second
	qianxingWSPongTimeout = 50 * time.Second
	qianxingWSWriteLimit  = 8 * time.Second
)

var (
	errQianxingWSWrite = errors.New("qianxing websocket create delivery uncertain")
	errQianxingWSRead  = errors.New("qianxing websocket ended without a terminal response")
	errQianxingWSFrame = errors.New("qianxing websocket returned an invalid response event")
	qianxingWSEvent    = regexp.MustCompile(`^(response\.[a-z0-9_.]+|codex\.response\.metadata|responsesapi\.websocket_timing|error)$`)
)

type qianxingWSDial func(context.Context, http.Header) (*websocket.Conn, error)

type qianxingResponsesSocket struct {
	conn    *websocket.Conn
	payload []byte
	started bool
}

func qianxingResponsesDialer(client *http.Client) qianxingWSDial {
	dialer := websocket.Dialer{HandshakeTimeout: 8 * time.Second, TLSClientConfig: &tls.Config{
		ServerName: "fast.qianxing.pro", MinVersion: tls.VersionTLS12,
	}}
	if transport, ok := client.Transport.(*http.Transport); ok {
		// Keep the configured network dialer and trust roots, but do not
		// inherit an HTTP proxy or disabled certificate/hostname validation.
		dialer.NetDialContext = transport.DialContext
		if transport.TLSClientConfig != nil {
			dialer.TLSClientConfig.RootCAs = transport.TLSClientConfig.RootCAs
		}
	}
	return func(ctx context.Context, headers http.Header) (*websocket.Conn, error) {
		conn, resp, err := dialer.DialContext(ctx, qianxingWSOrigin, headers)
		if err != nil && resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
		return conn, err
	}
}

// A nil socket means no create was ever written; the original HTTP request
// and its body remain intact. The handshake sends only the two supplier headers.
func prepareQianxingResponsesSocket(req *http.Request, dial qianxingWSDial) *qianxingResponsesSocket {
	payload, err := qianxingResponseCreate(req)
	if err != nil {
		return nil
	}
	headers := http.Header{"Authorization": {req.Header.Get("Authorization")}}
	headers.Set("OpenAI-Beta", qianxingWSBeta)
	conn, err := dial(req.Context(), headers)
	if err != nil || conn == nil {
		return nil
	}
	return &qianxingResponsesSocket{conn: conn, payload: payload}
}

func qianxingResponseCreate(req *http.Request) ([]byte, error) {
	if req.GetBody == nil || req.ContentLength <= 0 || req.ContentLength > model.ZTAPIWorkbenchMaxImageWire {
		return nil, errQianxingWSFrame
	}
	copyBody, err := req.GetBody()
	if err != nil {
		return nil, errQianxingWSFrame
	}
	defer copyBody.Close()
	raw, err := io.ReadAll(io.LimitReader(copyBody, req.ContentLength+1))
	var fields map[string]json.RawMessage
	if err != nil || int64(len(raw)) != req.ContentLength || !utf8.Valid(raw) ||
		common.RejectDuplicateJsonObjectMembers(bytes.NewReader(raw)) != nil ||
		json.Unmarshal(raw, &fields) != nil || fields == nil ||
		!bytes.Equal(fields["stream"], []byte("true")) || !bytes.Equal(fields["store"], []byte("false")) ||
		fields["type"] != nil || fields["stream_id"] != nil || fields["background"] != nil ||
		fields["previous_response_id"] != nil {
		return nil, errQianxingWSFrame
	}
	delete(fields, "stream")
	fields["type"] = json.RawMessage(`"response.create"`)
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(fields); err != nil {
		return nil, errQianxingWSFrame
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), nil
}

func (s *qianxingResponsesSocket) closeBeforeSend() {
	if !s.started {
		_ = s.conn.Close()
	}
}

func (s *qianxingResponsesSocket) send(req *http.Request) (*http.Response, error) {
	if s.started {
		return nil, errQianxingWSWrite
	}
	s.started = true
	conn := s.conn
	ctx := req.Context()
	cancelWrite := context.AfterFunc(ctx, func() { _ = conn.Close() })
	_ = conn.SetWriteDeadline(time.Now().Add(qianxingWSWriteLimit))
	err := conn.WriteMessage(websocket.TextMessage, s.payload)
	s.payload = nil
	cancelWrite()
	if err != nil || ctx.Err() != nil {
		_ = conn.Close()
		return nil, errQianxingWSWrite
	}
	// Upgrade headers pertain to the socket, not the generation. The existing
	// SSE receipt observer must bind the generation's own response ID and usage.
	return &http.Response{StatusCode: http.StatusOK, Request: req,
		Header: http.Header{"Content-Type": {"text/event-stream"}},
		Body:   streamQianxingResponsesSocket(ctx, conn, qianxingWSPingEvery, qianxingWSPongTimeout)}, nil
}

type qianxingWSBody struct {
	reader    *io.PipeReader
	writer    *io.PipeWriter
	closeOnce sync.Once
	cancel    context.CancelFunc
	terminal  atomic.Bool
}

func (b *qianxingWSBody) Read(p []byte) (int, error) { return b.reader.Read(p) }

func (b *qianxingWSBody) Close() error {
	b.closeOnce.Do(func() {
		// Closing the read end races the scanner's next Read and can return
		// ErrClosedPipe after a good terminal. Close the producer instead.
		var err error
		if !b.terminal.Load() {
			err = context.Canceled
		}
		_ = b.writer.CloseWithError(err)
		b.cancel()
	})
	return nil
}

func streamQianxingResponsesSocket(ctx context.Context, conn *websocket.Conn, pingEvery, pongTimeout time.Duration) io.ReadCloser {
	ctx, cancel := context.WithCancel(ctx)
	reader, writer := io.Pipe()
	body := &qianxingWSBody{reader: reader, writer: writer, cancel: cancel}
	stop := context.AfterFunc(ctx, func() {
		_ = conn.Close()
		_ = writer.CloseWithError(ctx.Err())
	})
	conn.SetReadLimit(qianxingWSFrameLimit)
	_ = conn.SetReadDeadline(time.Now().Add(pongTimeout))
	var ping, pong atomic.Uint64
	conn.SetPongHandler(func(payload string) error {
		seq, err := strconv.ParseUint(payload, 10, 64)
		if err != nil || seq == 0 || seq != ping.Load() || seq <= pong.Load() {
			return nil
		}
		pong.Store(seq)
		if err := conn.SetReadDeadline(time.Now().Add(pongTimeout)); err != nil {
			return err
		}
		// Internal SSE comment resets the scanner idle timer. It cannot become
		// a model event, Redis replay frame, or billing evidence.
		_, err = io.WriteString(writer, ": upstream pong\n\n")
		return err
	})
	go func() {
		ticker := time.NewTicker(pingEvery)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				// Keep the same nonce outstanding until it is acknowledged.
				n := ping.Load()
				if n == pong.Load() {
					n = ping.Add(1)
				}
				if err := conn.WriteControl(websocket.PingMessage, strconv.AppendUint(nil, n, 10), time.Now().Add(qianxingWSWriteLimit)); err != nil {
					_ = conn.Close()
					return
				}
			}
		}
	}()
	go func() {
		defer cancel()
		defer conn.Close()
		defer stop()
		var end error
		defer func() { _ = writer.CloseWithError(end) }()
		for {
			kind, raw, err := conn.ReadMessage()
			if err != nil {
				end = errQianxingWSRead
				return
			}
			var event struct {
				Type string `json:"type"`
			}
			var frame bytes.Buffer
			if kind != websocket.TextMessage || !utf8.Valid(raw) ||
				json.Unmarshal(raw, &event) != nil || !qianxingWSEvent.MatchString(event.Type) ||
				len(event.Type) > 100 {
				end = errQianxingWSFrame
				return
			}
			frame.Grow(len(raw) + len(event.Type) + 18)
			frame.WriteString("event: " + event.Type + "\ndata: ")
			if json.Compact(&frame, raw) != nil {
				end = errQianxingWSFrame
				return
			}
			frame.WriteString("\n\n")
			terminal := false
			switch event.Type {
			case "response.completed", "response.incomplete", "response.failed", "response.error", "error":
				terminal = true
				body.terminal.Store(true)
			}
			// Write the SSE delimiter with the payload. The existing receipt
			// observer still verifies the entire frame before settlement.
			if _, err := writer.Write(frame.Bytes()); err != nil || terminal {
				return
			}
		}
	}()
	return body
}
