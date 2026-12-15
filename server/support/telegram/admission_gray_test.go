// Copyright (C) 2026 QuantumNous. SPDX-License-Identifier: AGPL-3.0-or-later
package telegram

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/support"
	"github.com/stretchr/testify/require"
)

func grayHarness(t *testing.T, ocr func(context.Context, *support.ImageInput) (string, error)) (*harness, *fakeProvider, *int) {
	t.Helper()
	h := newHarness(t)
	p := &fakeProvider{}
	h.cfg.GrayChatID = h.message(1, 9, "").Message.Chat.ID
	h.cfg.GrayProvider, h.cfg.GrayChannelID, h.cfg.LocalOCR = p, 19, ocr
	h.cfg.GrayModel, h.cfg.GraySupplier = support.HaikuModel, "xcloud"
	h.restart()
	h.enable()
	n := new(int)
	old := h.client.http.Transport
	h.client.http.Transport = testTransport(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/getFile") {
			(*n)++
		}
		return old.RoundTrip(r)
	})
	pixels := image.NewGray(image.Rect(0, 0, 21, 15))
	pixels.SetGray(13, 8, color.Gray{Y: 183})
	var fixture bytes.Buffer
	if err := png.Encode(&fixture, pixels); err != nil {
		t.Fatal(err)
	}
	h.fileData = fixture.Bytes()
	return h, p, n
}

func grayPhoto(h *harness, id, sender int64, caption string) Update {
	u := h.message(id, sender, "")
	u.Message.Photo = []PhotoSize{{FileID: "synthetic-image", Width: 2, Height: 2, FileSize: int64(len(h.fileData))}}
	u.Message.Caption = caption
	return u
}

func TestGrayUndirectedPhrasesDoNotConsumeAdmission(t *testing.T) {
	h, p, downloads := grayHarness(t, func(context.Context, *support.ImageInput) (string, error) { return "HTTP 503", nil })
	h.step(h.message(2, h.cfg.OwnerID, "🔥 ZTAPI 更新 | 新旗舰 zt-gpt-6.3-astra 上线，$2 / 10 U / 9 元，Codex / Claude / 客户端 / 渠道"),
		h.message(3, 9, "Claude Code 报错 HTTP 429"), grayPhoto(h, 4, 10, "接口错误"))
	var n int64
	if err := h.db.Model(&grayAdmission{}).Count(&n).Error; err != nil || n != 0 || p.calls != 0 || h.provider.calls != 0 || *downloads != 0 || len(h.sent) != 0 {
		t.Fatal("unaddressed traffic took a slot, downloaded media or received a reply")
	}
	if err := h.db.Model(&inbox{}).Where("update_id >= ? AND state = ? AND text = ?", 2, "done", "").Count(&n).Error; err != nil || n != 3 {
		t.Fatal("silent updates were not durably consumed")
	}
}

