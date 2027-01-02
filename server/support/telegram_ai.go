package support

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"github.com/QuantumNous/new-api/support/bridgeapi"
	"gorm.io/gorm"
	"net/http"
	"time"
)

type aiGrant struct {
	UserID                        int   `gorm:"primaryKey;autoIncrement:false"`
	TelegramID                    int64 `gorm:"uniqueIndex"`
	BindingGeneration, Generation string
	TokenID                       int
	KeyHash                       string
	UpdatedAt                     time.Time
}

func (aiGrant) TableName() string { return "support_telegram_ai_bindings" }

type aiChange struct {
	ID              string `gorm:"primaryKey"`
	Action, Binding string
	TokenID         int
	CreatedAt       time.Time
}

func (aiChange) TableName() string { return "support_telegram_ai_changes" }

type aiWebInput struct {
	Action  string `json:"action"`
	TokenID int    `json:"token_id"`
	ID      string `json:"idempotency_key"`
	Binding string `json:"binding"`
}

func (b *TelegramBridge) aiAction(ctx context.Context, a bridgeapi.AIMain) (*bridgeapi.AIResult, error) {
	if b.cfg.Actions == nil {
		return nil, ErrConflict
	}
	r, e := b.cfg.Actions.ExecuteAction(ctx, bridgeapi.ActionRequest{Action: bridgeapi.AI, ID: "tg-ai:v1:" + a.Input.Task, AI: &a})
	if e != nil || r.AI == nil || r.State != "ok" {
		return nil, ErrConflict
	}
	return r.AI, nil
}
func (h *handler) serveAIKey(w http.ResponseWriter, r *http.Request, uid int) {
	w.Header().Set("Cache-Control", "no-store")
	b := h.cfg.TelegramBridge
	if !bridgeapi.AIAllowed(uid) || b == nil || b.cfg.Actions == nil {
		fail(w, 404, "disabled")
		return
	}
	var in aiWebInput
	if r.Method == "POST" {
		if !decode(w, r, &in) {
			return
		}
		if !validKey(in.ID) || len(in.Binding) != 64 || !(in.Action == "bind" && in.TokenID > 0 || in.Action == "revoke" && in.TokenID == 0) {
			fail(w, 400, "invalid_request")
			return
		}
	} else if r.Method != "GET" {
		fail(w, 405, "invalid_method")
		return
	}
	v, e := b.aiWeb(r.Context(), uid, in)
	if e != nil {
		storeFailure(w, e)
		return
	}
	send(w, 200, v)
}

type aiWebView struct {
	Binding string            `json:"binding"`
	Keys    []bridgeapi.AIKey `json:"keys"`
	Current int               `json:"current"`
	Invalid bool              `json:"invalid"`
}

func (b *TelegramBridge) aiWeb(ctx context.Context, uid int, in aiWebInput) (v aiWebView, e error) {
	if !bridgeapi.AIAllowed(uid) {
		return v, ErrNotFound
	}
	db := b.store.db.WithContext(ctx)
	var link telegramBinding
	if db.Where("user_id=?", uid).Take(&link).Error != nil {
		return v, ErrNotFound
	}
	v.Binding = tokenDigest(link.Generation)
	if in.Action != "" {
		if in.Binding != v.Binding {
			return v, ErrConflict
		}
		var grant aiGrant
		if in.Action == "bind" {
			meta, err := b.aiAction(ctx, bridgeapi.AIMain{UserID: uid, TokenID: in.TokenID, Input: bridgeapi.AIInput{Op: "bind"}})
			if err != nil || meta.Key == nil || meta.Key.ID != in.TokenID || len(meta.Hash) != 64 {
				return v, ErrConflict
			}
			var salt [32]byte
			if _, err = rand.Read(salt[:]); err != nil {
				return v, ErrConflict
			}
			grant = aiGrant{uid, link.TelegramID, link.Generation, hex.EncodeToString(salt[:]), in.TokenID, meta.Hash, b.now()}
		}
		change := aiChange{tokenDigest(v.Binding + ":" + in.ID), in.Action, v.Binding, in.TokenID, b.now()}
		e = db.Transaction(func(tx *gorm.DB) error {
			var old aiChange
			err := tx.Where("id=?", change.ID).Take(&old).Error
			if err == nil {
				if old.TokenID != change.TokenID || old.Action != in.Action {
					return ErrConflict
				}
				return nil
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			var count int64
			if tx.Model(&telegramBinding{}).Where("user_id=? AND generation=? AND telegram_id=?", uid, link.Generation, link.TelegramID).Count(&count).Error != nil || count != 1 {
				return ErrConflict
			}
			if err = tx.Create(&change).Error; err != nil {
				return err
			}
			if err = tx.Where("user_id=?", uid).Delete(&aiGrant{}).Error; err != nil {
				return err
			}
			if in.Action == "bind" {
				return tx.Create(&grant).Error
			}
			return nil
		})
		if e != nil {
			return v, e
		}
		if in.Action == "revoke" {
			return v, nil
		}
	}
	meta, e := b.aiAction(ctx, bridgeapi.AIMain{UserID: uid, Input: bridgeapi.AIInput{Op: "list"}})
	if e != nil {
		return v, e
	}
	v.Keys = meta.Keys
	var grant aiGrant
	e = db.Where("user_id=? AND binding_generation=?", uid, link.Generation).Take(&grant).Error
	if errors.Is(e, gorm.ErrRecordNotFound) {
		return v, nil
	}
	if e != nil {
		return v, e
	}
	v.Current = grant.TokenID
	_, err := b.aiAction(ctx, bridgeapi.AIMain{UserID: uid, TokenID: grant.TokenID, Hash: grant.KeyHash, Input: bridgeapi.AIInput{Op: "status"}})
	v.Invalid = err != nil
	return v, nil
}
func (b *TelegramBridge) telegramAI(ctx context.Context, in bridgeapi.Request) (out bridgeapi.Result, e error) {
	link, e := b.bindingForTelegram(ctx, in.TelegramID)
	if e != nil || !bridgeapi.AIAllowed(link.UserID) {
		return out, nil
	}
	db := b.store.db.WithContext(ctx)
	var grant aiGrant
	if db.Where("user_id=? AND telegram_id=? AND binding_generation=?", link.UserID, in.TelegramID, link.Generation).Take(&grant).Error != nil {
		return out, nil
	}
	q := *in.AI
	if q.Generation != "" && q.Generation != grant.Generation {
		return out, ErrConflict
	}
	if q.Op == "revoke" {
		if q.Generation != grant.Generation {
			return out, ErrConflict
		}
		return out, db.Where("user_id=? AND generation=?", link.UserID, grant.Generation).Delete(&aiGrant{}).Error
	}
	meta, e := b.aiAction(ctx, bridgeapi.AIMain{UserID: link.UserID, TokenID: grant.TokenID, Hash: grant.KeyHash, Input: q})
	if e != nil {
		return out, e
	}
	var count int64
	if db.Model(&aiGrant{}).Where("user_id=? AND generation=?", link.UserID, grant.Generation).Count(&count).Error != nil || count != 1 {
		return out, ErrConflict
	}
	meta.Hash = ""
	return bridgeapi.Result{Bound: true, BindingGeneration: grant.Generation, AI: meta}, nil
}
