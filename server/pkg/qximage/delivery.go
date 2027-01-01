// Package qximage validates a single supplier delivery before settlement.
// It does not enable any model or perform any generation.
package qximage

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"time"
)

const host = "tupian.xiazai.uk"
const maxBytes = 20 << 20
const maxSide = 8192
const maxPixels = 33_554_432

var errDelivery = errors.New("image delivery not verified")

type Contract struct {
	Model, Quality, MIME string
	Width, Height        int
}

type Payload struct {
	B64 string `json:"b64_json"`
}

var blocked = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("224.0.0.0/3"), netip.MustParsePrefix("168.63.129.16/32"),
}

func public(a netip.Addr) bool {
	if !a.Is4() || !a.IsGlobalUnicast() || a.IsPrivate() {
		return false
	}
	for _, prefix := range blocked {
		if prefix.Contains(a) {
			return false
		}
	}
	return true
}

type dialFunc func(context.Context, string, string) (net.Conn, error)

// Check the entire answer before the first connection and retain only two
// distinct addresses. Failover is TCP-only, never a second HTTP request.
func pinnedDial(ips []netip.Addr, dial dialFunc) (dialFunc, error) {
	var targets []string
	for _, ip := range ips {
		// net.Resolver may represent an IPv4 answer as a 16-byte mapped IP.
		ip = ip.Unmap()
		if !public(ip) {
			return nil, errDelivery
		}
		if len(targets) < 2 {
			target := net.JoinHostPort(ip.String(), "443")
			if len(targets) == 0 || targets[0] != target {
				targets = append(targets, target)
			}
		}
	}
	if len(targets) == 0 {
		return nil, errDelivery
	}
	return func(ctx context.Context, _, target string) (net.Conn, error) {
		if target != host+":443" {
			return nil, errDelivery
		}
		for i, addr := range targets {
			if ctx.Err() != nil {
				break
			}
			attempt := ctx
			var cancel context.CancelFunc
			if i+1 < len(targets) {
				attempt, cancel = context.WithTimeout(ctx, 4*time.Second)
			}
			conn, err := dial(attempt, "tcp4", addr)
			if cancel != nil {
				cancel()
			}
			if err == nil {
				return conn, nil
			}
		}
		return nil, errDelivery
	}, nil
}

func Fetch(ctx context.Context, link string, contract Contract) (Payload, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if !validURL(link) {
		return Payload{}, errDelivery
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip4", host)
	if err != nil || len(ips) == 0 {
		return Payload{}, errDelivery
	}
	var d net.Dialer
	pinned, err := pinnedDial(ips, d.DialContext)
	if err != nil {
		return Payload{}, errDelivery
	}
	// Transport checks the original TLS hostname. Never follow links or use a proxy.
	t := &http.Transport{DisableCompression: true, DisableKeepAlives: true, MaxResponseHeaderBytes: 32 << 10, DialContext: pinned}
	defer t.CloseIdleConnections()
	return fetch(ctx, link, contract, t)
}

func validURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && len(raw) <= 8192 && u.Scheme == "https" && u.Host == host && u.User == nil && u.Fragment == "" && u.Path != "" && u.Opaque == ""
}

func fetch(ctx context.Context, link string, c Contract, rt http.RoundTripper) (Payload, error) {
	if !validURL(link) {
		return Payload{}, errDelivery
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, link, nil)
	if err != nil {
		return Payload{}, errDelivery
	}
	resp, err := rt.RoundTrip(req)
	if err != nil {
		return Payload{}, errDelivery
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || resp.ContentLength > maxBytes || resp.Header.Get("Content-Encoding") != "" || resp.Header.Get("Content-Type") != c.MIME {
		return Payload{}, errDelivery
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if err != nil || (resp.ContentLength >= 0 && int64(len(raw)) != resp.ContentLength) {
		return Payload{}, errDelivery
	}
	return decode(raw, c)
}

func decode(raw []byte, c Contract) (Payload, error) {
	if len(raw) == 0 || len(raw) > maxBytes || c.Width < 1 || c.Height < 1 || c.Width > maxSide || c.Height > maxSide || c.Width*c.Height > maxPixels ||
		(c.MIME != "image/jpeg" && c.MIME != "image/png") || http.DetectContentType(raw) != c.MIME {
		return Payload{}, errDelivery
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || "image/"+format != c.MIME || cfg.Width != c.Width || cfg.Height != c.Height {
		return Payload{}, errDelivery
	}
	im, f, err := image.Decode(bytes.NewReader(raw))
	if err != nil || f != format || im.Bounds().Dx() != cfg.Width || im.Bounds().Dy() != cfg.Height {
		return Payload{}, errDelivery
	}
	return Payload{base64.StdEncoding.EncodeToString(raw)}, nil
}

type Part struct {
	FileURI, Inline, MIME string
}

// Exactly one image across all parts, no text-only success and no fallback
// through a second URL. Caller supplies the frozen contract, not the client.
func Deliver(ctx context.Context, c Contract, model, quality string, parts []Part) (Payload, error) {
	if model == "" || model != c.Model || quality != c.Quality || len(parts) != 1 || parts[0].MIME != c.MIME {
		return Payload{}, errDelivery
	}
	p := parts[0]
	if p.FileURI != "" && p.Inline == "" {
		return Fetch(ctx, p.FileURI, c)
	}
	if p.FileURI != "" || len(p.Inline) > base64.StdEncoding.EncodedLen(maxBytes) {
		return Payload{}, errDelivery
	}
	b, err := base64.StdEncoding.Strict().DecodeString(p.Inline)
	if err != nil {
		return Payload{}, errDelivery
	}
	return decode(b, c)
}
