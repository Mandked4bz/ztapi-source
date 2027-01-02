package telegram

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	b "github.com/QuantumNous/new-api/support/bridgeapi"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

type aiRuntime struct {
	spool sync.Mutex
	acks  chan aiAck
}
type aiSession struct {
	Sender                                          int64 `gorm:"primaryKey;autoIncrement:false"`
	Generation, Mode, Model, Version, Size, Quality string
	History, Pending, Intent                        []byte
	Until, UpdatedAt                                time.Time
}

func (aiSession) TableName() string { return "telegram_ai_sessions" }

type aiDraft struct {
	ID                                      string `gorm:"primaryKey"`
	Sender                                  int64  `gorm:"index"`
	Generation, State, TaskID, Ratio, Quote string
	Input                                   []byte
	ExpiresAt                               time.Time
}

func (aiDraft) TableName() string { return "telegram_ai_drafts" }

type aiTask struct {
	ID                                                                                   string `gorm:"primaryKey"`
	Sender                                                                               int64  `gorm:"index"`
	Generation, State, Text, Model, Ratio, Size, FileName, Mime, SHA, RequestID, Caption string
	Charged                                                                              int64
	Retries                                                                              int
	Next, ExpiresAt, CreatedAt                                                           time.Time
}

func (aiTask) TableName() string { return "telegram_ai_tasks" }

type aiJob struct {
	ID                                        int64 `gorm:"primaryKey;autoIncrement:false"`
	Sender                                    int64 `gorm:"uniqueIndex"`
	Message                                   int
	Command, Data, Callback, Text, Generation string
	File                                      aiFile `gorm:"embedded;embeddedPrefix:file_"`
	CreatedAt                                 time.Time
}

func (aiJob) TableName() string { return "telegram_ai_queue" }
func (w *Worker) initAI() error {
	if os.Getenv("TELEGRAM_AI_ENABLED") != "true" {
		// Keep the private control queue and callback subscription without opening
		// the media directory or starting paid-result recovery.
		if w.cfg.Bridge == nil || !w.cfg.SupportActions {
			return nil
		}
		if err := w.db.AutoMigrate(&aiJob{}, &aiSession{}, &aiDraft{}); err != nil {
			return err
		}
		w.client.manageAI = true
		w.ai = &aiRuntime{}
		return nil
	}
	dir := w.cfg.AISpool
	if w.cfg.Bridge == nil || !w.cfg.SupportActions || !filepath.IsAbs(dir) || os.MkdirAll(dir, 0700) != nil {
		return errors.New("AI needs private storage and authenticated bridge")
	}
	if st, e := os.Lstat(dir); e != nil || !st.IsDir() || st.Mode().Perm()&0077 != 0 && os.PathSeparator == '/' {
		return errors.New("unsafe AI storage")
	}
	if e := w.db.AutoMigrate(&aiJob{}, &aiTask{}, &aiDraft{}, &aiSession{}); e != nil {
		return e
	}
	w.client.manageAI = true
	w.ai = &aiRuntime{acks: make(chan aiAck, 32)}
	return w.db.Exec("CREATE UNIQUE INDEX IF NOT EXISTS ai_one_flight ON telegram_ai_tasks(sender) WHERE state='dispatched'").Error
}

const privateAIHint = "付费 AI 对话和画室仅限私聊 @ztapi_bot。"

var aiCommand = regexp.MustCompile(`(?i)^/(ai|models|img|key|support|new|resend)(?:@([a-z0-9_]+))?(?:\s|$)`)

func (w *Worker) parseAICommand(m *Message) (string, string, bool) {
	if m == nil {
		return "", "", false
	}
	text := strings.TrimSpace(m.Text)
	if text == "" {
		text = strings.TrimSpace(m.Caption)
	}
	if parts := strings.Fields(text); len(parts) > 1 && strings.EqualFold(parts[0], "@"+w.cfg.BotUsername) {
		text = strings.TrimSpace(text[len(parts[0]):])
	}
	match := aiCommand.FindStringSubmatch(text)
	if match == nil || match[2] != "" && !strings.EqualFold(match[2], w.cfg.BotUsername) {
		return "", text, false
	}
	return strings.ToLower(match[1]), strings.TrimSpace(text[len(match[0]):]), match[2] != ""
}

