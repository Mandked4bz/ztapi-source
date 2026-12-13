package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/setting/system_setting"
)

func TestRemoteMediaPublicIPPolicy(t *testing.T) {
	for _, tc := range []struct {
		ip      string
		allowed bool
	}{
		{"8.8.8.8", true}, {"2606:4700::1111", true}, {"::ffff:8.8.8.8", true},
		{"10.0.0.1", false}, {"100.64.0.1", false}, {"127.0.0.1", false},
		{"169.254.1.1", false}, {"::ffff:100.64.0.1", false}, {"::ffff:127.0.0.1", false},
		{"::", false}, {"::1", false}, {"fc01::1", false}, {"fd00::1", false},
		{"fe80::1", false}, {"fe80::1%test", false}, {"ff02::1", false},
		{"64:ff9b::1", false}, {"2002::1", false}, {"3fff::1", false},
	} {
		if got := isPublicRemoteMediaIP(netip.MustParseAddr(tc.ip)); got != tc.allowed {
			t.Errorf("isPublicRemoteMediaIP(%s) = %v, want %v", tc.ip, got, tc.allowed)
		}
	}
	policy := remoteMediaPolicy{FetchSetting: system_setting.FetchSetting{
		EnableSSRFProtection: true, AllowPrivateIp: true, IpFilterMode: true,
		IpList: []string{"8.8.8.0/24", "100.64.0.0/10"},
	}}
	public := netip.MustParseAddr("8.8.8.8")
	if err := policy.checkAddresses([]netip.Addr{public}, true); err != nil {
		t.Fatalf("allowed address: %v", err)
	}
	for _, addresses := range [][]netip.Addr{
		nil,
		{public, netip.MustParseAddr("100.64.0.1")},
		{public, netip.MustParseAddr("1.1.1.1")},
	} {
		if err := policy.checkAddresses(addresses, true); err == nil {
			t.Errorf("expected entire address set to be denied: %v", addresses)
		}
	}
}

func TestRemoteMediaRedirectPolicy(t *testing.T) {
	policy := remoteMediaPolicy{FetchSetting: system_setting.FetchSetting{
		EnableSSRFProtection: true, DomainFilterMode: true,
		DomainList: []string{"example.com"}, AllowedPorts: []string{"443", "8443-8444"},
	}, httpsOnly: true}
	client := newRemoteMediaClient(policy, time.Second)
	for _, tc := range []struct {
		url     string
		hops    int
		allowed bool
	}{
		{"https://example.com/", 1, true},
		{"https://example.com.:8444/", 9, true},
		{"https://example.com:8080/", 1, false},
		{"https://images.example.com/", 1, false},
		{"http://example.com:443/", 1, false},
		{"https://example.com/", 10, false},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.url, nil)
		if err := client.CheckRedirect(req, make([]*http.Request, tc.hops)); (err == nil) != tc.allowed {
			t.Errorf("CheckRedirect(%s, %d) = %v, want allowed=%v", tc.url, tc.hops, err, tc.allowed)
		}
	}
}

func TestRemoteMediaLocalTLSUsesApprovedDialAndOriginalHost(t *testing.T) {
	const host = "images.example.com"
	t.Setenv("HTTPS_PROXY", "https://proxy.example.test:8443")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host || r.TLS.ServerName != host {
			t.Errorf("Host = %q, TLS ServerName = %q; want %q", r.Host, r.TLS.ServerName, host)
		}
		switch r.URL.Path {
		case "/start":
			http.Redirect(w, r, "/image", http.StatusFound)
		case "/image":
			_, _ = io.WriteString(w, "fixture")
		case "/slow":
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	policy := remoteMediaPolicy{FetchSetting: system_setting.FetchSetting{AllowedPorts: []string{"443"}}}
	client := newRemoteMediaClient(policy, 5*time.Second)
	transport := client.Transport.(*http.Transport)
	if transport.Proxy != nil || transport.TLSClientConfig != nil {
		t.Fatal("production media transport must not inherit proxy or TLS overrides")
	}
	transport.TLSClientConfig = server.Client().Transport.(*http.Transport).TLSClientConfig.Clone()
	var lookups, dials atomic.Int32
	var dialer net.Dialer
	transport.DialContext = policy.dialContext(
		func(_ context.Context, network, name string) ([]netip.Addr, error) {
			lookups.Add(1)
			if network != "ip" || name != host {
				return nil, fmt.Errorf("unexpected fixture lookup: %s %s", network, name)
			}
			return []netip.Addr{netip.MustParseAddr("::ffff:8.8.8.8")}, nil
		},
		func(ctx context.Context, network, addr string) (net.Conn, error) {
			dials.Add(1)
			if addr != "8.8.8.8:443" {
				return nil, fmt.Errorf("dial address %q was not the approved literal", addr)
			}
			// The fixture sends no traffic outside the local listener.
			return dialer.DialContext(ctx, network, server.Listener.Addr().String())
		},
	)
	resp, err := client.Get("https://" + host + "/start")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil || string(body) != "fixture" || lookups.Load() != 2 || dials.Load() != 2 {
		t.Fatalf("body=%q, err=%v, lookups=%d, dials=%d", body, err, lookups.Load(), dials.Load())
	}

	timeoutClient := *client
	timeoutClient.Timeout = time.Second
	resp, err = timeoutClient.Get("https://" + host + "/slow")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_, err = io.ReadAll(resp.Body)
	var timeout net.Error
	if !errors.As(err, &timeout) || !timeout.Timeout() {
		t.Fatalf("response body was not interrupted by the client timeout: %v", err)
	}
}

func TestClaudeRemoteImageMediaTypeAndSize(t *testing.T) {
	var pngData bytes.Buffer
	if err := png.Encode(&pngData, image.NewRGBA(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	data := pngData.Bytes()
	size := int64(len(data))
	for _, tc := range []struct {
		name, mime      string
		data            []byte
		length, maxSize int64
		ok, skipBody    bool
	}{
		{"exact size", "Image/PNG; sample=yes", data, size, size, true, false},
		{"unknown length", "image/png", data, -1, size, true, false},
		{"known oversized", "image/png", data, size, size - 1, false, true},
		{"unknown oversized", "image/png", data, -1, size - 1, false, false},
		{"text", "text/plain", []byte("document"), -1, size, false, true},
		{"untyped image", "application/octet-stream", data, size, size, false, true},
		{"invalid MIME parameters", "image/png; bad", data, size, size, false, true},
		{"different image format", "image/gif", data, size, size, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reader := bytes.NewReader(tc.data)
			resp := &http.Response{
				StatusCode:    http.StatusOK,
				Header:        http.Header{"Content-Type": {tc.mime}},
				ContentLength: tc.length,
				Body:          io.NopCloser(reader),
			}
			got, mime, err := readClaudeRemoteImage(resp, tc.maxSize)
			if tc.ok {
				if err != nil || mime != "image/png" || !bytes.Equal(got, tc.data) {
					t.Fatalf("valid image: length=%d, mime=%q, err=%v", len(got), mime, err)
				}
			} else if err == nil || got != nil || mime != "" {
				t.Fatalf("expected rejection without data, length=%d, mime=%q, err=%v", len(got), mime, err)
			}
			if tc.skipBody && reader.Len() != len(tc.data) {
				t.Fatal("invalid response body was read despite header rejection")
			}
		})
	}
}
