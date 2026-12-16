package service

import (
	"bytes"
	"crypto/tls"
	"io"
	"net/http"
	"strings"
)

// Only the two dedicated, metered Qianxing routes use this transport policy.
func ZTAPIQianxingSafeReplay(req *http.Request, channelID int) bool {
	if channelID != 13 && channelID != 14 || req == nil || req.URL == nil ||
		req.Method != http.MethodPost || req.URL.Scheme != "https" || req.URL.User != nil ||
		req.URL.Opaque != "" || req.URL.RawPath != "" {
		return false
	}
	switch req.URL.Host {
	case "fast.qianxing.pro", "qianxing.pro":
	default:
		return false
	}
	switch req.URL.Path {
	case "/v1/responses", "/v1/messages", "/v1/chat/completions":
		return true
	}
	return false
}

// ZTAPIBufferedBodyFactory borrows sealed bytes and gives each attempt its own
// reader. It must not be used with caller-owned buffers that can still change.
func ZTAPIBufferedBodyFactory(data []byte) func() (io.ReadCloser, error) {
	return func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(data)), nil }
}

// Guarded by proxyClientLock along with the corresponding proxy client cache.
var qianxingHTTP1Pools = make(map[*http.Transport]*http.Transport)

// QianxingHTTP1Client keeps proxy, TLS verification, limits and timeouts but
// uses an independent HTTP/1.1 pool. Go's HTTP/2 transport can call GetBody on
// peer PROTOCOL_ERROR, which is not proof that a billed POST was unprocessed.
func QianxingHTTP1Client(base *http.Client, req *http.Request) *http.Client {
	// net/http treats these keys as permission to retry even after a write.
	for name := range req.Header {
		if strings.EqualFold(name, "Idempotency-Key") || strings.EqualFold(name, "X-Idempotency-Key") {
			delete(req.Header, name)
		}
	}
	transport := base.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	original, ok := transport.(*http.Transport)
	if !ok {
		return base
	}
	proxyClientLock.Lock()
	pool := qianxingHTTP1Pools[original]
	if pool == nil {
		pool = original.Clone()
		pool.ForceAttemptHTTP2 = false
		pool.Protocols = new(http.Protocols)
		pool.Protocols.SetHTTP1(true)
		pool.TLSNextProto = make(map[string]func(string, *tls.Conn) http.RoundTripper)
		if pool.TLSClientConfig == nil {
			pool.TLSClientConfig = new(tls.Config)
		}
		// Clone can inherit an h2 ALPN advertisement from an initialized pool.
		pool.TLSClientConfig.NextProtos = []string{"http/1.1"}
		qianxingHTTP1Pools[original] = pool
	}
	proxyClientLock.Unlock()
	client := *base
	client.Transport = pool
	return &client
}
