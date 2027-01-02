package support

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"github.com/QuantumNous/new-api/support/bridgeapi"
	"gorm.io/gorm"
	"net/http"
	"strings"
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
	if b == nil {
		fail(w, 404, "disabled")
		return
	}
	var in aiWebInput
	if r.Method == "POST" {
		if !decode(w, r, &in) {
			return
		}
		if !validKey(in.ID) || len(in.Binding) != 64 || in.Action != "revoke" || in.TokenID != 0 {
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
	Keys    []bridgeapi.AIKey `json:"keys,omitempty"`
	Current int               `json:"current"`
	Invalid bool              `json:"invalid"`
}

func (b *TelegramBridge) aiWeb(ctx context.Context, uid int, in aiWebInput) (v aiWebView, e error) {
	allowed := bridgeapi.AIAllowed(uid) && b.cfg.Actions != nil
	if !allowed && in.Action != "" && in.Action != "revoke" {
		return v, ErrNotFound
	}
	db := b.store.db.WithContext(ctx)
	var link telegramBinding
	if err := db.Where("user_id=?", uid).Take(&link).Error; err != nil {
		return v, notFound(err)
	}
	v.Binding = tokenDigest(link.Generation)
	var current aiGrant
	err := db.Where("user_id=? AND binding_generation=?", uid, link.Generation).Take(&current).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return v, err
	}
	if !allowed && current.Generation == "" && in.Action != "revoke" {
		return v, ErrNotFound
	}
	if strings.HasPrefix(current.KeyHash, "tg2:") {
		v.Binding = tokenDigest(link.Generation + ":" + current.Generation)
		if in.Action == "bind" {
			return v, ErrConflict
		}
	}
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
			var live aiGrant
			check := tx.Where("user_id=?", uid).Take(&live).Error
			if check != nil && !errors.Is(check, gorm.ErrRecordNotFound) || live.Generation != current.Generation {
				return ErrConflict
			}
			if err = b.clearGrant(ctx, tx, uid, current.Generation); err != nil {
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
	grant := current
	if grant.Generation == "" {
		return v, nil
	}
	v.Current = grant.TokenID
	if !allowed {
		v.Invalid = true
		return v, nil
	}
	_, err = b.aiAction(ctx, bridgeapi.AIMain{UserID: uid, TokenID: grant.TokenID, Hash: grant.KeyHash, Input: bridgeapi.AIInput{Op: "status", Generation: grant.Generation}})
	v.Invalid = err != nil
	return v, nil
}
func (b *TelegramBridge) telegramAI(ctx context.Context, in bridgeapi.Request) (out bridgeapi.Result, e error) {
	link, e := b.bindingForTelegram(ctx, in.TelegramID)
	if errors.Is(e, ErrNotFound) {
		return out, nil
	}
	if e != nil {
		return out, e
	}
	allowed := bridgeapi.AIAllowed(link.UserID)
	db := b.store.db.WithContext(ctx)
	if in.AI == nil {
		return out, ErrConflict
	}
	q := *in.AI
	if !allowed && q.Op != "status" && q.Op != "revoke" {
		return out, nil
	}
	if q.Op == "offer" || q.Op == "accept" || q.Op == "decline" {
		return b.walletConsent(ctx, link, q)
	}
	var grant aiGrant
	if err := db.Where("user_id=? AND telegram_id=? AND binding_generation=?", link.UserID, in.TelegramID, link.Generation).Take(&grant).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return out, err
		}
		if q.Op == "catalog" && q.Generation == "" {
			return bridgeapi.Result{Bound: true, BindingGeneration: tokenDigest(link.Generation), AI: &bridgeapi.AIResult{}}, nil
		}
		return out, nil
	}
	if q.Generation != "" && q.Generation != grant.Generation {
		return out, ErrConflict
	}
	if !allowed && q.Op == "status" {
		return bridgeapi.Result{Bound: true, BindingGeneration: grant.Generation, AI: &bridgeapi.AIResult{Key: &bridgeapi.AIKey{Disabled: "disabled"}}}, nil
	}
	if q.Op == "revoke" {
		if q.Generation != grant.Generation {
			return out, ErrConflict
		}
		if b.cfg.AdmitWrite != nil {
			if err := b.cfg.AdmitWrite(); err != nil {
				return out, err
			}
		}
		return bridgeapi.Result{Bound: true, BindingGeneration: grant.Generation, AI: &bridgeapi.AIResult{}}, db.Transaction(func(tx *gorm.DB) error { return b.clearGrant(ctx, tx, link.UserID, grant.Generation) })
	}
	if !q.Valid() {
		return out, ErrConflict
	}
	q.Generation = grant.Generation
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