// Terminal rows cannot enter either support inference or the gray media path.
func (w *Worker) groupAI(r inbox, m *Message) (inbox, string, bool) {
	if w.ai == nil || !r.IsGroup {
		return r, "", false
	}
	if cmd, _, _ := w.parseAICommand(m); cmd == "" {
		return r, "", false
	}
	clean := inbox{UpdateID: r.UpdateID, CreatedAt: r.CreatedAt, State: "done"}
	if !r.Directed {
		return clean, "", true
	}
	clean.ChatID, clean.ThreadID, clean.MessageID = r.ChatID, r.ThreadID, r.MessageID
	if r.Credential {
		clean.Text = "[credential omitted]"
		clean.Credential = true
		return clean, credentialReply, true
	}
	return clean, privateAIHint, true
}

var aiCallback = regexp.MustCompile(`^ai:[a-z0-9A-Z_:.-]{1,61}$`)

// Exit and the Telegram cursor commit together. Keep the occupied slot until
// the original worker finishes; a claimed task still owns its settlement.
func exitAI(tx *gorm.DB, sender int64) error {
	if err := tx.Where("sender=?", sender).Delete(&aiSession{}).Error; err != nil {
		return err
	}
	if err := tx.Model(&aiDraft{}).Where("sender=? AND state='ready'", sender).Updates(map[string]any{"state": "cancelled", "input": nil}).Error; err != nil {
		return err
	}
	return tx.Model(&aiJob{}).Where("sender=? AND command <> 'key' AND data NOT LIKE 'off:%'", sender).Update("command", "exited").Error
}

// Also fence workers which read their job before exitAI committed.
func activeSlot(tx *gorm.DB, sender int64) error {
	var exited int64
	if err := tx.Model(&aiJob{}).Where("sender=? AND command='exited'", sender).Count(&exited).Error; err != nil {
		return err
	}
	if exited != 0 {
		return errors.New("returned to free support")
	}
	return nil
}

func (w *Worker) saveAIState(sender int64, value any) error {
	return w.db.Transaction(func(tx *gorm.DB) error {
		if err := activeSlot(tx, sender); err != nil {
			return err
		}
		if draft, ok := value.(*aiDraft); ok {
			return tx.Create(draft).Error
		}
		return tx.Save(value).Error
	})
}

