// Copyright (C) 2026 QuantumNous. SPDX-License-Identifier: AGPL-3.0-or-later
package telegram

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/support"
	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

// The same in-memory fixture exercises the real Linux helper in a candidate
// image and the deterministic admission pipeline on developer machines.
func grayConfigScreenshot(t *testing.T) []byte {
	t.Helper()
	f, err := opentype.Parse(goregular.TTF)
	if err != nil {
		t.Fatal("fixture font")
	}
	face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: 26, DPI: 96, Hinting: font.HintingFull})
	if err != nil {
		t.Fatal("fixture font face")
	}
	defer face.Close()
	im := image.NewGray(image.Rect(0, 0, 900, 260))
	draw.Draw(im, im.Bounds(), image.White, image.Point{}, draw.Src)
	d := font.Drawer{Dst: im, Src: image.Black, Face: face}
	for i, line := range []string{"Client configuration", "Base URL: example.invalid", "HTTP 503 Service Unavailable"} {
		d.Dot = fixed.P(36, 64+66*i)
		d.DrawString(line)
	}
	var b bytes.Buffer
	if png.Encode(&b, im) != nil {
		t.Fatal("fixture encoding")
	}
	return b.Bytes()
}

func checkGrayConfigScreenshot(t *testing.T, ocr func(context.Context, *support.ImageInput) (string, error)) {
	t.Helper()
	h, p, _ := grayHarness(t, ocr)
	h.fileData = grayConfigScreenshot(t)
	if _, err := canonicalGrayImage(context.Background(), &support.ImageInput{MIMEType: "image/png", DataBase64: base64.StdEncoding.EncodeToString(h.fileData)}); err != nil {
		t.Fatal("synthetic configuration image rejected before OCR")
	}
	h.step(grayPhoto(h, 2, 9, "@ztapi_bot"))
	if p.calls != 1 || h.provider.calls != 0 {
		t.Fatal("expected one gray multimodal inference")
	}
	in := p.inputs[0]
	if in.Image == nil || in.Image.MIMEType != "image/png" || !strings.Contains(fmt.Sprint(in.Messages[len(in.Messages)-1].Content), "503") {
		t.Fatal("missing complete screenshot or auxiliary OCR")
	}
	raw, err := base64.StdEncoding.DecodeString(in.Image.DataBase64)
	if err != nil {
		t.Fatal("invalid canonical image")
	}
	src, _, a := image.Decode(bytes.NewReader(h.fileData))
	dst, _, b := image.Decode(bytes.NewReader(raw))
	if a != nil || b != nil || src.Bounds() != dst.Bounds() {
		t.Fatal("screenshot dimensions changed")
	}
	for y := 0; y < src.Bounds().Dy(); y++ {
		for x := 0; x < src.Bounds().Dx(); x++ {
			r, g, b, a := src.At(x, y).RGBA()
			rr, gg, bb, aa := dst.At(x, y).RGBA()
			if r != rr || g != gg || b != bb || a != aa {
				t.Fatal("screenshot pixel changed")
			}
		}
	}
}

func TestGrayGeneratedConfigScreenshot(t *testing.T) {
	checkGrayConfigScreenshot(t, func(context.Context, *support.ImageInput) (string, error) {
		return "Client configuration Base URL: example.invalid HTTP 503 Service Unavailable", nil
	})
}

// Explicit offline artifact gate. Opting in on a host lacking a dependency
// fails rather than skipping or falling back to fake OCR.
func TestGrayLocalTesseractConfigScreenshot(t *testing.T) {
	if os.Getenv("ZTAPI_TEST_LOCAL_OCR") != "1" {
		t.Skip("offline candidate OCR gate not selected")
	}
	if runtime.GOOS != "linux" {
		t.Fatal("the candidate OCR adapter requires Linux")
	}
	checkGrayConfigScreenshot(t, LocalTesseractOCR)
}