func TestGrayQianxingResponsesKeepsOCRBeforeDispatch(t *testing.T) {
	ocr := "API_KEY: synthetic-key-must-not-be-forwarded"
	h, _, downloads := grayHarness(t, func(context.Context, *support.ImageInput) (string, error) { return ocr, nil })
	cfg := support.ProviderConfig{Endpoint: "https://fast.qianxing.pro/v1/responses", Supplier: "qianxing",
		Model: support.QianxingGPT62Sol, ChannelID: 13, APIKey: "synthetic-test-dedicated-key",
		Group: "codex-\u7a33\u5b9a-\u514d\u8d39fast\u6a21\u5f0f", VisionEnabled: true,
		QuoteEvidence: "qianxing_codex_dedicated_20261215:USD0.20_CNYperU6.63"}
	calls := 0
	provider, err := support.NewHTTPProvider(cfg, &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		require.Equal(t, "/v1/responses", r.URL.Path)
		var wire map[string]any
		require.NoError(t, common.DecodeJson(r.Body, &wire))
		items := wire["input"].([]any)
		parts := items[len(items)-1].(map[string]any)["content"].([]any)
		require.Contains(t, parts[0].(map[string]any)["text"], "fixture-code HTTP 503")
		require.Equal(t, "input_image", parts[1].(map[string]any)["type"])
		require.Contains(t, parts[1].(map[string]any)["image_url"], "data:image/png;base64,")
		return testResponse(200, `{"id":"resp_test","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"HTTP 503"}]}],"usage":{"input_tokens":21,"output_tokens":5,"total_tokens":26,"input_tokens_details":{"cached_tokens":0},"output_tokens_details":{"reasoning_tokens":0}}}`), nil
	})})
	require.NoError(t, err)
	h.cfg.GrayProvider, h.cfg.GrayChannelID = provider, 13
	h.cfg.GraySupplier, h.cfg.GrayModel = cfg.Supplier, cfg.Model
	h.restart()
	h.step(grayPhoto(h, 2, 9, "@ztapi_bot"))
	require.Zero(t, calls)
	ocr = "fixture-code HTTP 503"
	h.step(grayPhoto(h, 3, 9, "@ztapi_bot"))
	require.Equal(t, 2, *downloads)
	require.Equal(t, 1, calls)
	var count int64
	require.NoError(t, h.db.Table("support_calls").Where("channel_id = ? AND supplier = ? AND model = ?", 13, cfg.Supplier, cfg.Model).Count(&count).Error)
	require.EqualValues(t, 1, count)
}

func TestGrayImagePrivacyBeforePersistence(t *testing.T) {
	for _, mode := range []string{"ocr-secret", "caption-secret", "bill", "ocr-error", "ocr-empty", "ocr-garbage", "ordinary", "other-target", "stale", "bot", "disabled", "outside"} {
		t.Run(mode, func(t *testing.T) {
			h, p, downloads := grayHarness(t, func(context.Context, *support.ImageInput) (string, error) {
				switch mode {
				case "ocr-secret":
					return "API_KEY: synthetic-secret-example", nil
				case "bill":
					return "账户余额 CNY 123.45", nil
				case "ocr-error":
					return "HTTP 403", errors.New("unreadable")
				case "ocr-empty":
					return "", nil
				case "ocr-garbage":
					return "???", nil
				}
				return "synthetic landscape", nil
			})
			u := grayPhoto(h, 2, 9, "@ztapi_bot synthetic-caption")
			switch mode {
			case "caption-secret":
				u.Message.Caption += " password=synthetic-secret-example"
			case "ordinary":
				u.Message.Caption = ""
			case "other-target":
				u.Message.Caption = ""
				u.Message.ReplyToMessage = &Message{From: &User{ID: 99}}
			case "stale":
				u.Message.Date -= 180
			case "bot":
				u.Message.From.IsBot = true
			case "disabled":
				h.step(h.message(2, h.cfg.OwnerID, "/support_off"))
				u.UpdateID = 3
			case "outside":
				u.Message.Chat.ID--
			}
			h.step(u)
			h.step(u)
			var row inbox
			if err := h.db.Take(&row, "update_id = ?", u.UpdateID).Error; err != nil {
				t.Fatal(err)
			}
			if row.FileID != "" || row.Text != "" || p.calls != 0 || h.provider.calls != 0 {
				t.Fatal("rejected update retained content or reached a provider")
			}
			switch mode {
			case "caption-secret", "other-target", "ordinary", "stale", "bot", "disabled", "outside":
				if *downloads != 0 {
					t.Fatal("retrieved excluded media")
				}
			default:
				if *downloads != 1 {
					t.Fatal("missing or repeated local inspection")
				}
			}
		})
	}
}

