package telegram

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	b "github.com/QuantumNous/new-api/support/bridgeapi"
	"github.com/stretchr/testify/require"
)

type homeBridge struct {
	consentBridge
	started, release chan struct{}
	outside          bool
}

func (a *homeBridge) Execute(ctx context.Context, r b.Request) (b.Result, error) {
	if r.Action == "binding_status" {
		return b.Result{Bound: true, BindingGeneration: strings.Repeat("a", 64)}, nil
	}
	if r.Action == "claim_binding" {
		return b.Result{Pending: true}, nil
	}
	if r.AI == nil {
		return b.Result{}, nil
	}
	if r.AI.Op == "invoke" && a.started != nil {
		close(a.started)
		select {
		case <-a.release:
		case <-ctx.Done():
			return b.Result{}, ctx.Err()
		}
	}
	if a.outside && r.AI.Op == "catalog" {
		return b.Result{}, nil
	}
	res, err := a.consentBridge.Execute(ctx, r)
	if res.AI != nil && res.AI.Key != nil {
		res.AI.Models = []b.AIModel{{ID: "text", Version: "v1", Family: "testchat"}, {ID: "image", Options: []b.AIOption{{Price: "0.1"}}}}
	}
	return res, err
}

func homeClick(id int64, w *Worker, data string) Update {
	return Update{UpdateID: id, Callback: &CallbackQuery{ID: "fixture", Data: "ai:" + data, From: User{ID: 99}, Message: &Message{From: &User{ID: w.cfg.BotID}, Chat: Chat{99, "private"}, MessageID: 10}}}
}

func TestS90R3ExitDuringInvoke(t *testing.T) {
	for _, action := range []string{"/support", "button", "/start", "/binding", "/handoff", "/start bind_invalid"} {
		t.Run(action, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			h, _ := aiHarness(t)
			w := h.worker
			a := &homeBridge{started: make(chan struct{}), release: make(chan struct{})}
			a.active = true
			w.cfg.Bridge = a
			s := aiSession{Sender: 99, Mode: "ai", Model: "text", Version: "v1", Generation: strings.Repeat("a", 64), UpdatedAt: w.now()}
			require.NoError(t, h.db.Create(&s).Error)
			require.NoError(t, w.ingest(ctx, []Update{privateAI(20, "slow")}))
			var j aiJob
			require.NoError(t, h.db.First(&j).Error)
			done := make(chan struct{})
			go func() { defer close(done); w.handleAI(ctx, j) }()
			select {
			case <-a.started:
			case <-ctx.Done():
				t.Fatal("no invoke")
			}
			d := aiDraft{ID: "draft", Sender: 99, State: "ready", Input: []byte("synthetic")}
			require.NoError(t, h.db.Create(&d).Error)
			out := privateAI(21, action)
			if action == "button" {
				out = homeClick(21, w, "support")
			}
			photo := privateAI(23, "")
			photo.Message.Photo = []PhotoSize{{FileID: "fixture", Width: 8, Height: 8}}
			require.NoError(t, w.ingest(ctx, []Update{out, privateAI(22, "free help"), photo}))
			var count int64
			empty := func() {
				require.NoError(t, h.db.Model(&aiSession{}).Count(&count).Error)
				require.Zero(t, count)
			}
			empty()
			require.NoError(t, h.db.First(&d).Error)
			require.Equal(t, "cancelled", d.State)
			require.Empty(t, d.Input)
			require.Error(t, w.saveAIState(99, &s))
			require.Error(t, w.saveAIState(99, &aiDraft{Sender: 99, ID: "stale", State: "ready"}))
			require.NoError(t, h.db.Model(&aiJob{}).Count(&count).Error)
			require.EqualValues(t, 1, count)
			close(a.release)
			<-done
			require.NoError(t, h.db.Delete(&j).Error)
			empty()
			require.NoError(t, w.ingest(ctx, []Update{privateAI(24, "still free")}))
			require.NoError(t, h.db.Model(&inbox{}).Where("update_id IN (22,23,24) AND state='queued' AND sender_id=99").Count(&count).Error)
			require.EqualValues(t, 3, count)
			require.NoError(t, h.db.Model(&aiJob{}).Count(&count).Error)
			require.Zero(t, count)
			require.Equal(t, 1, a.calls)
			require.NoError(t, h.db.Model(&aiTask{}).Count(&count).Error)
			require.EqualValues(t, 1, count)
			if action == "button" || action == "/support" {
				require.NoError(t, w.flush(ctx))
				var receipt outbox
				require.NoError(t, h.db.Where("update_id=21").Take(&receipt).Error)
				require.Equal(t, freeHomeReply, receipt.Text)
				require.Equal(t, "sent", receipt.State)
				require.Positive(t, receipt.SentMessageID)
			}
		})
	}
}

