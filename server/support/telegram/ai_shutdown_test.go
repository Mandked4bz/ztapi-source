package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	b "github.com/QuantumNous/new-api/support/bridgeapi"
	"github.com/stretchr/testify/require"
)

func runControlMessage(t *testing.T, h *harness, u Update) string {
	t.Helper()
	ctx := context.Background()
	n := len(h.sent)
	require.NoError(t, h.worker.ingest(ctx, []Update{u}))
	var j aiJob
	require.NoError(t, h.db.Where("id=?", u.UpdateID).Take(&j).Error)
	h.worker.handleAI(ctx, j)
	require.NoError(t, h.db.Delete(&j).Error)
	require.Len(t, h.sent, n+1)
	return h.sent[n].Text
}

func TestS90R21ColdControls(t *testing.T) {
	for _, mode := range []string{"off", "removed", "first-revoke", "pause"} {
		t.Run(mode, func(t *testing.T) {
			h := newHarness(t)
			t.Setenv("TELEGRAM_AI_ENABLED", "false")
			if mode == "pause" {
				h, _ = aiHarness(t)
				pause := filepath.Join(t.TempDir(), "pause")
				t.Setenv("TELEGRAM_AI_PAUSE_FILE", pause)
				require.NoError(t, os.WriteFile(pause, nil, 0600))
			}
			if mode == "removed" {
				h, _ = aiHarness(t)
				t.Setenv("TELEGRAM_AI_ALLOW_UIDS", "108")
			}
			gen := strings.Repeat("a", 64)
			var ops []string
			bridge, err := NewBridgeClient(bridgeEndpoint, bytes.Repeat([]byte{5}, 32), &http.Client{Transport: testTransport(func(r *http.Request) (*http.Response, error) {
				var req b.Request
				require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
				require.EqualValues(t, 99, req.TelegramID)
				require.NotNil(t, req.AI)
				ops = append(ops, req.AI.Op)
				result := b.Result{Bound: true, BindingGeneration: gen, AI: &b.AIResult{}}
				switch req.AI.Op {
				case "catalog":
					require.Equal(t, "removed", mode)
					result = b.Result{}
				case "status":
					result.AI.Key = &b.AIKey{Disabled: "disabled"}
				case "revoke":
					require.Equal(t, gen, req.AI.Generation)
				default:
					t.Fatal("unexpected operation", req.AI.Op)
				}
				data, e := json.Marshal(b.Response{Success: true, Data: result})
				require.NoError(t, e)
				return testResponse(200, string(data)), nil
			})})
			require.NoError(t, err)
			h.cfg.SupportActions = true
			h.cfg.Bridge = bridge
			h.restart()
			old := h.client.http.Transport
			var keyboard string
			h.client.http.Transport = testTransport(func(r *http.Request) (*http.Response, error) {
				switch {
				case strings.HasSuffix(r.URL.Path, "/answerCallbackQuery"):
					return testResponse(200, `{"ok":true,"result":true}`), nil
				case strings.HasSuffix(r.URL.Path, "/getUpdates"):
					raw, e := io.ReadAll(r.Body)
					require.NoError(t, e)
					require.Contains(t, string(raw), "callback_query")
					return testResponse(200, `{"ok":true,"result":[]}`), nil
				case strings.HasSuffix(r.URL.Path, "/sendMessage"):
					raw, e := io.ReadAll(r.Body)
					require.NoError(t, e)
					keyboard = string(raw)
					r.Body = io.NopCloser(bytes.NewReader(raw))
				}
				return old.RoundTrip(r)
			})
			_, err = h.client.GetUpdates(context.Background(), 0)
			require.NoError(t, err)
			if mode == "first-revoke" {
				require.Contains(t, runControlMessage(t, h, privateAI(1, "/key revoke")), "已关闭付费 AI")
				require.Equal(t, []string{"status", "revoke"}, ops)
				return
			}
			if mode == "pause" {
				require.NotNil(t, h.worker.ai.acks)
				for _, q := range []b.AIInput{{Op: "offer"}, {Op: "accept", Task: gen}, {Op: "catalog"}, {Op: "invoke", Generation: gen, Task: gen}} {
					require.True(t, q.Valid())
					_, err := bridge.Execute(context.Background(), b.Request{Action: b.AI, TelegramID: 99, AI: &q, IdempotencyKey: "tg-ai:v1:" + q.Task})
					require.ErrorContains(t, err, "AI disabled")
				}
				require.NoError(t, h.worker.ingest(context.Background(), []Update{privateAI(1, "/ai")}))
				var out outbox
				require.NoError(t, h.db.Where("update_id=?", 1).Take(&out).Error)
				require.Equal(t, pausedGrant, out.Text)
				require.Empty(t, ops)
			} else {
				require.Equal(t, pausedGrant, runControlMessage(t, h, privateAI(1, "/ai")))
			}
			require.Contains(t, runControlMessage(t, h, privateAI(2, "/key")), "已有授权仍可关闭")
			require.Contains(t, keyboard, "关闭 AI 消费")
			require.NotContains(t, keyboard, "/key")
			require.Contains(t, keyboard, "ai:off:"+digestAI(gen)[:24])
			var session aiSession
			require.NoError(t, h.db.Where("sender=?", 99).Take(&session).Error)
			require.Equal(t, gen, session.Generation)
			click := func(id int64, g string) string {
				return runControlMessage(t, h, Update{UpdateID: id, Callback: &CallbackQuery{From: User{ID: 99}, Message: &Message{From: &User{ID: h.cfg.BotID}, Chat: Chat{ID: 99, Type: "private"}, MessageID: 100}, ID: "fixture", Data: "ai:off:" + digestAI(g)[:24]}})
			}
			require.Contains(t, click(3, strings.Repeat("b", 64)), "本次未撤销")
			require.NotContains(t, ops, "revoke")
			require.Contains(t, click(4, gen), "已关闭付费 AI")
			require.Equal(t, "revoke", ops[len(ops)-1])
			ctx := context.Background()
			require.NoError(t, h.worker.ingest(ctx, []Update{privateAI(5, "/support")}))
			var queued int64
			require.NoError(t, h.db.Model(&aiJob{}).Where("sender=?", 99).Count(&queued).Error)
			require.Zero(t, queued)
			require.NoError(t, h.worker.flush(ctx))
			var receipt outbox
			require.NoError(t, h.db.Where("update_id=5").Take(&receipt).Error)
			require.Contains(t, receipt.Text, "免费客服")
			require.Equal(t, "sent", receipt.State)
			require.Positive(t, receipt.SentMessageID)
			require.NotContains(t, keyboard, "ai:ai")
			require.NotContains(t, keyboard, "ai:img")
			require.Zero(t, h.provider.calls)
		})
	}
}