func TestGrayFullImageAndOCRReachOnlyGrayRoute(t *testing.T) {
	h, p, _ := grayHarness(t, func(context.Context, *support.ImageInput) (string, error) { return "HTTP 502 gateway error", nil })
	h.fileData = append(h.fileData, []byte("synthetic-trailing-metadata")...)
	h.step(grayPhoto(h, 2, 9, "@ztapi_bot"))
	if p.calls != 1 || h.provider.calls != 0 {
		t.Fatal("wrong model routing")
	}
	in := p.inputs[0]
	if in.Image == nil || !strings.Contains(fmt.Sprint(in.Messages[len(in.Messages)-1].Content), "HTTP 502 gateway error") {
		t.Fatal("missing image or auxiliary text")
	}
	raw, err := base64.StdEncoding.DecodeString(in.Image.DataBase64)
	if err != nil || bytes.Contains(raw, []byte("synthetic-trailing-metadata")) {
		t.Fatal("unsafe image payload")
	}
	got, _, e := image.Decode(bytes.NewReader(raw))
	src, _, e2 := image.Decode(bytes.NewReader(h.fileData))
	if e != nil || e2 != nil || got.Bounds() != src.Bounds() {
		t.Fatal("image resized or undecodable")
	}
	for y := 0; y < src.Bounds().Dy(); y++ {
		for x := 0; x < src.Bounds().Dx(); x++ {
			a, b, c, d := src.At(x, y).RGBA()
			aa, bb, cc, dd := got.At(x, y).RGBA()
			if a != aa || b != bb || c != cc || d != dd {
				t.Fatal("image pixels changed")
			}
		}
	}
	var n int64
	if err = h.db.Table("support_calls").Where("model = ? AND channel_id = ?", "claude-haiku-5-5", 19).Count(&n).Error; err != nil || n != 1 {
		t.Fatal("receipt route mismatch")
	}
}

func TestGrayPhotoNeedsDirectAddressEvenInTroubleshootingContext(t *testing.T) {
	h, p, _ := grayHarness(t, func(context.Context, *support.ImageInput) (string, error) { return "neutral synthetic screenshot", nil })
	h.step(h.message(2, 9, "@ztapi_bot 连不上"))
	other := grayPhoto(h, 3, 10, "")
	topic := grayPhoto(h, 4, 9, "")
	topic.Message.MessageThreadID = 2
	h.step(other, topic, grayPhoto(h, 5, 9, ""))
	if p.calls != 1 {
		t.Fatal("history authorized an undirected image")
	}
	h.now = h.now.Add(3 * time.Minute)
	h.step(grayPhoto(h, 6, 9, ""))
	if p.calls != 1 {
		t.Fatal("expired context admitted image")
	}
}

func TestGraySlidingWindowsBeforeMediaAndReplay(t *testing.T) {
	h, _, downloads := grayHarness(t, func(context.Context, *support.ImageInput) (string, error) { return "neutral synthetic scene", nil })
	id := int64(2)
	start := h.now
	for batch := 0; batch < 5; batch++ {
		for j := 0; j < 4; j++ {
			u := grayPhoto(h, id, 9, "@ztapi_bot")
			h.step(u)
			h.step(u)
			id++
		}
		if *downloads != 3*(batch+1) {
			t.Fatal("minute boundary or replay consumed wrong number of downloads")
		}
		h.now = h.now.Add(time.Minute)
		h.restart()
	}
	h.step(grayPhoto(h, id, 9, "@ztapi_bot"))
	id++
	if *downloads != 15 {
		t.Fatal("hourly limit lost on restart")
	}
	h.step(grayPhoto(h, id, 10, "@ztapi_bot"))
	id++
	if *downloads != 16 {
		t.Fatal("different actor throttled")
	}
	h.now = start.Add(time.Hour)
	h.step(grayPhoto(h, id, 9, "@ztapi_bot"))
	if *downloads != 17 {
		t.Fatal("hour boundary failed")
	}
}

func TestGrayHistoryOnlyRecentTrouble(t *testing.T) {
	h, p, _ := grayHarness(t, func(context.Context, *support.ImageInput) (string, error) { return "HTTP 503", nil })
	h.step(h.message(2, 9, "@ztapi_bot synthetic-old-marker"))
	h.now = h.now.Add(4 * time.Minute)
	h.step(h.message(3, 9, "@ztapi_bot 连不上 synthetic-recent-marker"))
	h.step(grayPhoto(h, 4, 9, "@ztapi_bot"))
	if p.calls != 3 {
		t.Fatal("missing gray request")
	}
	ctx := fmt.Sprint(p.inputs[2].Messages)
	if strings.Contains(ctx, "synthetic-old-marker") || !strings.Contains(ctx, "synthetic-recent-marker") {
		t.Fatal("history exceeds the relevant troubleshooting scope")
	}
}

