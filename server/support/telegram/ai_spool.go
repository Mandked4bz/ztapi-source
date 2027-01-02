package telegram

import (
	"context"
	"errors"
	"fmt"
	b "github.com/QuantumNous/new-api/support/bridgeapi"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const deliveryPending = "generated_pending_delivery"

var taskName = regexp.MustCompile("^[0-9a-f]{64}$")
var safeModel = regexp.MustCompile("^[a-z0-9.-]{1,48}$")
var safeRatio = regexp.MustCompile("^[0-9]{1,2}:[0-9]{1,2}$")
var spoolFailure = errors.New("AI result unavailable")

func (w *Worker) original(id string) string { return filepath.Join(w.cfg.AISpool, id+".bin") }
func (w *Worker) expireAI() {
	w.ai.spool.Lock()
	defer w.ai.spool.Unlock()
	w.db.Where("expires_at<=?", w.now()).Delete(&aiDraft{})
	w.db.Model(&aiSession{}).Where("(pending IS NOT NULL OR intent IS NOT NULL) AND until<=?", w.now()).UpdateColumns(map[string]any{"pending": nil, "intent": nil})
	files, e := os.ReadDir(w.cfg.AISpool)
	if e != nil {
		return
	}
	for _, f := range files {
		id := strings.TrimSuffix(f.Name(), ".bin")
		if strings.HasPrefix(f.Name(), ".part-") && f.Type().IsRegular() {
			os.Remove(filepath.Join(w.cfg.AISpool, f.Name()))
			continue
		}
		if !taskName.MatchString(id) || id == f.Name() {
			continue
		}
		var n int64
		if w.db.Model(&aiTask{}).Where("id=? AND expires_at>?", id, w.now()).Count(&n).Error == nil && n == 0 {
			os.Remove(w.original(id))
		}
	}
	w.db.Model(&aiTask{}).Where("expires_at<=? AND state!='expired'", w.now()).Updates(map[string]any{"state": "expired", "text": "", "caption": ""})
}
func (w *Worker) storeOriginal(t aiTask, raw []byte) error {
	var used int64
	files, e := os.ReadDir(w.cfg.AISpool)
	if e != nil {
		return spoolFailure
	}
	for _, f := range files {
		info, err := f.Info()
		if err != nil || !info.Mode().IsRegular() {
			return spoolFailure
		}
		used += info.Size()
	}
	for used+int64(len(raw)) > 256<<20 {
		var old aiTask
		if w.db.Where("state='delivered' AND sha<>''").Order("created_at").Take(&old).Error != nil || !taskName.MatchString(old.ID) {
			return spoolFailure
		}
		p := w.original(old.ID)
		info, err := os.Lstat(p)
		if err != nil || os.Remove(p) != nil {
			return spoolFailure
		}
		used -= info.Size()
		if w.db.Model(&old).Update("state", "evicted").Error != nil {
			return spoolFailure
		}
	}
	f, e := os.CreateTemp(w.cfg.AISpool, ".part-")
	if e != nil {
		return spoolFailure
	}
	defer os.Remove(f.Name())
	_, e = f.Write(raw)
	if e == nil {
		e = f.Sync()
	}
	closed := f.Close()
	if e != nil || closed != nil {
		return spoolFailure
	}
	return os.Rename(f.Name(), w.original(t.ID))
}
func (w *Worker) cacheAI(t *aiTask, r *b.AIResult) error {
	if r == nil || len(r.RequestID) < 8 || !safeModel.MatchString(t.Model) || !taskName.MatchString(t.ID) || r.Charged < 0 {
		return spoolFailure
	}
	id := r.RequestID[len(r.RequestID)-8:]
	if !regexp.MustCompile("^[a-zA-Z0-9]{8}$").MatchString(id) {
		return spoolFailure
	}
	t.RequestID = r.RequestID
	t.Charged = r.Charged
	t.State = deliveryPending
	t.Next = w.now()
	t.Caption = t.Model + " · " + b.Dual(b.Amount(r.Charged)) + " · request_id …" + id
	if t.Size != "" {
		mime, e := b.CheckPicture(r.Image, t.Size, true)
		if e != nil || mime != r.Mime || !safeRatio.MatchString(t.Ratio) {
			return spoolFailure
		}
		t.Mime = mime
		t.SHA = digestAI(string(r.Image))
		ext := "jpg"
		if mime == "image/png" {
			ext = "png"
		}
		t.FileName = fmt.Sprintf("ztapi-%s-%s-%s-%s.%s", strings.TrimPrefix(t.Model, "zt-"), strings.ReplaceAll(t.Ratio, ":", "x"), t.Size, id, ext)
		t.Caption += " · " + t.Ratio + " · " + t.Size
		w.ai.spool.Lock()
		defer w.ai.spool.Unlock()
		if w.storeOriginal(*t, r.Image) != nil {
			return spoolFailure
		}
	} else {
		if r.Text == "" || b.Credential(r.Text) || w.hasCredentials(r.Text) {
			return spoolFailure
		}
		t.Text = r.Text
	}
	x := w.db.Model(&aiTask{}).Where("id=? AND state='dispatched'", t.ID).Updates(t)
	if x.Error != nil || x.RowsAffected != 1 {
		return spoolFailure
	}
	return nil
}
func (w *Worker) deliver(ctx context.Context, t aiTask) {
	if !taskName.MatchString(t.ID) || !t.ExpiresAt.After(w.now()) {
		return
	}
	_, err := w.aiCall(ctx, t.Sender, b.AIInput{Op: "status", Generation: t.Generation})
	if err == nil {
		if t.SHA != "" {
			w.ai.spool.Lock()
			raw, e := os.ReadFile(w.original(t.ID))
			w.ai.spool.Unlock()
			if e != nil || digestAI(string(raw)) != t.SHA {
				err = spoolFailure
			} else {
				err = w.client.sendOriginal(ctx, t, raw)
			}
		} else {
			text := []rune(t.Text + "\n\n" + t.Caption)
			for len(text) > 0 && err == nil {
				n := min(len(text), 2000)
				err = w.sayAI(ctx, t.Sender, string(text[:n]))
				text = text[n:]
			}
		}
	}
	if err == nil {
		w.db.Model(&t).Updates(map[string]any{"state": "delivered", "retries": 0})
		return
	}
	delay := time.Second << min(8, t.Retries+1)
	var api *APIError
	if errors.As(err, &api) {
		delay = max(delay, api.RetryAfter)
	}
	w.db.Model(&t).Updates(map[string]any{"state": deliveryPending, "next": w.now().Add(delay), "retries": t.Retries + 1})
}
func (w *Worker) resendAI(ctx context.Context, j aiJob, gen, prefix string) {
	var t aiTask
	db := w.db.Where("sender=? AND generation=? AND expires_at>? AND state IN ?", j.Sender, gen, w.now(), []string{deliveryPending, "delivered"})
	if prefix != "" {
		db = db.Where("substr(id,1,32)=?", prefix)
	}
	if db.Order("created_at desc").Take(&t).Error != nil {
		w.answerAI(ctx, j, "没有可重发的结果。")
		return
	}
	if _, err := w.aiCall(ctx, j.Sender, b.AIInput{Op: "status", Generation: gen}); err != nil {
		return
	}
	w.answerAI(ctx, j, "正在重发原结果，不扣费。")
	w.deliver(ctx, t)
}
