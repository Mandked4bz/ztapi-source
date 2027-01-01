package qximage

import (
	"bytes"
	"context"
	"encoding/base64"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"net/netip"
	"sync"
	"testing"
	"time"
)

type transport func(*http.Request) (*http.Response, error)

func (t transport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func TestS89Delivery(t *testing.T) {
	for _, s := range []string{"127.0.0.1", "100.64.0.1", "169.254.169.254", "192.168.0.1", "10.2.3.4", "172.20.0.1", "::ffff:127.0.0.1", "fc00::1", "0.0.0.0", "168.63.129.16"} {
		if public(netip.MustParseAddr(s)) {
			t.Fatal("private network")
		}
	}
	if !public(netip.MustParseAddr("8.8.8.8")) {
		t.Fatal("public")
	}
	for _, s := range []string{"http://" + host + "/x", "https://u@" + host + "/x", "https://" + host + ".invalid/x", "https://" + host + ":443/x", "https://127.0.0.1/x"} {
		if validURL(s) {
			t.Fatal("host")
		}
	}
	var buf bytes.Buffer
	im := image.NewRGBA(image.Rect(0, 0, 1024, 1024))
	im.Set(0, 0, color.White)
	if err := jpeg.Encode(&buf, im, nil); err != nil {
		t.Fatal(err)
	}
	c := Contract{"nano-banana-pro", "", "image/jpeg", 1024, 1024}
	raw := buf.Bytes()
	calls := 0
	status := 200
	size := int64(len(raw))
	rt := transport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "GET" || len(r.Header) != 0 || r.Body != nil {
			t.Fatal("not anonymous")
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(bytes.NewReader(raw)), ContentLength: size, Header: http.Header{"Content-Type": []string{c.MIME}}}, nil
	})
	get := func() (Payload, error) { return fetch(context.Background(), "https://"+host+"/fixture", c, rt) }
	p, err := get()
	if err != nil || p.B64 != base64.StdEncoding.EncodeToString(raw) {
		t.Fatal("decode")
	}
	t.Logf("fixture jpeg=%d b64=%d", len(raw), len(p.B64))
	part := `{"fileData":{"fileUri":"https://` + host + `/fixture","mimeType":"image/jpeg"}}`
	envelope := func(parts string) []byte {
		return []byte(`{"modelVersion":"nano-banana-pro","candidates":[{"finishReason":"STOP","content":{"parts":[` + parts + `]}}]}`)
	}
	getPart := func(ctx context.Context, url string, c Contract) (Payload, error) { return fetch(ctx, url, c, rt) }
	start := time.Now()
	inline, err := deliverNano(context.Background(), c, envelope(part), getPart)
	if err != nil || inline != p || calls != 2 {
		t.Fatal("wire fileData")
	}
	t.Logf("offline single result with mocked network, decode and encode %s", time.Since(start))
	for _, parts := range []string{"", `{"text":"empty"}`, part + "," + part, `{"fileData":null,"fileData":null}`, part + `,{"inlineData":{}}`, `{"fileData":{"fileUri":"https://127.0.0.1/x","mimeType":"image/jpeg"}}`} {
		if _, e := deliverNano(context.Background(), c, envelope(parts), getPart); e == nil || calls != 2 {
			t.Fatal("bad delivery envelope")
		}
	}
	status = 302
	if _, e := get(); e == nil || calls != 3 {
		t.Fatal("redirect")
	}
	status = 200
	size = maxBytes + 1
	if _, e := get(); e == nil {
		t.Fatal("oversize")
	}
	for _, change := range []string{"mime", "short", "width", "quality", "model", "empty", "duplicate", "corrupt"} {
		x := c
		parts := []Part{{Inline: p.B64, MIME: x.MIME}}
		switch change {
		case "mime":
			x.MIME = "image/png"
			parts[0].MIME = x.MIME
		case "short":
			parts[0].Inline = base64.StdEncoding.EncodeToString(raw[:len(raw)/2])
		case "width":
			x.Width = 1536
		case "quality":
			x.Quality = "medium"
		case "model":
			x.Model = "gpt-image-2-codex"
		case "empty":
			parts = nil
		case "duplicate":
			parts = append(parts, parts[0])
		case "corrupt":
			parts[0].Inline = "???"
		}
		if _, e := Deliver(context.Background(), x, c.Model, c.Quality, parts); e == nil {
			t.Fatal(change)
		}
	}
}

type fixture struct {
	mu     sync.Mutex
	f      Failure
	entry  Loss
	credit int64
	reject bool
}

func (s *fixture) Transaction(op string, fn func(ReleaseTx) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if op != s.f.Operation {
		return ErrConflict
	}
	return fn(s)
}
func (s *fixture) LockedFailedHold() (Failure, error) { return s.f, nil }
func (s *fixture) Previous() (Loss, bool, error)      { return s.entry, s.entry.Kind != "", nil }
func (s *fixture) ReleaseAndRecord(l Loss) error {
	if s.reject {
		return ErrConflict
	}
	s.credit += l.Reserved
	s.entry = l
	return nil
}
func (s *fixture) RecordLateCost(l Loss) error { s.entry = l; return nil }
func TestS89Release(t *testing.T) {
	f := Failure{"op", "hold", "wire", "nano-banana-3", 1234}
	s := &fixture{f: f, reject: true}
	if ReleaseFailed(s, f, nil) == nil || s.credit != 0 {
		t.Fatal("rollback")
	}
	s.reject = false
	if ReleaseFailed(s, f, nil) != nil || s.entry.SupplierQuota != 0 || s.credit != 1234 {
		t.Fatal("no proof")
	}
	cost := int64(100000)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if ReleaseFailed(s, f, &cost) != nil {
				t.Error("idempotence")
			}
		}()
	}
	wg.Wait()
	if s.credit != 1234 || s.entry.Kind != "upstream_billed_undelivered" || s.entry.SupplierQuota != cost {
		t.Fatal("loss")
	}
	cost++
	if ReleaseFailed(s, f, &cost) == nil {
		t.Fatal("different charge")
	}
	f.Hold = "other"
	if ReleaseFailed(s, f, nil) == nil || !Pause(1, 1) || !Pause(20, 3) || Pause(20, 2) {
		t.Fatal("hold or breaker")
	}
}