func TestS90R21Outage(t *testing.T) {
	for _, command := range []string{"/ai", "/key"} {
		t.Run(command, func(t *testing.T) {
			h, m := aiHarness(t)
			m.invalid = true
			gen := strings.Repeat("a", 64)
			require.NoError(t, h.db.Create(&aiSession{Sender: 99, Generation: gen, Mode: "ai"}).Error)
			require.NoError(t, h.db.Create(&aiDraft{ID: "pending", Sender: 99, Generation: gen, State: "ready", Input: []byte("fixture")}).Error)
			msg := runControlMessage(t, h, privateAI(1, command))
			require.Equal(t, unavailableGrant, msg)
			require.NotContains(t, msg, "授权已撤销")
			var session aiSession
			require.NoError(t, h.db.Where("sender=?", 99).Take(&session).Error)
			require.Equal(t, gen, session.Generation)
			var d aiDraft
			require.NoError(t, h.db.Where("sender=?", 99).Take(&d).Error)
			require.Equal(t, "cancelled", d.State)
			require.Empty(t, d.Input)
			require.Zero(t, m.calls)
			require.Zero(t, h.provider.calls)
		})
	}
}

type pauseOnInvoke struct {
	*mockAI
	pause string
	cut   bool
}

func (m *pauseOnInvoke) Execute(ctx context.Context, r b.Request) (b.Result, error) {
	res, err := m.mockAI.Execute(ctx, r)
	if r.AI.Op == "invoke" {
		if e := os.WriteFile(m.pause, nil, 0600); e != nil {
			return b.Result{}, e
		}
		if m.cut {
			return b.Result{}, io.ErrUnexpectedEOF
		}
	}
	if r.AI.Op == "status" && !b.AIEnabled() && res.AI != nil {
		res.AI.Key.Disabled = "disabled"
	}
	return res, err
}

