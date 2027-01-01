package qximage

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func nanoWire(model, parts string) []byte {
	return []byte(fmt.Sprintf(`{"modelVersion":%q,"candidates":[{"finishReason":"STOP","content":{"parts":[%s]}}]}`, model, parts))
}

func nanoPart(mime, data string, inline bool) string {
	if inline {
		return fmt.Sprintf(`{"inlineData":{"mimeType":%q,"data":%q}}`, mime, data)
	}
	return fmt.Sprintf(`{"fileData":{"mimeType":%q,"fileUri":"https://%s/mock"}}`, mime, host)
}

func nanoBytes(t *testing.T, c Contract) []byte {
	t.Helper()
	var b bytes.Buffer
	im := image.NewGray(image.Rect(0, 0, c.Width, c.Height))
	var err error
	if c.MIME == "image/png" {
		err = png.Encode(&b, im)
	} else {
		err = jpeg.Encode(&b, im, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestS89R1NanoContracts(t *testing.T) {
	for _, c := range []Contract{
		{"nano-banana-pro", "", "image/jpeg", 1024, 1024},
		{"nano-banana-2.1", "", "image/png", 1536, 1024},
		{"nano-banana-2", "", "image/jpeg", 1024, 1536},
		{"nano-banana-3", "", "image/png", 2048, 2048},
	} {
		raw := nanoBytes(t, c)
		encoded := base64.StdEncoding.EncodeToString(raw)
		for _, inline := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/%dx%d/%s/inline=%t", c.Model, c.Width, c.Height, c.MIME, inline), func(t *testing.T) {
				calls := 0
				get := func(ctx context.Context, uri string, frozen Contract) (Payload, error) {
					if frozen != c {
						t.Fatal("unexpected contract")
					}
					return fetch(ctx, uri, frozen, transport(func(r *http.Request) (*http.Response, error) {
						calls++
						if len(r.Header) != 0 || r.Method != "GET" || r.URL.Host != host {
							t.Fatal("request not anonymous")
						}
						return &http.Response{StatusCode: 200, ContentLength: int64(len(raw)), Header: http.Header{"Content-Type": {c.MIME}}, Body: io.NopCloser(bytes.NewReader(raw))}, nil
					}))
				}
				part := nanoPart(c.MIME, encoded, inline)
				wire := nanoWire(c.Model, `{"text":"aux"},`+part)
				for _, mime := range []string{c.MIME, NanoJPEGOrPNG} {
					contract := c
					contract.MIME = mime
					got, e := deliverNano(context.Background(), contract, wire, get)
					if e != nil || got.B64 != encoded {
						t.Fatal("missing exact bytes")
					}
				}
				if inline && calls != 0 || !inline && calls != 2 {
					t.Fatal("wrong fetch count", calls)
				}
				wrong := c
				wrong.MIME = "image/png"
				if c.MIME == "image/png" {
					wrong.MIME = "image/jpeg"
				}
				if _, e := deliverNano(context.Background(), wrong, wire, get); e == nil {
					t.Fatal("format override")
				}
			})
		}
	}
}

