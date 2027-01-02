//go:build s89offline && s90offline

package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	b "github.com/QuantumNous/new-api/support/bridgeapi"
	"gorm.io/gorm"
	"net/http"
	"time"
)

func OfflineConfirm(ctx context.Context, db *gorm.DB, rt http.RoundTripper, bridge []byte, dir, alias string, edit bool, inspect func(string, bool)) (int64, error) {
	cl, e := NewClient("987654:synthetic-offline-telegram-only", &http.Client{Transport: rt})
	if e != nil {
		return 0, e
	}
	bc, e := NewBridgeClient(bridgeEndpoint, bridge, &http.Client{Transport: rt})
	if e != nil {
		return 0, e
	}
	w := &Worker{cfg: Config{Bridge: bc, SupportActions: true, AISpool: dir, BotID: 987654, Now: time.Now}, db: db, client: cl}
	if e = w.initAI(); e != nil {
		return 0, e
	}
	r, e := w.aiCall(ctx, 99, b.AIInput{Op: "catalog"})
	if e != nil {
		return 0, e
	}
	var option string
	for _, m := range r.AI.Models {
		if m.ID == alias {
			if len(m.Options) != 7 {
				return 0, fmt.Errorf("specs %d", len(m.Options))
			}
			for i, o := range m.Options {
				if o.Ratio == "9:16" {
					option = modelCallback(m, r.BindingGeneration, i)
				}
			}
		}
	}
	if option == "" {
		return 0, errors.New("missing live option")
	}
	if e = db.AutoMigrate(&cursor{}, &inbox{}, &outbox{}); e != nil {
		return 0, e
	}
	if e = db.Create(&cursor{ID: 1, BotID: w.cfg.BotID}).Error; e != nil {
		return 0, e
	}
	base := time.Now().UnixNano()
	post := func(step int64, text, button string) error {
		msg := &Message{MessageID: int(step), Chat: Chat{ID: 99, Type: "private"}, From: &User{ID: 99}, Text: text}
		u := Update{UpdateID: base + step, Message: msg}
		if step == 3 && edit {
			msg.Text = ""
			msg.Caption = text
			msg.Document = &Document{FileName: "ref.jpg", FileID: "ref", MIMEType: "image/jpeg"}
		}
		if button != "" {
			msg.From = &User{ID: w.cfg.BotID, IsBot: true}
			u = Update{UpdateID: u.UpdateID, Callback: &CallbackQuery{ID: fmt.Sprint(step), Message: msg, From: User{ID: 99}, Data: "ai:" + button}}
		}
		if err := w.ingest(ctx, []Update{u, u}); err != nil {
			return err
		}
		var job aiJob
		if err := db.Where("id=?", u.UpdateID).Take(&job).Error; err != nil {
			return fmt.Errorf("missing job step %d: %w", step, err)
		}
		w.handleAI(ctx, job)
		return db.Delete(&job).Error
	}
	if e = post(1, "/img", ""); e != nil {
		return 0, e
	}
	if e = post(2, "", option); e != nil {
		return 0, e
	}
	if e = post(3, "fixture", ""); e != nil {
		return 0, e
	}
	var d aiDraft
	if e = db.Where("state='ready'").Take(&d).Error; e != nil {
		return 0, e
	}
	var q b.AIInput
	if e = json.Unmarshal(d.Input, &q); e != nil {
		return 0, e
	}
	if e = post(4, "", "c:"+d.ID); e != nil {
		return 0, e
	}
	if e = post(5, "", "c:"+d.ID); e != nil {
		return 0, e
	}
	var t aiTask
	if e = db.Take(&t).Error; e != nil {
		return 0, e
	}
	if t.State != deliveryPending || t.Retries != 1 {
		return 0, fmt.Errorf("unexpected first outcome %s retries %d", t.State, t.Retries)
	}
	inspect(t.ID, true)
	q.Task = t.ID
	q.Op = "lookup"
	prior, e := w.aiCall(ctx, 99, q)
	if e != nil || prior.AI.RequestID != t.RequestID || digestAI(string(prior.AI.Image)) != t.SHA {
		return 0, errors.New("missing temporary payload")
	}
	q.Op = "invoke"
	replay, e := w.aiCall(ctx, 99, q)
	if e != nil || replay.AI.RequestID != t.RequestID {
		return 0, errors.New("missing idempotent receipt")
	}
	if t.Next.Before(t.CreatedAt.Add(2*time.Second)) || edit && t.Next.Before(t.CreatedAt.Add(5*time.Second)) {
		return 0, errors.New("retry delay missing")
	}
	w.cfg.Now = func() time.Time { return t.Next.Add(time.Second) }
	rtctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	done := make(chan struct{})
	go func() { defer close(done); w.aiLoop(rtctx) }()
	for rtctx.Err() == nil {
		var n int64
		if db.Model(&aiTask{}).Where("state='delivered'").Count(&n).Error == nil && n == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	w.cfg.Now = time.Now
	if e = db.Take(&t).Error; e != nil || t.State != "delivered" {
		return 0, errors.New("delivery retry failed")
	}
	inspect(t.ID, false)
	replay, e = w.aiCall(ctx, 99, q)
	if e != nil || replay.AI.RequestID != t.RequestID || replay.AI.Charged != t.Charged || len(replay.AI.Image) != 0 || replay.AI.Text != "" {
		return 0, errors.New("invalid post-ACK replay")
	}
	if e = post(6, "", "r:"+t.ID[:32]); e != nil {
		return 0, e
	}
	return t.Charged, nil
}
func OfflineMultimodal(ctx context.Context, db *gorm.DB, rt http.RoundTripper, bridge []byte, dir string) (int, error) {
	cl, e := NewClient("987654:synthetic-offline-telegram-only", &http.Client{Transport: rt})
	if e != nil {
		return 0, e
	}
	bc, e := NewBridgeClient(bridgeEndpoint, bridge, &http.Client{Transport: rt})
	if e != nil {
		return 0, e
	}
	w := &Worker{cfg: Config{Bridge: bc, SupportActions: true, AISpool: dir, BotID: 987654, Now: time.Now}, db: db, client: cl}
	if e = w.initAI(); e != nil {
		return 0, e
	}
	w.handleAI(ctx, aiJob{Sender: 99, Command: "ai"})
	r, e := w.aiCall(ctx, 99, b.AIInput{Op: "catalog"})
	if e != nil {
		return 0, e
	}
	for _, m := range r.AI.Models {
		if m.ID == "zt-gemini-4-hydrogen" {
			w.handleAI(ctx, aiJob{Sender: 99, Data: modelCallback(m, r.BindingGeneration, -1)})
		}
	}
	base := int(time.Now().UnixNano())
	for i, ext := range []string{"jpg", "png", "webp", "csv", "py", "pdf", ""} {
		j := aiJob{ID: int64(i + 1), Sender: 99, Message: base + i, Text: "question"}
		if ext != "" {
			j.File = aiFile{ID: ext, Name: "example." + ext}
		}
		w.handleAI(ctx, j)
		var n int64
		if e = db.Model(&aiTask{}).Where("state='delivered' AND text='blue' AND charged>0").Count(&n).Error; e != nil || int(n) != i+1 {
			return i, fmt.Errorf("missing dialog delivery %q", ext)
		}
	}
	// No polling loop runs in this fixture; drain the exact ACKs through the real bridge.
	for i := 0; i < 7; i++ {
		select {
		case a := <-w.ai.acks:
			if _, err := w.aiCall(ctx, a.sender, b.AIInput{Op: "ack", Generation: a.generation, Task: a.task}); err != nil {
				return 0, err
			}
		default:
			return 0, errors.New("missing text ACK")
		}
	}
	return 7, nil
}
