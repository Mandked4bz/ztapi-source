package channel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

const qianxingWSRequest = `{"model":"gpt-6.3-astra","instructions":"a < b","input":[{"type":"message","role":"user","content":"offline"}],"max_output_tokens":1024,"reasoning":{"effort":"high","summary":"auto"},"stream":true,"store":false}`

func qianxingWSFixture(t *testing.T, handler func(*websocket.Conn), calls *atomic.Int32) qianxingWSDial {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" || r.Header.Get("Authorization") != "Bearer offline-test" ||
			r.Header.Get("OpenAI-Beta") != qianxingWSBeta || r.Header.Get("X-ZTAPI-Workbench-Key") != "" ||
			r.Header.Get("Cookie") != "" {
			http.Error(w, "unexpected handshake", http.StatusBadRequest)
			return
		}
		u := websocket.Upgrader{}
		conn, err := u.Upgrade(w, r, http.Header{"X-Oneapi-Request-Id": {"upgrade-is-not-a-billing-receipt"}})
		if err != nil {
			return
		}
		defer conn.Close()
		calls.Add(1)
		handler(conn)
	}))
	t.Cleanup(server.Close)
	tr := server.Client().Transport.(*http.Transport)
	dialer := websocket.Dialer{TLSClientConfig: tr.TLSClientConfig.Clone(), HandshakeTimeout: time.Second}
	return func(ctx context.Context, h http.Header) (*websocket.Conn, error) {
		ws, response, err := dialer.DialContext(ctx, strings.Replace(server.URL, "https:", "wss:", 1)+"/v1/responses", h)
		if err != nil && response != nil {
			_ = response.Body.Close()
		}
		return ws, err
	}
}

func qianxingWSRequestFixture(t *testing.T, ctx context.Context) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://fast.qianxing.pro/v1/responses", strings.NewReader(qianxingWSRequest))
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer offline-test")
	req.Header.Set("Cookie", "never-forward")
	req.Header.Set("X-ZTAPI-Workbench-Key", "never-forward")
	return req
}

func TestZTAPIWorkbenchQianxingWebSocketLongQuiet(t *testing.T) {
	quiet, ping, timeout := 260*time.Millisecond, 40*time.Millisecond, 170*time.Millisecond
	if os.Getenv("ZTAPI_TEST_QIANXING_QUIET_WS") == "1" {
		quiet, ping, timeout = 145*time.Second, qianxingWSPingEvery, qianxingWSPongTimeout
	}
	ctx, cancel := context.WithTimeout(context.Background(), quiet+15*time.Second)
	defer cancel()
	var connections, creates, clientPings, clientPongs atomic.Int32
	created := make(chan []byte, 1)
	upstreamDone := make(chan struct{})
	const complete = `{"type":"response.completed","response":{"id":"resp_offline","status":"completed","usage":{"input_tokens":100,"output_tokens":20,"total_tokens":120}}}`
	dial := qianxingWSFixture(t, func(ws *websocket.Conn) {
		defer close(upstreamDone)
		kind, data, err := ws.ReadMessage()
		if err != nil || kind != websocket.TextMessage {
			return
		}
		created <- data
		creates.Add(1)
		defaultPing := ws.PingHandler()
		ws.SetPingHandler(func(nonce string) error {
			clientPings.Add(1)
			return defaultPing(nonce)
		})
		ws.SetPongHandler(func(nonce string) error {
			if nonce == "offline-server-ping" {
				clientPongs.Add(1)
			}
			return nil
		})
		readerDone := make(chan struct{})
		go func() {
			defer close(readerDone)
			for {
				k, _, err := ws.ReadMessage()
				if err != nil {
					return
				}
				if k == websocket.TextMessage {
					creates.Add(1)
				}
			}
		}()
		defer func() { _ = ws.Close(); <-readerDone }()
		_ = ws.WriteControl(websocket.PingMessage, []byte("offline-server-ping"), time.Now().Add(time.Second))
		timer := time.NewTimer(quiet)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
			return
		}
		_ = ws.WriteMessage(websocket.TextMessage, []byte(`{"type":"response.created","response":{"id":"resp_offline"}}`))
		_ = ws.WriteMessage(websocket.TextMessage, []byte(complete))
	}, &connections)
	req := qianxingWSRequestFixture(t, ctx)
	socket := prepareQianxingResponsesSocket(req, dial)
	require.NotNil(t, socket)
	defer socket.closeBeforeSend()
	// Use shorter heartbeat intervals for the quick regression while still
	// using the same wire adapter. The CI long test also runs the production send.
	started := time.Now()
	var resp *http.Response
	if quiet > time.Second {
		var err error
		resp, err = socket.send(req)
		require.NoError(t, err)
	} else {
		socket.started = true
		require.NoError(t, socket.conn.WriteMessage(websocket.TextMessage, socket.payload))
		resp = &http.Response{Body: streamQianxingResponsesSocket(ctx, socket.conn, ping, timeout)}
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.GreaterOrEqual(t, time.Since(started), quiet)
	require.GreaterOrEqual(t, clientPings.Load(), int32(4))
	require.Equal(t, int32(1), clientPongs.Load())
	require.Equal(t, 1, bytes.Count(body, []byte("event: response.completed\n")))
	require.Contains(t, string(body), "data: "+complete)
	require.Equal(t, 2, bytes.Count(body, []byte("data: ")))
	require.GreaterOrEqual(t, bytes.Count(body, []byte(": upstream pong\n")), 4)
	require.Empty(t, resp.Header.Get("X-Oneapi-Request-Id"))
	select {
	case frame := <-created:
		var fields map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(frame, &fields))
		require.JSONEq(t, strings.Replace(qianxingWSRequest, `"stream":true`, `"type":"response.create"`, 1), string(frame))
	case <-ctx.Done():
		t.Fatal("no response.create received")
	}
	<-upstreamDone
	require.Equal(t, int32(1), connections.Load())
	require.Equal(t, int32(1), creates.Load())
}

