package telegram

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/QuantumNous/new-api/support"
	b "github.com/QuantumNous/new-api/support/bridgeapi"
	"github.com/stretchr/testify/require"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

type r1Bridge struct {
	catalog        []b.AIModel
	gen            string
	calls, invokes int
}

func (a *r1Bridge) Execute(_ context.Context, r b.Request) (b.Result, error) {
	if r.Action != b.AI {
		return b.Result{}, nil
	}
	a.calls++
	if r.AI.Op == "invoke" {
		a.invokes++
	}
	if a.gen == "" {
		return b.Result{}, nil
	}
	return b.Result{Bound: true, BindingGeneration: a.gen, AI: &b.AIResult{Key: &b.AIKey{ID: 1, Name: "private-fixture"}, Models: a.catalog}}, nil
}

func TestS90R1GroupStep(t *testing.T) {
	for _, gray := range []bool{false, true} {
		t.Run(fmt.Sprint("gray=", gray), func(t *testing.T) {
			h := newHarness(t)
			a := &r1Bridge{}
			p := &fakeProvider{}
			ocr, meta, downloads := 0, 0, 0
			t.Setenv("TELEGRAM_AI_ENABLED", "true")
			h.cfg.AISpool = t.TempDir()
			require.NoError(t, os.Chmod(h.cfg.AISpool, 0700))
			h.cfg.SupportActions = true
			h.cfg.Bridge = a
			if gray {
				h.cfg.GrayChatID = h.message(1, 9, "").Message.Chat.ID
				h.cfg.GrayProvider, h.cfg.GrayChannelID = p, 19
				h.cfg.GrayModel, h.cfg.GraySupplier = support.HaikuModel, "xcloud"
				h.cfg.LocalOCR = func(context.Context, *support.ImageInput) (string, error) { ocr++; return "503", nil }
			}
			h.restart()
			h.enable()
			if !gray {
				require.NoError(t, h.db.AutoMigrate(&grayAdmission{}))
			}
			old := h.client.http.Transport
			var wire string
			h.client.http.Transport = testTransport(func(r *http.Request) (*http.Response, error) {
				if strings.HasSuffix(r.URL.Path, "/getFile") {
					meta++
				}
				if strings.HasPrefix(r.URL.Path, "/file/") {
					downloads++
				}
				if wire != "" && strings.HasSuffix(r.URL.Path, "/getUpdates") {
					return testResponse(200, wire), nil
				}
				return old.RoundTrip(r)
			})
			check := func(id int64, hint bool) {
				var row inbox
				require.NoError(t, h.db.Where("update_id=?", id).Take(&row).Error)
				require.Equal(t, "done", row.State)
				require.Empty(t, row.FileID)
				require.Empty(t, row.BindToken)
				require.Zero(t, meta+downloads+ocr+a.calls+h.provider.calls+p.calls)
				for _, v := range []any{&aiJob{}, &aiTask{}, &grayAdmission{}} {
					var n int64
					require.NoError(t, h.db.Model(v).Count(&n).Error)
					require.Zero(t, n)
				}
				if hint {
					require.Len(t, h.sent, 1, "update %d", id)
					require.Equal(t, privateAIHint, h.sent[0].Text)
				} else {
					require.Empty(t, h.sent)
				}
				h.sent = nil
			}
			for i, caption := range []string{"picture", "reply", "/img", "/img@ztapi_bot draw", "/img", "@ztapi_bot /img draw", "@ZTAPI_BOT /key", "/ai", "/models@ztapi_bot", "/new@ztapi_bot", "/support@ztapi_bot", "/resend@ztapi_bot"} {
				id := int64(10 + i)
				u := grayPhoto(h, id, 9, caption)
				if i == 1 || i == 4 || i == 7 {
					target := h.cfg.BotID
					if i == 1 {
						target = 123
					}
					u.Message.ReplyToMessage = &Message{From: &User{ID: target}}
				}
				h.step(u)
				check(id, i >= 3)
			}
			cb := grayPhoto(h, 30, 9, "/img")
			cb.Message.From = &User{ID: h.cfg.BotID, IsBot: true}
			h.step(Update{UpdateID: 30, Callback: &CallbackQuery{ID: "forged", Message: cb.Message, From: User{ID: 9}, Data: "ai:img"}})
			check(30, false)
			for i, field := range []string{"channel_post", "edited_channel_post", "message"} {
				id := int64(40 + i)
				u := grayPhoto(h, id, 9, "@ztapi_bot /img")
				u.Message.Chat.Type = "channel"
				m, e := json.Marshal(u.Message)
				require.NoError(t, e)
				wire = fmt.Sprintf(`{"ok":true,"result":[{"update_id":%d,"%s":%s}]}`, id, field, m)
				h.step()
				check(id, false)
			}
		})
	}
}