func TestS89R1NanoReject(t *testing.T) {
	c := Contract{"nano-banana-pro", "", "image/png", 32, 16}
	data := base64.StdEncoding.EncodeToString(nanoBytes(t, c))
	p := nanoPart(c.MIME, data, true)
	link := nanoPart(c.MIME, "", false)
	reject := func(contract Contract, wire []byte) {
		t.Helper()
		if _, err := deliverNano(context.Background(), contract, wire, func(context.Context, string, Contract) (Payload, error) {
			t.Fatal("external read")
			return Payload{}, nil
		}); err == nil {
			t.Fatal("unsafe success")
		}
	}
	for _, part := range []string{p + "," + link, link + "," + p, link + "," + link, p + "," + p, `{"text":"no image"}`, `{"inlineData":null,"fileData":null}`, strings.Replace(p, "inlineData", "InlineData", 1), nanoPart(c.MIME, "", true), nanoPart(c.MIME, "!not-b64!", true), nanoPart(c.MIME, data[:len(data)/2], true), strings.Replace(link, host, "localhost", 1)} {
		reject(c, nanoWire(c.Model, part))
	}
	reject(c, bytes.Replace(nanoWire(c.Model, p), []byte("STOP"), []byte("SAFETY"), 1))
	reject(c, nanoWire("nano-banana-2", p))
	reject(c, bytes.Replace(nanoWire(c.Model, link), []byte(`"modelVersion":`), []byte(`"promptFeedback":{"blockReason":"SAFETY"},"modelVersion":`), 1))
	reject(c, bytes.Replace(nanoWire(c.Model, link), []byte(`"finishReason":`), []byte(`"safetyRatings":[{"blocked":true}],"finishReason":`), 1))
	reject(c, bytes.Replace(nanoWire(c.Model, p), []byte(`"data":`), []byte(`"data":"","data":`), 1))
	c.Width, c.Height = c.Height, c.Width
	reject(c, nanoWire(c.Model, p))
	c.MIME = NanoJPEGOrPNG
	c.Width, c.Height = c.Height, c.Width
	reject(c, nanoWire(c.Model, nanoPart("image/jpeg", data, true)))
	c.Width = 0
	reject(c, nanoWire(c.Model, p))
}