func (w *Worker) routeUpdate(ctx context.Context, tx *gorm.DB, u Update, r inbox, notice string) error {
	if clean, hint, ok := w.groupAI(r, u.Message); ok {
		return w.persistCapture(ctx, tx, clean, hint)
	}
	pass := func() error { return w.persistCapture(ctx, tx, r, notice) }
	if w.ai != nil && r.SenderID > 0 && !r.IsGroup && r.ChatID == r.SenderID && u.Message != nil {
		command, _, _ := w.parseAICommand(u.Message)
		if r.Command == "start" || r.Command == "binding" || r.Command == "handoff" || command == "support" {
			if err := exitAI(tx, r.SenderID); err != nil {
				return err
			}
			if command == "support" && !r.Credential && notice == "" {
				return w.persistCapture(ctx, tx, inbox{UpdateID: u.UpdateID, ChatID: r.SenderID, MessageID: r.MessageID, State: "done", CreatedAt: w.now()}, freeHomeReply)
			}
			return pass()
		}
	}
	if w.ai == nil || r.Credential || notice != "" {
		return pass()
	}
	j := aiJob{ID: u.UpdateID, CreatedAt: w.now()}
	if c := u.Callback; c != nil {
		m := c.Message
		if m == nil || m.From == nil || m.From.ID != w.cfg.BotID || m.Chat.Type != "private" || m.Chat.ID != c.From.ID || c.From.ID <= 0 || c.From.IsBot || !aiCallback.MatchString(c.Data) || b.Credential(c.Data) || b.Credential(c.ID) {
			return pass()
		}
		j.Sender = c.From.ID
		j.Data = c.Data[3:]
		j.Callback = c.ID
		j.Message = m.MessageID
		if j.Data == "support" {
			if err := exitAI(tx, j.Sender); err != nil {
				return err
			}
			return w.persistCapture(ctx, tx, inbox{UpdateID: j.ID, ChatID: j.Sender, MessageID: j.Message, State: "done", CreatedAt: w.now()}, freeHomeReply)
		}
	} else {
		m := u.Message
		if m == nil || r.SenderID == 0 || r.MessageID <= 0 {
			return pass()
		}
		command, text, _ := w.parseAICommand(m)
		j.Command = command
		if command == "" && (r.IsGroup || strings.HasPrefix(text, "/")) {
			return pass()
		}
		if _, ok := b.DetectAction(text); ok && j.Command == "" {
			return pass()
		}
		if m.MediaGroupID != "" || m.Audio != nil || m.Video != nil || m.Animation != nil || m.Voice != nil || m.Sticker != nil || m.Document != nil && len(m.Photo) != 0 {
			if j.Command == "" {
				var count int64
				if e := tx.Model(&aiSession{}).Where("sender=? AND mode<>''", r.SenderID).Count(&count).Error; e != nil {
					return e
				}
				if count == 0 {
					return pass()
				}
			}
			return w.persistCapture(ctx, tx, inbox{UpdateID: u.UpdateID, ChatID: r.SenderID, MessageID: r.MessageID, State: "done", CreatedAt: w.now()}, "仅支持单张图片或一个文本附件，未调用模型。")
		}
		j.Sender = r.SenderID
		j.Message = m.MessageID
		if j.Data == "support" {
			if err := exitAI(tx, j.Sender); err != nil {
				return err
			}
			return w.persistCapture(ctx, tx, inbox{UpdateID: j.ID, ChatID: j.Sender, MessageID: j.Message, State: "done", CreatedAt: w.now()}, freeHomeReply)
		}
		j.Text = text
		if m.Document != nil {
			d := m.Document
			j.File = aiFile{d.FileID, d.FileName, d.FileSize}
		} else {
			area := 0
			for _, p := range m.Photo {
				if p.Width*p.Height > area {
					area = p.Width * p.Height
					j.File = aiFile{p.FileID, "photo.jpg", p.FileSize}
				}
			}
		}
		if b.Credential(j.File.Name) || b.Credential(j.File.ID) || b.Credential(text) {
			return w.persistCapture(ctx, tx, inbox{UpdateID: u.UpdateID, ChatID: j.Sender, MessageID: j.Message, State: "done", Credential: true, Text: "[credential omitted]", CreatedAt: w.now()}, credentialReply)
		}
	}
	var s aiSession
	if err := tx.Where("sender=?", j.Sender).Take(&s).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if j.Command == "" && j.Data == "" && s.Mode != "" && s.UpdatedAt.Before(w.now().Add(-24*time.Hour)) {
		return w.persistCapture(ctx, tx, inbox{UpdateID: j.ID, ChatID: j.Sender, MessageID: j.Message, State: "done", CreatedAt: w.now()}, "会话已过期，请发送 /ai 或 /img 重新选模，或 /support 返回免费客服。")
	}
	if j.Command == "" && j.Data == "" && s.Mode == "" {
		return pass()
	}
	j.Generation = s.Generation
	clean := inbox{UpdateID: j.ID, ChatID: j.Sender, MessageID: j.Message, State: "done", CreatedAt: w.now()}
	// Never queue a paid prompt or a confirmation received while paused.
	if w.ai.acks != nil && !b.AIEnabled() && j.Command != "key" && j.Command != "new" && j.Command != "support" &&
		j.Data != "key" && j.Data != "new" && j.Data != "support" && j.Data != "revoke" && !strings.HasPrefix(j.Data, "off:") {
		if err := tx.Model(&aiDraft{}).Where("sender=? AND state='ready'", j.Sender).Updates(map[string]any{"state": "cancelled", "input": nil}).Error; err != nil {
			return err
		}
		return w.persistCapture(ctx, tx, clean, pausedGrant)
	}
	ins := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&clean)
	if ins.Error != nil || ins.RowsAffected != 1 {
		return ins.Error
	}
	// Keep the slot until processing finishes: a second incoming prompt must
	// never become a deferred paid call just because the first one finished.
	queued := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&j)
	if queued.Error != nil {
		return queued.Error
	}
	if queued.RowsAffected == 0 {
		return tx.Create(&outbox{Key: replyKey(j.ID), UpdateID: j.ID, ChatID: j.Sender, MessageID: j.Message, Text: "上一项仍在处理，本条未派发。", Kind: "notice", State: "pending", NextAttemptAt: w.now(), CreatedAt: w.now()}).Error
	}
	return nil
}

