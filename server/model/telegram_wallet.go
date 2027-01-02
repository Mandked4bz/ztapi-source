package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Marker is outside the hex bearer-digest namespace. These accounting rows have
// no API secret and are never returned by customer token management.
const TelegramWalletPrefix = "tg2:"

func publicTokens(db *gorm.DB) *gorm.DB {
	return db.Where("(key_hash IS NULL OR key_hash NOT LIKE ?)", TelegramWalletPrefix+"%")
}
func TelegramWalletHash(uid int, generation string) string {
	d := sha256.Sum256([]byte(fmt.Sprintf("telegram-wallet:v2:%d:%s", uid, generation)))
	return TelegramWalletPrefix + hex.EncodeToString(d[:30])
}

func OpenTelegramWallet(ctx context.Context, u *User, generation string, models []string) (*Token, error) {
	if len(generation) != 64 || u.Id <= 0 || len(models) == 0 || u.Group == "" || u.Group == "auto" {
		return nil, gorm.ErrInvalidData
	}
	t := &Token{UserId: u.Id, Name: "Telegram AI", KeyHash: TelegramWalletHash(u.Id, generation),
		Status: common.TokenStatusEnabled, CreatedTime: time.Now().Unix(), ExpiredTime: -1, UnlimitedQuota: true,
		Group: u.Group, ModelLimitsEnabled: true, ModelLimits: strings.Join(models, ",")}
	return t, DB.WithContext(ctx).Create(t).Error
}

func CloseTelegramWallet(ctx context.Context, uid, id int, generation string) error {
	hash := TelegramWalletHash(uid, generation)
	db := DB.WithContext(ctx).Model(&Token{}).Where("id=? AND user_id=? AND key_hash=?", id, uid, hash)
	r := db.Update("status", common.TokenStatusDisabled)
	if r.Error != nil || r.RowsAffected == 1 {
		return r.Error
	}
	// A previous close may have committed before support received its ACK.
	var t Token
	return DB.WithContext(ctx).Where("id=? AND user_id=? AND key_hash=? AND status=?", id, uid, hash, common.TokenStatusDisabled).Take(&t).Error
}

func TelegramWallet(ctx context.Context, uid, id int, generation string) (*Token, error) {
	var t Token
	err := DB.WithContext(ctx).Where("id=? AND user_id=? AND key_hash=? AND status=?", id, uid, TelegramWalletHash(uid, generation), common.TokenStatusEnabled).Take(&t).Error
	if err != nil || len(generation) != 64 || t.KeyCiphertext != "" || t.AllowIps != nil && *t.AllowIps != "" || !t.ModelLimitsEnabled || t.ModelLimits == "" || t.WorkbenchOnly || t.CrossGroupRetry || t.Group == "" || t.Group == "auto" || t.ExpiredTime != -1 || !t.UnlimitedQuota {
		return nil, gorm.ErrRecordNotFound
	}
	return &t, nil
}
