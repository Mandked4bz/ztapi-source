package service

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/net/http2"
)

const qianxingReplayFixture = `{"model":"gpt-6.3-astra","input":"fixture","stream":true}`

func qianxingReplayRequest(t *testing.T, url string) *http.Request {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, url, strings.NewReader(qianxingReplayFixture))
	require.NoError(t, err)
	req.GetBody = ZTAPIBufferedBodyFactory([]byte(qianxingReplayFixture))
	return req
}

func TestZTAPIQianxingReplayScopeAndFactory(t *testing.T) {
	for _, path := range []string{"/v1/responses", "/v1/messages", "/v1/chat/completions"} {
		req := qianxingReplayRequest(t, "https://fast.qianxing.pro"+path)
		require.True(t, ZTAPIQianxingSafeReplay(req, 13))
		require.True(t, ZTAPIQianxingSafeReplay(req, 14))
		require.False(t, ZTAPIQianxingSafeReplay(req, 2))
		require.EqualValues(t, len(qianxingReplayFixture), req.ContentLength)
		require.NotNil(t, req.GetBody)
		for i := 0; i < 2; i++ {
			body, err := req.GetBody()
			require.NoError(t, err)
			raw, err := io.ReadAll(body)
			require.NoError(t, err)
			require.NoError(t, body.Close())
			require.Equal(t, qianxingReplayFixture, string(raw))
		}
	}
	req := qianxingReplayRequest(t, "https://fast.qianxing.pro.other.test/v1/responses")
	require.False(t, ZTAPIQianxingSafeReplay(req, 13))
}

func TestZTAPIQianxingHTTP1AvoidsPeerProtocolReplay(t *testing.T) {
	var h2Bodies, h1Bodies atomic.Int32
	s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		h1Bodies.Add(1)
		raw, err := io.ReadAll(req.Body)
		if err != nil || string(raw) != qianxingReplayFixture || req.ProtoMajor != 1 {
			t.Error("unexpected HTTP/1.1 request")
		}
		w.WriteHeader(http.StatusOK)
	}))
	s.EnableHTTP2 = true
	s.TLS = &tls.Config{NextProtos: []string{"h2", "http/1.1"}}
	s.Config.TLSNextProto = map[string]func(*http.Server, *tls.Conn, http.Handler){
		"h2": func(_ *http.Server, conn *tls.Conn, _ http.Handler) {
			defer conn.Close()
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			if _, err := io.CopyN(io.Discard, conn, int64(len(http2.ClientPreface))); err != nil {
				return
			}
			fr := http2.NewFramer(conn, conn)
			if fr.WriteSettings() != nil {
				return
			}
			for {
				frame, err := fr.ReadFrame()
				if err != nil {
					return
				}
				if f, ok := frame.(*http2.DataFrame); ok && f.StreamEnded() {
					h2Bodies.Add(1)
					if fr.WriteRSTStream(f.StreamID, http2.ErrCodeProtocol) != nil {
						return
					}
				}
			}
		},
	}
	s.StartTLS()
	defer s.Close()
	base := s.Client()
	base.Timeout = 3 * time.Second
	defer base.CloseIdleConnections()
	legacy := qianxingReplayRequest(t, s.URL)
	legacy.GetBody = nil
	_, err := base.Do(legacy)
	require.ErrorContains(t, err, "PROTOCOL_ERROR")
	require.ErrorContains(t, err, "define Request.GetBody")
	require.EqualValues(t, 1, h2Bodies.Load())

	req := qianxingReplayRequest(t, s.URL)
	req.Header["x-IDEMPOTENCY-key"] = []string{"unverified"}
	req.Header.Set("Idempotency-Key", "unverified")
	client := QianxingHTTP1Client(base, req)
	defer client.CloseIdleConnections()
	require.Empty(t, req.Header)
	require.Same(t, client.Transport, QianxingHTTP1Client(base, req).Transport)
	resp, err := client.Do(req)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, 1, resp.ProtoMajor)
	require.EqualValues(t, 1, h1Bodies.Load())
	require.EqualValues(t, 1, h2Bodies.Load(), "the guarded POST must not open or repeat an HTTP/2 stream")
}

type qianxingRejectNextWrite struct {
	net.Conn
	reject *atomic.Bool
}

func (c qianxingRejectNextWrite) Write(b []byte) (int, error) {
	if c.reject.CompareAndSwap(true, false) {
		return 0, net.ErrClosed
	}
	return c.Conn.Write(b)
}

func TestZTAPIQianxingHTTP1RewindsOnlyBeforeWrite(t *testing.T) {
	var posted, dials, reopened atomic.Int32
	var reject atomic.Bool
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodGet {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		posted.Add(1)
		raw, err := io.ReadAll(req.Body)
		if err != nil || string(raw) != qianxingReplayFixture {
			t.Error("wrong replay body")
		}
		if req.URL.Path == "/ambiguous" {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer s.Close()
	base := s.Client()
	base.Timeout = 3 * time.Second
	transport := base.Transport.(*http.Transport)
	dialer := &net.Dialer{Timeout: time.Second}
	transport.DialContext = func(ctx context.Context, netw, addr string) (net.Conn, error) {
		conn, err := dialer.DialContext(ctx, netw, addr)
		if err != nil {
			return nil, err
		}
		dials.Add(1)
		return qianxingRejectNextWrite{conn, &reject}, nil
	}
	req := qianxingReplayRequest(t, s.URL)
	client := QianxingHTTP1Client(base, req)
	defer client.CloseIdleConnections()
	warm, err := client.Get(s.URL)
	require.NoError(t, err)
	require.NoError(t, warm.Body.Close())
	require.EqualValues(t, 1, dials.Load())
	factory := req.GetBody
	req.GetBody = func() (io.ReadCloser, error) { reopened.Add(1); return factory() }
	reject.Store(true)
	resp, err := client.Do(req)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.EqualValues(t, 2, dials.Load())
	require.EqualValues(t, 1, reopened.Load())
	require.EqualValues(t, 1, posted.Load())
	unknown := qianxingReplayRequest(t, s.URL+"/ambiguous")
	unknown.Header.Set("X-Idempotency-Key", "not-a-provider-deduplication-key")
	safe := QianxingHTTP1Client(base, unknown)
	_, err = safe.Do(unknown)
	require.Error(t, err)
	require.EqualValues(t, 2, posted.Load(), "the already-sent POST must not be replayed")
	require.EqualValues(t, 2, dials.Load())
}