func TestS90R3Rollback(t *testing.T) {
	h, _ := aiHarness(t)
	w := h.worker
	require.NoError(t, h.db.Create(&aiSession{Sender: 99, Mode: "ai"}).Error)
	require.NoError(t, h.db.Create(&aiDraft{Sender: 99, ID: "hold", State: "ready"}).Error)
	require.NoError(t, h.db.Exec("CREATE TRIGGER fail_exit BEFORE UPDATE ON telegram_ai_drafts BEGIN SELECT RAISE(ABORT,'test'); END").Error)
	var before, after cursor
	require.NoError(t, h.db.First(&before).Error)
	require.Error(t, w.ingest(context.Background(), []Update{privateAI(20, "/support"), privateAI(21, "free help")}))
	require.NoError(t, h.db.First(&after).Error)
	require.Equal(t, before.Offset, after.Offset)
	require.NoError(t, h.db.First(&aiSession{}).Error)
	var n int64
	require.NoError(t, h.db.Model(&outbox{}).Count(&n).Error)
	require.Zero(t, n)
	require.NoError(t, h.db.Model(&aiJob{}).Count(&n).Error)
	require.Zero(t, n)
}

func TestS90R3Home(t *testing.T) {
	ctx := context.Background()
	h, _ := aiHarness(t)
	w := h.worker
	a := &homeBridge{}
	w.cfg.Bridge = a
	w.cfg.BindingKey = []byte(strings.Repeat("s", 32))
	var replies []string
	w.client.http.Transport = testTransport(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/answerCallbackQuery") {
			return testResponse(200, `{"ok":true,"result":true}`), nil
		}
		require.True(t, strings.HasSuffix(r.URL.Path, "/sendMessage"))
		var payload map[string]json.RawMessage
		require.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
		replies = append(replies, string(payload["text"])+string(payload["reply_markup"]))
		return testResponse(200, `{"ok":true,"result":{"message_id":38}}`), nil
	})
	home := func(n int64, cmd string) string {
		require.NoError(t, w.ingest(ctx, []Update{privateAI(n, cmd)}))
		var row inbox
		require.NoError(t, h.db.Where("update_id=?", n).Take(&row).Error)
		if row.State == "queued" {
			require.NoError(t, w.process(ctx, row))
		}
		require.NoError(t, w.flush(ctx))
		var receipt outbox
		require.NoError(t, h.db.Where("update_id=?", n).Take(&receipt).Error)
		require.EqualValues(t, 38, receipt.SentMessageID)
		msg := replies[len(replies)-1]
		require.NotContains(t, msg, "/key")
		return msg
	}
	click := func(n int64, data string) string {
		require.NoError(t, w.ingest(ctx, []Update{homeClick(n, w, data)}))
		var job aiJob
		require.NoError(t, h.db.First(&job).Error)
		before := len(replies)
		w.handleAI(ctx, job)
		require.NoError(t, h.db.Delete(&job).Error)
		return strings.Join(replies[before:], " ")
	}
	msg := home(30, "/start bind_"+strings.Repeat("b", 43))
	require.NotContains(t, msg, "ai:")
	require.Contains(t, msg, "尚未完成绑定")
	for i, entry := range []string{"/start", "/binding", "/support"} {
		msg = home(int64(i+31), entry)
		require.Contains(t, msg, "免费客服")
		require.Contains(t, msg, "AI 对话")
		require.Contains(t, msg, "AI 生图")
		require.NotContains(t, msg, "ai:off")
	}
	require.Zero(t, a.accepted)
	require.Contains(t, click(34, "ai"), "同意使用本人余额并继续")
	require.Contains(t, click(35, "skip:"+strings.Repeat("b", 32)), "未开启")
	require.Zero(t, a.accepted)
	require.Contains(t, click(36, "img"), "ai:draw:")
	require.Contains(t, click(37, "draw:"+strings.Repeat("b", 32)), "image")
	require.Equal(t, 1, a.accepted)
	require.Contains(t, home(38, "/start"), "关闭 AI 消费")
	msg = click(39, "ai")
	require.Contains(t, msg, "testchat")
	require.NotContains(t, msg, "ai:agree:")
	require.Contains(t, click(40, "revoke"), "旧按钮已失效")
	require.True(t, a.active)
	a.outside = true
	msg = home(41, "/support")
	require.NotContains(t, msg, "ai:ai")
	require.Contains(t, msg, "ai:off:")
	t.Setenv("TELEGRAM_AI_ENABLED", "false")
	msg = home(42, "/start")
	require.NotContains(t, msg, "ai:img")
	require.Contains(t, msg, "ai:off:")
	require.Contains(t, click(43, "off:"+digestAI(strings.Repeat("a", 64))[:24]), "已关闭")
	require.False(t, a.active)
	require.Zero(t, a.calls)
}