func TestS90R22Interrupted(t *testing.T) {
	h, m := aiHarness(t)
	w := h.worker
	pause := filepath.Join(t.TempDir(), "pause")
	t.Setenv("TELEGRAM_AI_PAUSE_FILE", pause)
	w.cfg.Bridge = &pauseOnInvoke{m, pause, true}
	ctx := context.Background()
	q := b.AIInput{Generation: strings.Repeat("a", 64), Model: "zt-example", Text: "fixture", Version: "1"}
	j := aiJob{Sender: 99, Message: 7}
	w.dispatchAI(ctx, j, q, "", "")
	require.False(t, b.AIEnabled())
	var task aiTask
	require.NoError(t, h.db.Take(&task).Error)
	require.Equal(t, "interrupted_unconfirmed", task.State)
	require.NoError(t, os.Remove(pause))
	w.dispatchAI(ctx, j, q, "", "")
	require.Equal(t, 1, m.calls)
	require.Zero(t, m.lookup)
	t.Logf("state=%s invokes=%d lookups=%d", task.State, m.calls, m.lookup)
}

func TestS90R22ColdAck(t *testing.T) {
	h, m := aiHarness(t)
	pause := filepath.Join(t.TempDir(), "pause")
	t.Setenv("TELEGRAM_AI_PAUSE_FILE", pause)
	require.NoError(t, os.WriteFile(pause, nil, 0600))
	h.restart()
	w := h.worker
	require.NotNil(t, w.ai.acks)
	require.True(t, w.db.Migrator().HasTable(&aiTask{}))
	gen := strings.Repeat("a", 64)
	require.NoError(t, w.db.Create(&aiSession{Sender: 99, Mode: "chat", Generation: gen, UpdatedAt: w.now()}).Error)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	require.NoError(t, w.ingest(ctx, []Update{privateAI(1, "no deferred call")}))
	var count int64
	require.NoError(t, w.db.Model(&aiJob{}).Count(&count).Error)
	require.Zero(t, count)
	old := aiTask{ID: gen, Sender: 99, Generation: gen, Model: "zt-example", CreatedAt: w.startedAt.Add(-time.Second), ExpiresAt: w.now().Add(time.Hour), State: "dispatched"}
	require.NoError(t, w.claimAI(old, ""))
	state := func() string {
		var row aiTask
		if w.db.Take(&row).Error != nil {
			return ""
		}
		return row.State
	}
	w.ai.acks <- aiAck{99, gen, gen}
	done := make(chan struct{})
	go func() { defer close(done); w.aiLoop(ctx) }()
	defer func() { cancel(); <-done }()
	require.Eventually(t, func() bool { return len(w.ai.acks) == 0 }, 2*time.Second, time.Millisecond)
	require.Never(t, func() bool { return state() != "dispatched" }, 450*time.Millisecond, 20*time.Millisecond)
	require.NoError(t, os.Remove(pause))
	require.True(t, b.AIEnabled())
	require.Eventually(t, func() bool { return state() == "interrupted_unconfirmed" }, 3*time.Second, 20*time.Millisecond)
	cancel()
	<-done
	require.Equal(t, 1, m.lookup)
	require.Zero(t, m.calls)
	require.Zero(t, h.provider.calls)
}

func TestS90R22DeferredDelivery(t *testing.T) {
	h, m := aiHarness(t)
	w := h.worker
	pause := filepath.Join(t.TempDir(), "pause")
	t.Setenv("TELEGRAM_AI_PAUSE_FILE", pause)
	w.cfg.Bridge = &pauseOnInvoke{m, pause, false}
	ctx := context.Background()
	q := b.AIInput{Generation: strings.Repeat("a", 64), Model: "zt-example", Text: "fixture", Version: "1"}
	j := aiJob{Sender: 99, Message: 7}
	w.dispatchAI(ctx, j, q, "", "")
	require.False(t, b.AIEnabled())
	var task aiTask
	require.NoError(t, h.db.Take(&task).Error)
	require.Equal(t, deliveryPending, task.State)
	require.Equal(t, "answer", task.Text)
	require.Len(t, h.sent, 1) // processing notice, not the result
	require.NoError(t, os.Remove(pause))
	h.now = task.Next.Add(time.Second)
	w.deliver(ctx, task)
	require.NoError(t, h.db.Take(&task).Error)
	require.Equal(t, "delivered", task.State)
	require.Len(t, h.sent, 2)
	require.Contains(t, h.sent[1].Text, "answer")
	require.Equal(t, 1, m.calls)
	require.Zero(t, m.lookup)
}