func TestS90R1FreeMenu(t *testing.T) {
	h, _ := aiHarness(t)
	w := h.worker
	a := &r1Bridge{}
	w.cfg.Bridge = a
	var sent []map[string]json.RawMessage
	w.client.http.Transport = testTransport(func(r *http.Request) (*http.Response, error) {
		require.True(t, strings.HasSuffix(r.URL.Path, "/sendMessage"))
		var body map[string]json.RawMessage
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		sent = append(sent, body)
		return testResponse(200, `{"ok":true,"result":{"message_id":1}}`), nil
	})
	for _, gen := range []string{"", strings.Repeat("a", 64), ""} {
		a.gen = gen
		w.handleAI(context.Background(), aiJob{Sender: 99, Command: "support"})
	}
	require.Len(t, sent, 3)
	require.NotContains(t, sent[0], "reply_markup")
	require.Contains(t, string(sent[1]["reply_markup"]), "ai:ai")
	require.Contains(t, string(sent[1]["reply_markup"]), "ai:img")
	require.NotContains(t, sent[2], "reply_markup")
	require.Zero(t, a.invokes)
}

func TestS90R1Buttons(t *testing.T) {
	h, _ := aiHarness(t)
	w := h.worker
	ctx := context.Background()
	gen := strings.Repeat("a", 64)
	model := b.AIModel{ID: "zt-nano-banana-pro", Version: "snapshot-v1", Options: []b.AIOption{{Size: "768x1376", Quality: "standard", Ratio: "9:16", Price: "0.08", EditPrice: "0.08"}}}
	a := &r1Bridge{catalog: []b.AIModel{model}, gen: gen}
	w.cfg.Bridge = a
	answers := 0
	old := w.client.http.Transport
	w.client.http.Transport = testTransport(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/answerCallbackQuery") {
			answers++
			return testResponse(200, `{"ok":true,"result":true}`), nil
		}
		return old.RoundTrip(r)
	})
	click := func(data string) string {
		n, before := answers, len(h.sent)
		require.LessOrEqual(t, len("ai:"+data), 64)
		w.handleAI(ctx, aiJob{Sender: 99, Callback: "test", Data: data})
		require.Equal(t, n+1, answers)
		require.Greater(t, len(h.sent), before)
		return h.sent[len(h.sent)-1].Text
	}
	for _, nav := range []string{"ai", "img", "models", "key"} {
		w.handleAI(ctx, aiJob{Sender: 99, Command: "support"})
		msg := click(nav)
		if nav == "key" {
			require.NotContains(t, msg, "private-fixture")
			require.Contains(t, msg, "付费 AI 已开启")
		} else {
			require.Contains(t, msg, "选择模型")
		}
	}
	i := 0
	for _, kind := range []string{"model", "option", "confirm"} {
		for _, scenario := range []string{"disabled", "switched", "revoked", "price", "spec", "version"} {
			i++
			a.gen = gen
			a.catalog = []b.AIModel{model}
			require.Contains(t, click("img"), "选择模型")
			require.Contains(t, click(modelCallback(model, gen, -1)), "选择规格")
			require.Contains(t, click(modelCallback(model, gen, 0)), "确认报价")
			w.handleAI(ctx, aiJob{ID: int64(i), Message: i, Sender: 99, Text: "draw"})
			var d aiDraft
			require.NoError(t, h.db.Where("state='ready'").Take(&d).Error)
			data := map[string]string{"model": modelCallback(model, gen, -1), "option": modelCallback(model, gen, 0), "confirm": "c:" + d.ID}[kind]
			want := stalePrice
			a.catalog[0].Options = append([]b.AIOption{}, model.Options...)
			switch scenario {
			case "disabled":
				a.catalog = nil
				want = staleModel
			case "switched":
				a.gen = strings.Repeat("b", 64)
				want = staleGrant
			case "revoked":
				a.gen = ""
				want = staleGrant
			case "price":
				a.catalog[0].Options[0].Price = "0.09"
			case "spec":
				a.catalog[0].Options[0].Size = "1024x1024"
			case "version":
				a.catalog[0].Version = "snapshot-v2"
			}
			require.Equal(t, want, click(data), kind+scenario)
			require.Zero(t, a.invokes)
			var n int64
			require.NoError(t, h.db.Model(&aiTask{}).Count(&n).Error)
			require.Zero(t, n)
			require.NoError(t, h.db.Where("id=?", d.ID).Take(&d).Error)
			require.Equal(t, "cancelled", d.State)
			require.Empty(t, d.Input)
		}
	}
	t.Logf("stale=18 invokes=%d callbacks=%d", a.invokes, answers)
}

func TestS90R1AckBounded(t *testing.T) {
	h, _ := aiHarness(t)
	w := h.worker
	for i := 0; i < cap(w.ai.acks); i++ {
		w.ai.acks <- aiAck{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		w.dispatchAI(ctx, aiJob{Sender: 99, Message: 7}, b.AIInput{Generation: strings.Repeat("a", 64), Model: "a", Version: "1", Text: "hello"}, "", "")
	}()
	select {
	case <-done:
		require.Len(t, h.sent, 2)
	case <-ctx.Done():
		t.Fatal("ACK blocked delivery")
	}
}