func TestS90R3DefaultFree(t *testing.T) {
	for _, granted := range []bool{false, true} {
		t.Run(map[bool]string{false: "support_only", true: "wallet"}[granted], func(t *testing.T) {
			h, _ := aiHarness(t)
			a := &homeBridge{}
			a.active = granted
			w := h.worker
			w.cfg.Bridge = a
			ctx := context.Background()
			require.NoError(t, w.ingest(ctx, []Update{privateAI(10, "如何配置？")}))
			var row inbox
			require.NoError(t, h.db.Where("update_id=?", 10).Take(&row).Error)
			require.Equal(t, "queued", row.State)
			require.NoError(t, w.process(ctx, row))
			require.NoError(t, w.flush(ctx))
			require.NotEmpty(t, h.sent)
			require.NotContains(t, h.sent[0].Text, "本人余额")
			require.Zero(t, a.calls)
			require.Zero(t, a.accepted)
			var n int64
			require.NoError(t, h.db.Model(&aiJob{}).Count(&n).Error)
			require.Zero(t, n)
			require.NoError(t, h.db.Model(&aiSession{}).Count(&n).Error)
			require.Zero(t, n)
		})
	}
}

func TestS90R3CommandScope(t *testing.T) {
	h, _ := aiHarness(t)
	w := h.worker
	require.NoError(t, h.db.Create(&aiSession{Sender: 99, Mode: "ai", Generation: strings.Repeat("a", 64), UpdatedAt: w.now()}).Error)
	wrong := privateAI(31, "/support@different_bot")
	group := privateAI(32, "/support@ztapi_bot")
	group.Message.Chat = Chat{-5, "group"}
	fake := homeClick(33, w, "support")
	fake.Callback.Message.From.ID++
	ctx := context.Background()
	require.NoError(t, w.ingest(ctx, []Update{wrong, group, fake}))
	require.NoError(t, h.db.First(&aiSession{}).Error)
	require.NoError(t, w.ingest(ctx, []Update{privateAI(34, "/support@ztapi_bot")}))
	var n int64
	require.NoError(t, h.db.Model(&aiSession{}).Count(&n).Error)
	require.Zero(t, n)
}
