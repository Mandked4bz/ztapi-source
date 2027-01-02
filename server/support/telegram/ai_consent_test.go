package telegram

import (
	"context"
	b "github.com/QuantumNous/new-api/support/bridgeapi"
	"github.com/stretchr/testify/require"
	"net/http"
	"strings"
	"testing"
)

type consentBridge struct {
	mockAI
	active   bool
	accepted int
}

func (c *consentBridge) Execute(ctx context.Context, r b.Request) (b.Result, error) {
	if r.AI == nil {
		return b.Result{}, nil
	}
	gen := strings.Repeat("a", 64)
	res := b.Result{Bound: true, AI: &b.AIResult{}, BindingGeneration: gen}
	switch r.AI.Op {
	case "offer":
		res.AI.Consent = strings.Repeat("b", 32)
	case "accept":
		if r.AI.Task != digestAI(strings.Repeat("b", 32)) || c.active {
			return b.Result{}, nil
		}
		c.active = true
		c.accepted++
	case "revoke":
		c.active = false
	default:
		if c.active {
			return c.mockAI.Execute(ctx, r)
		}
	}
	return res, nil
}

func TestS90R2PrivateButton(t *testing.T) {
	ctx := context.Background()
	h, _ := aiHarness(t)
	w := h.worker
	a := &consentBridge{}
	w.cfg.Bridge = a
	old := w.client.http.Transport
	w.client.http.Transport = testTransport(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/answerCallbackQuery") {
			return testResponse(200, `{"ok":true,"result":true}`), nil
		}
		return old.RoundTrip(r)
	})
	run := func(u Update, enabled bool) {
		require.NoError(t, w.ingest(ctx, []Update{u}))
		var jobs []aiJob
		require.NoError(t, h.db.Where("id=?", u.UpdateID).Find(&jobs).Error)
		if !enabled {
			require.Empty(t, jobs)
			return
		}
		require.Len(t, jobs, 1)
		w.handleAI(ctx, jobs[0])
		require.NoError(t, h.db.Delete(&jobs[0]).Error)
	}
	run(privateAI(71, "/ai"), true)
	require.Contains(t, h.sent[len(h.sent)-1].Text, "本人 ZTAPI 余额")
	require.Zero(t, a.accepted)
	cb := func(n int64, chat Chat, data string) Update {
		return Update{UpdateID: n, Callback: &CallbackQuery{From: User{ID: 99}, Message: &Message{From: &User{ID: w.cfg.BotID}, Chat: chat, MessageID: 100}, ID: "fixture", Data: "ai:" + data}}
	}
	click := "agree:" + strings.Repeat("b", 32)
	run(cb(72, Chat{-8, "group"}, click), false)
	run(cb(73, Chat{100, "private"}, click), false)
	ok := cb(74, Chat{99, "private"}, click)
	run(ok, true)
	run(ok, false)
	require.Equal(t, 1, a.accepted)
	require.Zero(t, a.calls)
	run(cb(75, Chat{99, "private"}, modelCallback(b.AIModel{ID: "a", Version: "1", Vision: true}, strings.Repeat("a", 64), -1)), true)
	require.Zero(t, a.calls)
	run(privateAI(76, "question"), true)
	require.Equal(t, 1, a.calls)
	run(cb(77, Chat{99, "private"}, "off:"+digestAI(strings.Repeat("a", 64))[:24]), true)
	require.False(t, a.active)
	require.Equal(t, 1, a.calls)
}

func TestS90R2LargePrompt(t *testing.T) {
	ctx := context.Background()
	h, a := aiHarness(t)
	w := h.worker
	w.handleAI(ctx, aiJob{Sender: 99, Command: "ai"})
	w.handleAI(ctx, aiJob{Sender: 99, Data: modelCallback(b.AIModel{ID: "a", Version: "1", Vision: true}, strings.Repeat("a", 64), -1)})
	w.handleAI(ctx, aiJob{ID: 92, Message: 32, Sender: 99, Text: strings.Repeat("测试", 1800)})
	require.Zero(t, a.calls)
	var d aiDraft
	require.NoError(t, h.db.Where("state='ready'").Take(&d).Error)
	for i := 0; i < 2; i++ {
		w.handleAI(ctx, aiJob{ID: 93, Sender: 99, Data: "c:" + d.ID})
	}
	require.Equal(t, 1, a.calls)
	require.True(t, needsUsageConfirmation(b.AIInput{Media: make([]byte, 257<<10)}))
}