type aiAck struct {
	sender           int64
	task, generation string
}

func (w *Worker) ackLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case a := <-w.ai.acks:
			short, cancel := context.WithTimeout(ctx, 3*time.Second)
			_, _ = w.aiCall(short, a.sender, b.AIInput{Op: "ack", Task: a.task, Generation: a.generation})
			cancel()
		}
	}
}
func (w *Worker) aiLoop(ctx context.Context) {
	// Unstarted updates cannot be safely distinguished from an interrupted claim.
	w.db.Where("created_at < ?", w.startedAt).Delete(&aiJob{})
	if w.ai != nil && w.ai.acks != nil {
		stopped := make(chan struct{})
		go func() { defer close(stopped); w.ackLoop(ctx) }()
		defer func() { <-stopped }()
	}
	tick := time.NewTicker(350 * time.Millisecond)
	defer tick.Stop()
	var wg sync.WaitGroup
	defer wg.Wait()
	active := map[int64]bool{}
	done := make(chan int64, 4)
	var sweep time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case id := <-done:
			delete(active, id)
		case <-tick.C:
		}
		if b.AIEnabled() && w.now().After(sweep) {
			// Cold start under a pause: defer recovery until the first enabled
			// sweep. Only look up old claims; never invoke them again.
			if sweep.IsZero() {
				var interrupted []aiTask
				w.db.Where("state=? AND created_at<=?", "dispatched", w.startedAt).Find(&interrupted)
				for _, t := range interrupted {
					w.completeAI(ctx, t, b.AIInput{Op: "lookup", Task: t.ID, Generation: t.Generation})
				}
			}
			w.expireAI()
			sweep = w.now().Add(time.Minute)
		}
		if len(active) >= 4 {
			continue
		}
		start := func(id int64, f func()) {
			if len(active) >= 4 || active[id] {
				return
			}
			active[id] = true
			wg.Add(1)
			go func() { defer wg.Done(); defer func() { done <- id }(); f() }()
		}
		var jobs []aiJob
		w.db.Order("id").Limit(8).Find(&jobs)
		for _, j := range jobs {
			start(j.Sender, func() {
				if j.CreatedAt.After(w.now().Add(-5 * time.Minute)) {
					w.handleAI(ctx, j)
				}
				w.db.Delete(&j)
			})
		}
		if !b.AIEnabled() {
			continue
		}
		var tasks []aiTask
		w.db.Where("state=? AND next<=? AND expires_at>? AND retries<6", deliveryPending, w.now(), w.now()).Order("next").Limit(8).Find(&tasks)
		for _, t := range tasks {
			start(t.Sender, func() { w.deliver(ctx, t) })
		}
	}
}