func TestZTAPIWorkbenchQianxingWebSocketHandshakeFallbackKeepsWire(t *testing.T) {
	req := qianxingWSRequestFixture(t, context.Background())
	calls := 0
	dial := func(context.Context, http.Header) (*websocket.Conn, error) {
		calls++
		return nil, errors.New("offline upgrade refused")
	}
	require.Nil(t, prepareQianxingResponsesSocket(req, dial))
	wire, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	require.Equal(t, qianxingWSRequest, string(wire))
	require.Equal(t, 1, calls)
	for _, tail := range []string{`,"type":"response.create"`, `,"background":true`,
		`,"previous_response_id":"resp_other"`, `,"stream_id":"other"`, `,"store":true`} {
		bad := strings.TrimSuffix(qianxingWSRequest, "}") + tail + "}"
		req, err := http.NewRequest(http.MethodPost, "https://fast.qianxing.pro/v1/responses", strings.NewReader(bad))
		require.NoError(t, err)
		require.Nil(t, prepareQianxingResponsesSocket(req, dial))
	}
	require.Equal(t, 1, calls, "disallowed frames must not even open a socket")
}

func TestZTAPIWorkbenchQianxingWebSocketDropsAfterWriteWithoutReplay(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	var calls, writes atomic.Int32
	dial := qianxingWSFixture(t, func(conn *websocket.Conn) {
		if _, _, err := conn.ReadMessage(); err == nil {
			writes.Add(1)
		}
	}, &calls)
	req := qianxingWSRequestFixture(t, ctx)
	socket := prepareQianxingResponsesSocket(req, dial)
	require.NotNil(t, socket)
	resp, err := socket.send(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	_, err = io.ReadAll(resp.Body)
	require.ErrorIs(t, err, errQianxingWSRead)
	_, err = socket.send(req)
	require.ErrorIs(t, err, errQianxingWSWrite)
	require.Equal(t, int32(1), calls.Load())
	require.Equal(t, int32(1), writes.Load())
}

func TestZTAPIWorkbenchQianxingWebSocketCloseUnblocksReader(t *testing.T) {
	for _, terminal := range []bool{false, true} {
		reader, writer := io.Pipe()
		_, cancel := context.WithCancel(context.Background())
		body := &qianxingWSBody{reader: reader, writer: writer, cancel: cancel}
		body.terminal.Store(terminal)
		readErr := make(chan error, 1)
		go func() {
			_, err := body.Read(make([]byte, 16))
			readErr <- err
		}()
		require.NoError(t, body.Close())
		require.NoError(t, body.Close())
		select {
		case err := <-readErr:
			if terminal {
				require.ErrorIs(t, err, io.EOF, "accepted terminal close must not return closed pipe")
			} else {
				require.ErrorIs(t, err, context.Canceled, "pre-terminal close is not success")
			}
		case <-time.After(time.Second):
			t.Fatal("body Close did not unblock scanner read")
		}
	}
}