func TestS89R1Dial(t *testing.T) {
	a, b, z := netip.MustParseAddr("8.8.8.8"), netip.MustParseAddr("1.1.1.1"), netip.MustParseAddr("9.9.9.9")
	for _, tc := range []struct {
		name    string
		ips     []netip.Addr
		success int
		calls   int
		invalid bool
	}{
		{"first", []netip.Addr{a, b}, 1, 1, false},
		{"mapped", []netip.Addr{netip.MustParseAddr("::ffff:8.8.8.8"), a, b}, 2, 2, false},
		{"mapped-private", []netip.Addr{a, netip.MustParseAddr("::ffff:127.0.0.1")}, 1, 0, true},
		{"fallback", []netip.Addr{a, a, b, z}, 2, 2, false},
		{"no third dial", []netip.Addr{a, b, z}, 3, 2, false},
		{"duplicate", []netip.Addr{a, a}, 2, 1, false},
		{"late private", []netip.Addr{a, b, netip.MustParseAddr("10.0.0.1")}, 1, 0, true},
		{"metadata", []netip.Addr{a, netip.MustParseAddr("169.254.169.254")}, 1, 0, true},
		{"empty", nil, 1, 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			pinned, e := pinnedDial(tc.ips, func(ctx context.Context, network, addr string) (net.Conn, error) {
				calls++
				if network != "tcp4" || calls > 2 || addr != []string{"8.8.8.8:443", "1.1.1.1:443"}[calls-1] {
					t.Fatal("not pinned")
				}
				if calls == 1 && len(tc.ips) > 1 && tc.name != "duplicate" {
					if end, ok := ctx.Deadline(); !ok || time.Until(end) > 4*time.Second {
						t.Fatal("first dial unbounded")
					}
				}
				if calls == tc.success {
					client, server := net.Pipe()
					server.Close()
					return client, nil
				}
				return nil, errDelivery
			})
			if tc.invalid {
				if e == nil || calls != 0 {
					t.Fatal("unsafe answer")
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			tc.ips[0] = netip.MustParseAddr("127.0.0.1")
			canceled, cancel := context.WithCancel(context.Background())
			cancel()
			if _, e = pinned(canceled, "tcp", host+":443"); e == nil || calls != 0 {
				t.Fatal("canceled")
			}
			if _, e = pinned(context.Background(), "tcp", "other:443"); e == nil || calls != 0 {
				t.Fatal("wrong target")
			}
			conn, e := pinned(context.Background(), "tcp", host+":443")
			if conn != nil {
				conn.Close()
			}
			if calls != tc.calls || (e == nil) != (tc.success == tc.calls) {
				t.Fatal(calls, e)
			}
		})
	}
}

func TestS89Pro574944ThoughtSignatureAndBounds(t *testing.T) {
	c := Contract{Model: "nano-banana-pro", MIME: "image/jpeg", Width: 1024, Height: 1024}
	rawImg := nanoBytes(t, c)
	wantB64 := base64.StdEncoding.EncodeToString(rawImg)
	cFlex := c
	cFlex.MIME = NanoJPEGOrPNG

	// Real R3 observed 574,944-byte Base64 thoughtSignature attached directly to the single fileData part.
	sig574944 := strings.Repeat("QXh3", 574944/4)
	if len(sig574944) != 574944 {
		t.Fatalf("bad fixture len %d", len(sig574944))
	}
	filePartWithSig := func(sig string) string {
		return fmt.Sprintf(`{"fileData":{"mimeType":"image/jpeg","fileUri":"https://%s/pro1x1.jpg"},"thoughtSignature":%q}`, host, sig)
	}

	getOK := func(calls *int) func(context.Context, string, Contract) (Payload, error) {
		return func(ctx context.Context, uri string, frozen Contract) (Payload, error) {
			return fetch(ctx, uri, frozen, transport(func(r *http.Request) (*http.Response, error) {
				*calls++
				return &http.Response{
					StatusCode:    200,
					ContentLength: int64(len(rawImg)),
					Header:        http.Header{"Content-Type": {"image/jpeg"}},
					Body:          io.NopCloser(bytes.NewReader(rawImg)),
				}, nil
			}))
		}
	}

	// 1. Positive: 574,944-byte signature on single fileData part -> passes, input wire untouched, never echoed.
	wire574 := nanoWire(c.Model, filePartWithSig(sig574944))
	wireCopy := append([]byte(nil), wire574...)
	calls := 0
	got, err := deliverNano(context.Background(), cFlex, wire574, getOK(&calls))
	if err != nil || calls != 1 || got.B64 != wantB64 || !bytes.Equal(wire574, wireCopy) {
		t.Fatalf("574944 thoughtSignature failed: err=%v calls=%d", err, calls)
	}

	// 2. Positive: exact 2 MiB (2,097,152-byte) upper boundary passes.
	sig2MiB := strings.Repeat("Ab9_", maxNanoThoughtSignature/4)
	calls = 0
	got2, err := deliverNano(context.Background(), cFlex, nanoWire(c.Model, filePartWithSig(sig2MiB)), getOK(&calls))
	if err != nil || calls != 1 || got2.B64 != wantB64 {
		t.Fatalf("exact 2 MiB boundary failed: err=%v calls=%d", err, calls)
	}

	// 3. Negative matrix: 2 MiB + 1, cumulative > 2 MiB across two parts, whitespace/control/non-base64 chars,
	// empty signature, signature-only part without payload, and total envelope > maxNanoWire -> all reject with 0 GETs!
	sig1200k := strings.Repeat("Zy0-", 300000) // 1,200,000 bytes each; 2 parts = 2,400,000 > 2,097,152
	negWires := []struct {
		name string
		wire []byte
	}{
		{"over_2mib_by_1", nanoWire(c.Model, filePartWithSig(sig2MiB+"A"))},
		{"cumulative_over_2mib", nanoWire(c.Model, fmt.Sprintf(`{"text":"aux","thoughtSignature":%q},%s`, sig1200k, filePartWithSig(sig1200k)))},
		{"whitespace_in_sig", nanoWire(c.Model, filePartWithSig("ABCD EFGH"))},
		{"json_char_in_sig", nanoWire(c.Model, filePartWithSig("ABCD$EFGH"))},
		{"empty_sig", nanoWire(c.Model, filePartWithSig(""))},
		{"sig_without_payload", nanoWire(c.Model, fmt.Sprintf(`{"thoughtSignature":%q}`, "QUJDRA=="))},
		{"over_max_nano_wire", append(append([]byte(`{"modelVersion":"nano-banana-pro","pad":"`), bytes.Repeat([]byte("A"), maxNanoWire)...), []byte(`"}`)...)},
	}
	for _, tc := range negWires {
		t.Run(tc.name, func(t *testing.T) {
			negCalls := 0
			if _, nerr := deliverNano(context.Background(), cFlex, tc.wire, getOK(&negCalls)); nerr == nil || negCalls != 0 {
				t.Fatalf("expected rejection with 0 GETs for %s, got err=%v calls=%d", tc.name, nerr, negCalls)
			}
		})
	}
}
