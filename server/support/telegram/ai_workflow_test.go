package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	b "github.com/QuantumNous/new-api/support/bridgeapi"
	"github.com/stretchr/testify/require"
	"image"
	"image/png"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type mockAI struct {
	calls, lookup int
	inputs        []b.AIInput
	invalid       bool
}

func (m *mockAI) Execute(ctx context.Context, r b.Request) (b.Result, error) {
	if r.TelegramID != 99 || m.invalid {
		return b.Result{}, errors.New("denied")
	}
	a := &b.AIResult{Key: &b.AIKey{ID: 1}, Models: []b.AIModel{{ID: "a", Version: "1", Vision: true}}}
	switch r.AI.Op {
	case "invoke":
		m.calls++
		m.inputs = append(m.inputs, *r.AI)
		a.Text = "answer"
		a.Charged = 2
		a.RequestID = "tg-0123456789"
	case "lookup":
		m.lookup++
		return b.Result{}, errors.New("unknown")
	}
	return b.Result{Bound: true, BindingGeneration: strings.Repeat("a", 64), AI: a}, nil
}
func aiHarness(t *testing.T) (*harness, *mockAI) {
	h := newHarness(t)
	t.Setenv("TELEGRAM_AI_ENABLED", "true")
	m := &mockAI{}
	h.cfg.Bridge = m
	h.cfg.AISpool = t.TempDir()
	require.NoError(t, os.Chmod(h.cfg.AISpool, 0700))
	h.cfg.SupportActions = true
	h.restart()
	return h, m
}
func privateAI(id int64, text string) Update {
	return Update{UpdateID: id, Message: &Message{MessageID: int(id), From: &User{ID: 99}, Chat: Chat{ID: 99, Type: "private"}, Text: text}}
}
func TestS90PrivateCapture(t *testing.T) {
	h, m := aiHarness(t)
	w := h.worker
	ctx := context.Background()
	for i, txt := range []string{"sk-abcdefghi012345678901234567890", "Bearer sk-abcdefghi012345678901234567890"} {
		for _, group := range []bool{false, true} {
			u := privateAI(int64(10+i), txt)
			if group {
				u.Message.Chat = Chat{-5, "group"}
				u.Message.Text = "@ztapi_bot " + txt
			}
			row := w.capture(u)
			require.True(t, row.Credential)
			require.Equal(t, "[credential omitted]", row.Text)
		}
	}
	for i, c := range []string{"/ai", "/img", "/key"} {
		u := privateAI(int64(15+i), c)
		u.Message.Chat = Chat{-1, "group"}
		require.NoError(t, w.ingest(ctx, []Update{u}))
	}
	u := privateAI(18, "/ai")
	u.Message.Chat.ID = 88
	require.NoError(t, w.ingest(ctx, []Update{u}))
	var n int64
	require.NoError(t, h.db.Model(&aiJob{}).Count(&n).Error)
	require.Zero(t, n)
	require.NoError(t, w.ingest(ctx, []Update{privateAI(19, "Bearer sk-synthetic-only-abcdefghijkl")}))
	var redacted inbox
	require.NoError(t, h.db.Where("update_id=?", 19).Take(&redacted).Error)
	require.Equal(t, "[credential omitted]", redacted.Text)
	w.handleAI(ctx, aiJob{Sender: 99, Command: "ai"})
	w.handleAI(ctx, aiJob{Sender: 99, Data: modelCallback(b.AIModel{ID: "a", Version: "1", Vision: true}, strings.Repeat("a", 64), -1)})
	j := privateAI(21, "Hello")
	require.NoError(t, w.ingest(ctx, []Update{j, j, privateAI(22, "second")}))
	var jobs []aiJob
	require.NoError(t, h.db.Find(&jobs).Error)
	require.Len(t, jobs, 1)
	w.handleAI(ctx, jobs[0])
	w.handleAI(ctx, jobs[0])
	require.Equal(t, 1, m.calls)
	w.handleAI(ctx, aiJob{Sender: 99, Message: 24, Text: "again"})
	require.Equal(t, 2, m.calls)
	require.Len(t, m.inputs[1].History, 1)
	w.handleAI(ctx, aiJob{Sender: 99, Command: "new"})
	h.fileData = []byte("a,b\n3,4")
	w.handleAI(ctx, aiJob{Sender: 99, File: aiFile{ID: "id", Name: "test.csv"}})
	require.Equal(t, 2, m.calls)
	w.handleAI(ctx, aiJob{Sender: 99, Message: 25, Text: "CSV"})
	require.Len(t, m.inputs, 3)
	require.Empty(t, m.inputs[2].History)
	require.Contains(t, m.inputs[2].Text, "test.csv")
	before := len(h.sent)
	w.resendAI(ctx, aiJob{Sender: 88}, strings.Repeat("a", 64), "")
	require.Len(t, h.sent, before+1)
	require.NotContains(t, h.sent[before].Text, "answer")
	m.invalid = true
	w.resendAI(ctx, aiJob{Sender: 99}, strings.Repeat("a", 64), "")
	require.Len(t, h.sent, before+1)
	w.handleAI(ctx, aiJob{Sender: 99, Command: "support"})
	var s aiSession
	require.Error(t, h.db.Take(&s).Error)
}
func TestS90CASAndInterrupted(t *testing.T) {
	h, m := aiHarness(t)
	w := h.worker
	gen := strings.Repeat("a", 64)
	d := aiDraft{ID: "draft", Sender: 99, Generation: gen, State: "ready", ExpiresAt: w.now().Add(time.Hour)}
	require.NoError(t, h.db.Create(&d).Error)
	task := aiTask{ID: digestAI("one"), State: "dispatched", Sender: 99, Generation: gen, ExpiresAt: d.ExpiresAt}
	bad := task
	bad.Sender = 88
	require.Error(t, w.claimAI(bad, d.ID))
	var wins atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if w.claimAI(task, d.ID) == nil {
				wins.Add(1)
			}
		}()
	}
	wg.Wait()
	require.Equal(t, int32(1), wins.Load())
	bad = task
	bad.ID = digestAI("two")
	require.Error(t, w.claimAI(bad, ""))
	w.completeAI(context.Background(), task, b.AIInput{Op: "lookup", Task: task.ID, Generation: gen})
	require.Equal(t, 0, m.calls)
	require.Equal(t, 1, m.lookup)
	require.NoError(t, h.db.Take(&task).Error)
	require.Equal(t, "interrupted_unconfirmed", task.State)
}
func TestS90Files(t *testing.T) {
	var pic bytes.Buffer
	require.NoError(t, png.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 64, 64))))
	pdf := []byte("%PDF-1.4\n/Type /Page\nstream\nBT (test) Tj ET\nendstream\n%%EOF")
	for _, v := range []struct {
		name string
		data []byte
		ok   bool
	}{
		{"a.txt", []byte("abc"), true}, {"a.py", []byte("print(1)"), true}, {"a.csv", []byte("a,b"), true}, {"a.pdf", pdf, true}, {"b.pdf", append(pdf, []byte("/Encrypt")...), false}, {"a.pdf", []byte("%PDF- /Type /Page %%EOF"), false}, {"a.txt", []byte{0xff}, false}, {"a.json", []byte{0}, false}, {"a.exe", []byte("a"), false}, {"a.zip", pic.Bytes(), false}, {"a.csv", bytes.Repeat([]byte("a"), (256<<10)+1), false}, {"a.png", pic.Bytes(), true}, {"a.jpg", pdf, false}, {"a.pdf", make([]byte, 2<<20+1), false}, {"a.txt", []byte("Bearer sk-synthetic-only"), false},
	} {
		t.Run(v.name, func(t *testing.T) {
			err := attach(&b.AIInput{}, aiFile{Name: v.name}, v.data, true, false)
			require.Equal(t, v.ok, err == nil)
		})
	}
	h, m := aiHarness(t)
	h.fileData = pic.Bytes()
	before := len(h.sent)
	for i := range 15 {
		h.worker.aiPrompt(context.Background(), aiJob{Message: i, Sender: 99, Text: "what", File: aiFile{Name: "p.png", ID: "id"}}, aiSession{Sender: 99}, b.AIModel{ID: fmt.Sprint(i)})
	}
	require.Len(t, h.sent, before+15)
	for _, reply := range h.sent[before:] {
		require.Contains(t, reply.Text, "仅支持文字")
	}
	require.Zero(t, m.calls)
	raw, _ := json.Marshal(m.inputs)
	require.NotContains(t, string(raw), "synthetic")
}