// A verified empty status is not a transport error. Only the menu may
// interpret it; delivery and dispatch still require a current active grant.
func (w *Worker) aiRead(ctx context.Context, id int64, q b.AIInput) (b.Result, error) {
	if !q.AllowedOnBridge() {
		return b.Result{}, errors.New("AI disabled")
	}
	r, e := w.cfg.Bridge.Execute(ctx, b.Request{Action: b.AI, TelegramID: id, AI: &q, IdempotencyKey: "tg-ai:v1:" + q.Task})
	if e != nil || r.Bound && (r.AI == nil || len(r.BindingGeneration) != 64 || q.Generation != "" && q.Generation != r.BindingGeneration) {
		return b.Result{}, errors.New("authorization unavailable")
	}
	return r, nil
}
func (w *Worker) aiCall(ctx context.Context, id int64, q b.AIInput) (b.Result, error) {
	r, e := w.aiRead(ctx, id, q)
	if e != nil || !r.Bound || q.Op == "status" && q.Generation != "" && (r.AI.Key == nil || r.AI.Key.Disabled != "") {
		return b.Result{}, errors.New("authorization unavailable")
	}
	return r, nil
}
func digestAI(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }
func (w *Worker) claimAI(t aiTask, draft string) error {
	return w.db.Transaction(func(tx *gorm.DB) error {
		if err := activeSlot(tx, t.Sender); err != nil {
			return err
		}
		if draft != "" {
			x := tx.Model(&aiDraft{}).Where("id=? AND sender=? AND generation=? AND state='ready' AND expires_at>?", draft, t.Sender, t.Generation, w.now()).Updates(map[string]any{"state": "claimed", "task_id": t.ID, "input": nil})
			if x.Error != nil || x.RowsAffected != 1 {
				return errors.New("already claimed")
			}
		}
		return tx.Create(&t).Error
	})
}
func (w *Worker) dispatchAI(ctx context.Context, j aiJob, q b.AIInput, ratio, draft string) {
	key := fmt.Sprintf("tg-ai:msg:%d:%d", j.Sender, j.Message)
	if draft != "" {
		key = "tg-ai:draft:" + draft
	}
	q.Op = "invoke"
	q.Task = digestAI(key)
	t := aiTask{ID: q.Task, Sender: j.Sender, Generation: q.Generation, Model: q.Model, Ratio: ratio, Size: q.Size, CreatedAt: w.now(), ExpiresAt: w.now().Add(24 * time.Hour), State: "dispatched"}
	if !q.Valid() || w.claimAI(t, draft) != nil {
		w.answerAI(ctx, j, "任务正在处理、已完成或已过期，不重复扣费。")
		return
	}
	w.answerAI(ctx, j, "已确认，正在处理。")
	w.completeAI(ctx, t, q)
}
func (w *Worker) completeAI(ctx context.Context, t aiTask, q b.AIInput) {
	res, e := w.aiCall(ctx, t.Sender, q)
	if e != nil && q.Op == "invoke" {
		res, e = w.aiCall(ctx, t.Sender, b.AIInput{Op: "lookup", Task: t.ID, Generation: t.Generation})
	}
	if e != nil || w.cacheAI(&t, res.AI) != nil {
		w.db.Model(&aiTask{}).Where("id=? AND state='dispatched'", t.ID).Update("state", "interrupted_unconfirmed")
		w.sayAI(ctx, t.Sender, "结果暂未确认，未重新调用。请用 /recent 或 /diagnose 核对。")
		return
	}
	// A full or interrupted ACK queue falls back to the short payload TTL.
	select {
	case w.ai.acks <- aiAck{t.Sender, t.ID, t.Generation}:
	default:
	}
	if t.Size == "" && q.Op == "invoke" {
		history := append(q.History, b.Turn{Question: q.Text, Answer: t.Text})
		for {
			raw, _ := json.Marshal(history)
			if len(history) <= 8 && len(raw) <= 24<<10 {
				w.db.Model(&aiSession{}).Where("sender=? AND generation=?", t.Sender, t.Generation).Update("history", raw)
				break
			}
			history = history[1:]
		}
	}
	w.deliver(ctx, t)
}
