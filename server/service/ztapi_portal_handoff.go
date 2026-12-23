package service

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-redis/redis/v8"
)

const PortalHandoffLifetime = 30 * time.Second

var (
	ErrPortalHandoffInvalid     = errors.New("invalid portal handoff")
	ErrPortalHandoffLimited     = errors.New("portal handoff rate limited")
	ErrPortalHandoffUnavailable = errors.New("portal handoff unavailable")
)

type PortalHandoff struct {
	UserID         int    `json:"user_id"`
	SessionVersion int64  `json:"session_version"`
	Page           string `json:"page"`
	IssuedAt       int64  `json:"iat"`
}

func ValidPortalPage(page string) bool { return page == "topup" || page == "billing" }

func ValidPortalCode(code string) bool { return isCanonicalSessionID(code, 32) }

func portalRedisContext(ctx context.Context) (context.Context, context.CancelFunc, error) {
	if !common.RedisEnabled || common.RDB == nil {
		return nil, nil, ErrPortalHandoffUnavailable
	}
	bounded, cancel := context.WithTimeout(ctx, 2*time.Second)
	return bounded, cancel, nil
}

var portalRateLimit = redis.NewScript(`
local n=redis.call('INCR',KEYS[1])
if n==1 then redis.call('EXPIRE',KEYS[1],60) end
return n
`)

func LimitPortalHandoff(ctx context.Context, action, ip string, userID int) error {
	ctx, cancel, err := portalRedisContext(ctx)
	if err != nil {
		return err
	}
	defer cancel()
	keys := []string{"ztapi:portal_rate:" + action + ":ip:" + sha256Hex(ip)}
	if userID > 0 {
		keys = append(keys, "ztapi:portal_rate:"+action+":uid:"+strconv.Itoa(userID))
	}
	for _, key := range keys {
		n, err := portalRateLimit.Run(ctx, common.RDB, []string{key}).Int()
		if err != nil {
			return ErrPortalHandoffUnavailable
		}
		if n > 15 {
			return ErrPortalHandoffLimited
		}
	}
	return nil
}

func IssuePortalHandoff(ctx context.Context, handoff PortalHandoff) (string, error) {
	if handoff.UserID <= 0 || handoff.SessionVersion < 0 || !ValidPortalPage(handoff.Page) {
		return "", ErrPortalHandoffInvalid
	}
	ctx, cancel, err := portalRedisContext(ctx)
	if err != nil {
		return "", err
	}
	defer cancel()
	handoff.IssuedAt = time.Now().Unix()
	value, err := json.Marshal(handoff)
	if err != nil {
		return "", ErrPortalHandoffUnavailable
	}
	code, err := randomBase64URL(32)
	if err != nil {
		return "", ErrPortalHandoffUnavailable
	}
	ok, err := common.RDB.SetNX(ctx, "ztapi:portal_handoff:"+sha256Hex(code), value, PortalHandoffLifetime).Result()
	if err != nil || !ok {
		return "", ErrPortalHandoffUnavailable
	}
	return code, nil
}

func ConsumePortalHandoff(ctx context.Context, code string) (PortalHandoff, error) {
	var handoff PortalHandoff
	if !ValidPortalCode(code) {
		return handoff, ErrPortalHandoffInvalid
	}
	ctx, cancel, err := portalRedisContext(ctx)
	if err != nil {
		return handoff, err
	}
	defer cancel()
	value, err := common.RDB.Do(ctx, "GETDEL", "ztapi:portal_handoff:"+sha256Hex(code)).Text()
	if errors.Is(err, redis.Nil) {
		return handoff, ErrPortalHandoffInvalid
	}
	if err != nil {
		return handoff, ErrPortalHandoffUnavailable
	}
	now := time.Now().Unix()
	if json.Unmarshal([]byte(value), &handoff) != nil || handoff.UserID <= 0 ||
		handoff.SessionVersion < 0 || !ValidPortalPage(handoff.Page) ||
		handoff.IssuedAt <= 0 || handoff.IssuedAt > now || now-handoff.IssuedAt >= 30 {
		return PortalHandoff{}, ErrPortalHandoffInvalid
	}
	return handoff, nil
}
