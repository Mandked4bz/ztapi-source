package support

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	b "github.com/QuantumNous/new-api/support/bridgeapi"
	"gorm.io/gorm"
)

// A private button is valid only once, within the same binding and sender.
type walletOffer struct {
	UserID             int `gorm:"primaryKey;autoIncrement:false"`
	TelegramID         int64
	Generation, Digest string
	ExpiresAt          time.Time
}

func (walletOffer) TableName() string { return "support_telegram_wallet_offers" }

func (s *TelegramBridge) enableWallet(ctx context.Context, tx *gorm.DB, link telegramBinding, source string) error {
	var salt [32]byte
	if _, err := rand.Read(salt[:]); err != nil {
		return err
	}
	gen := hex.EncodeToString(salt[:])
	meta, err := s.aiAction(ctx, b.AIMain{UserID: link.UserID, Input: b.AIInput{Op: "wallet_open", Generation: gen}})
	if err != nil || meta.Key == nil || meta.Key.ID <= 0 || len(meta.Hash) != 64 || !strings.HasPrefix(meta.Hash, "tg2:") {
		return ErrConflict
	}
	grant := aiGrant{link.UserID, link.TelegramID, link.Generation, gen, meta.Key.ID, meta.Hash, s.now()}
	if err = tx.Create(&grant).Error; err != nil {
		return err
	}
	return tx.Create(&aiChange{tokenDigest("open:" + gen), "wallet-v2:" + source, tokenDigest(link.Generation), grant.TokenID, s.now()}).Error
}

// Disable the non-bearer principal before removing the support grant. The
// settlement owner lock serializes this fence with new wallet reservations.
func (s *TelegramBridge) clearGrant(ctx context.Context, tx *gorm.DB, uid int, expected string) error {
	var grant aiGrant
	err := tx.Where("user_id=?", uid).Take(&grant).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if expected != "" && grant.Generation != expected {
		return ErrConflict
	}
	if strings.HasPrefix(grant.KeyHash, "tg2:") {
		_, err = s.aiAction(ctx, b.AIMain{UserID: uid, TokenID: grant.TokenID, Hash: grant.KeyHash, Input: b.AIInput{Op: "wallet_close", Generation: grant.Generation}})
		if err != nil {
			return err
		}
		if err = tx.Create(&aiChange{tokenDigest("close:" + grant.Generation), "wallet-v2:close", tokenDigest(grant.BindingGeneration), grant.TokenID, s.now()}).Error; err != nil {
			return err
		}
	}
	if err = tx.Where("user_id=?", uid).Delete(&walletOffer{}).Error; err != nil {
		return err
	}
	return tx.Where("user_id=?", uid).Delete(&aiGrant{}).Error
}

func (s *TelegramBridge) walletConsent(ctx context.Context, link telegramBinding, q b.AIInput) (b.Result, error) {
	if !q.Valid() || s.cfg.Actions == nil {
		return b.Result{}, ErrConflict
	}
	if s.cfg.AdmitWrite != nil {
		if e := s.cfg.AdmitWrite(); e != nil {
			return b.Result{}, e
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := b.Result{Bound: true, BindingGeneration: tokenDigest(link.Generation), AI: &b.AIResult{}}
	err := s.store.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var n int64
		if tx.Model(&telegramBinding{}).Where("user_id=? AND telegram_id=? AND generation=?", link.UserID, link.TelegramID, link.Generation).Count(&n).Error != nil || n != 1 {
			return ErrConflict
		}
		if tx.Model(&aiGrant{}).Where("user_id=?", link.UserID).Count(&n).Error != nil || n != 0 {
			return ErrConflict
		}
		if q.Op == "offer" {
			var salt [16]byte
			if _, err := rand.Read(salt[:]); err != nil {
				return err
			}
			out.AI.Consent = hex.EncodeToString(salt[:])
			return tx.Save(&walletOffer{link.UserID, link.TelegramID, link.Generation, tokenDigest(out.AI.Consent), s.now().Add(5 * time.Minute)}).Error
		}
		del := tx.Where("user_id=? AND telegram_id=? AND generation=? AND digest=? AND expires_at>?", link.UserID, link.TelegramID, link.Generation, q.Task, s.now()).Delete(&walletOffer{})
		if del.Error != nil || del.RowsAffected != 1 {
			return ErrConflict
		}
		if q.Op == "decline" {
			return nil
		}
		if q.Op != "accept" {
			return ErrConflict
		}
		return s.enableWallet(ctx, tx, link, "private")
	})
	if err != nil {
		return b.Result{}, err
	}
	return out, nil
}
