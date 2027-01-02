package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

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
	for _, mode := range []string{"off", "removed", "first-revoke"} {
		t.Run(mode, func(t *testing.T) {
			h := newHarness(t)
			t.Setenv("TELEGRAM_AI_ENABLED", "false")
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
			require.Equal(t, pausedGrant, runControlMessage(t, h, privateAI(1, "/ai")))
			require.Contains(t, runControlMessage(t, h, privateAI(2, "/key")), "已有授权仍可关闭")
			require.Contains(t, keyboard, "关闭付费 AI")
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
			require.Contains(t, runControlMessage(t, h, privateAI(5, "/support")), "免费客服")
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