func TestGrayRecoveryChangedImageNeverDispatched(t *testing.T) {
	h, p, downloads := grayHarness(t, func(context.Context, *support.ImageInput) (string, error) { return "HTTP 503", nil })
	u := grayPhoto(h, 2, 9, "@ztapi_bot")
	if err := h.worker.ingest(context.Background(), []Update{u}); err != nil {
		t.Fatal(err)
	}
	h.now = h.now.Add(time.Second)
	h.restart()
	h.fileData = testImage(t, "jpeg")
	h.step(u)
	if p.calls != 0 || *downloads != 1 {
		t.Fatal("recovery reused unverified replacement image")
	}
}

func TestGrayProductReplyKeepsTroubleshootingContext(t *testing.T) {
	h, p, _ := grayHarness(t, func(context.Context, *support.ImageInput) (string, error) { return "neutral synthetic screenshot", nil })
	h.step(h.message(2, 9, "@ztapi_bot 一直转圈"))
	h.step(h.message(3, 9, "@ztapi_bot Cherry Studio"))
	h.step(grayPhoto(h, 4, 9, "@ztapi_bot"))
	if p.calls != 3 || p.inputs[2].Image == nil {
		t.Fatal("client-only answer broke recent troubleshooting context")
	}
}

func TestGrayLegacyPrivateAndNonGrayTextKeepProvider(t *testing.T) {
	h, p, _ := grayHarness(t, func(context.Context, *support.ImageInput) (string, error) { return "HTTP 403", nil })
	dm := h.message(2, 9, "用不了")
	dm.Message.Chat = Chat{ID: 9, Type: "private"}
	other := h.message(3, 10, "@ztapi_bot 接口超时")
	other.Message.Chat.ID--
	if err := h.db.Create(&group{ChatID: other.Message.Chat.ID, Enabled: true}).Error; err != nil {
		t.Fatal(err)
	}
	h.step(dm, other)
	if p.calls != 0 || h.provider.calls != 2 {
		t.Fatal("gray model used out of scope")
	}
}

func TestGrayConcurrentRateClaims(t *testing.T) {
	h, _, _ := grayHarness(t, func(context.Context, *support.ImageInput) (string, error) { return "", nil })
	var wg sync.WaitGroup
	results := make(chan bool, 12)
	for i := int64(0); i < 12; i++ {
		wg.Add(1)
		go func(id int64) {
			defer wg.Done()
			ok, err := h.worker.reserveGray(context.Background(), inbox{UpdateID: id, SenderID: 41})
			if err != nil {
				t.Error("reservation failed")
			}
			results <- ok
		}(i + 30)
	}
	wg.Wait()
	close(results)
	n := 0
	for ok := range results {
		if ok {
			n++
		}
	}
	if n != 3 {
		t.Fatal("concurrent sliding window not atomic")
	}
}

func TestGrayShutdownCommandBeforeMediaInSamePoll(t *testing.T) {
	h, p, downloads := grayHarness(t, func(context.Context, *support.ImageInput) (string, error) { return "HTTP 504", nil })
	h.step(h.message(2, h.cfg.OwnerID, "/support_off"), grayPhoto(h, 3, 9, "@ztapi_bot"))
	if p.calls != 0 || *downloads != 0 {
		t.Fatal("pending group shutdown did not stop retrieval")
	}
}

func TestGrayDiskGuardBeforePhoto(t *testing.T) {
	h, p, downloads := grayHarness(t, func(context.Context, *support.ImageInput) (string, error) { return "HTTP 504", nil })
	h.worker.cfg.AdmitWrite = func() error { return errors.New("synthetic pressure") }
	u := grayPhoto(h, 2, 9, "@ztapi_bot")
	if h.worker.ingest(context.Background(), []Update{u}) == nil || p.calls != 0 || *downloads != 0 {
		t.Fatal("admission under disk pressure")
	}
}
