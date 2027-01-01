package qximage

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"strings"
	"testing"
)

type wbTestTransport func(*http.Request) (*http.Response, error)

func (t wbTestTransport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func TestS89Pro574944ThoughtSignatureAndBounds(t *testing.T) {
	c := Contract{Model: "nano-banana-pro", MIME: "image/jpeg", Width: 1024, Height: 1024}
	var b bytes.Buffer
	im := image.NewGray(image.Rect(0, 0, c.Width, c.Height))
	if err := jpeg.Encode(&b, im, nil); err != nil {
		t.Fatal(err)
	}
	rawImg := b.Bytes()
	wantB64 := base64.StdEncoding.EncodeToString(rawImg)
	cFlex := c
	cFlex.MIME = NanoJPEGOrPNG

	nanoWireLocal := func(model, parts string) []byte {
		return []byte(fmt.Sprintf(`{"modelVersion":%q,"candidates":[{"finishReason":"STOP","content":{"parts":[%s]}}]}`, model, parts))
	}
	filePartWithSig := func(sig string) string {
		return fmt.Sprintf(`{"fileData":{"mimeType":"image/jpeg","fileUri":"https://%s/pro1x1.jpg"},"thoughtSignature":%q}`, host, sig)
	}
	getOK := func(calls *int) func(context.Context, string, Contract) (Payload, error) {
		return func(ctx context.Context, uri string, frozen Contract) (Payload, error) {
			return fetch(ctx, uri, frozen, wbTestTransport(func(r *http.Request) (*http.Response, error) {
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

	sig574944 := strings.Repeat("QXh3", 574944/4)
	wire574 := nanoWireLocal(c.Model, filePartWithSig(sig574944))
	wireCopy := append([]byte(nil), wire574...)
	calls := 0
	got, err := deliverNano(context.Background(), cFlex, wire574, getOK(&calls))
	if err != nil || calls != 1 || got.B64 != wantB64 || !bytes.Equal(wire574, wireCopy) {
		t.Fatalf("574944 thoughtSignature failed: err=%v calls=%d", err, calls)
	}

	sig2MiB := strings.Repeat("Ab9_", maxNanoThoughtSignature/4)
	calls = 0
	got2, err := deliverNano(context.Background(), cFlex, nanoWireLocal(c.Model, filePartWithSig(sig2MiB)), getOK(&calls))
	if err != nil || calls != 1 || got2.B64 != wantB64 {
		t.Fatalf("exact 2 MiB boundary failed: err=%v calls=%d", err, calls)
	}

	sig1200k := strings.Repeat("Zy0-", 300000)
	for _, tc := range []struct {
		name string
		wire []byte
	}{
		{"over_2mib_by_1", nanoWireLocal(c.Model, filePartWithSig(sig2MiB+"A"))},
		{"cumulative_over_2mib", nanoWireLocal(c.Model, fmt.Sprintf(`{"text":"aux","thoughtSignature":%q},%s`, sig1200k, filePartWithSig(sig1200k)))},
		{"whitespace_in_sig", nanoWireLocal(c.Model, filePartWithSig("ABCD EFGH"))},
		{"json_char_in_sig", nanoWireLocal(c.Model, filePartWithSig("ABCD$EFGH"))},
		{"empty_sig", nanoWireLocal(c.Model, filePartWithSig(""))},
		{"sig_without_payload", nanoWireLocal(c.Model, fmt.Sprintf(`{"thoughtSignature":%q}`, "QUJDRA=="))},
		{"over_max_nano_wire", append(append([]byte(`{"modelVersion":"nano-banana-pro","pad":"`), bytes.Repeat([]byte("A"), maxNanoWire)...), []byte(`"}`)...)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			negCalls := 0
			if _, nerr := deliverNano(context.Background(), cFlex, tc.wire, getOK(&negCalls)); nerr == nil || negCalls != 0 {
				t.Fatalf("expected rejection with 0 GETs for %s, got err=%v calls=%d", tc.name, nerr, negCalls)
			}
		})
	}
}
