//go:build s89offline && s90offline

package support

import (
	"context"
	b "github.com/QuantumNous/new-api/support/bridgeapi"
	"gorm.io/gorm"
	"net/http"
	"time"
)

type offlineUser struct{ Source }

func (offlineUser) Identity(_ context.Context, id int) (Identity, error) {
	return Identity{ID: id, Status: 1}, nil
}

// In-memory fixture: the two signed HTTP clients still serialize, authenticate
// and verify nonces. Only the sockets and login fixture are substituted.
func OfflineGrant(db *gorm.DB, rt http.RoundTripper, secret, bridge []byte, uid, token int) (*TelegramBridge, error) {
	st, e := NewStore(db)
	if e != nil {
		return nil, e
	}
	ac := &supportActionClient{endpoint: "http://fixture.invalid" + b.ActionsPath, secret: secret, http: &http.Client{Transport: rt}}
	svc, e := NewTelegramBridge(st, offlineUser{}, TelegramBridgeConfig{Secret: bridge, BotUsername: "test_bot", Actions: ac})
	if e != nil {
		return nil, e
	}
	gen := tokenDigest("fixture")
	if e = db.Create(&telegramBinding{UserID: uid, TelegramID: 99, Generation: gen, BoundAt: time.Now()}).Error; e != nil {
		return nil, e
	}
	if token == 0 {
		call := func(q b.AIInput) (b.Result, error) {
			return svc.Execute(context.Background(), b.Request{Action: b.AI, TelegramID: 99, AI: &q, IdempotencyKey: "tg-ai:v1:" + q.Task})
		}
		offer, err := call(b.AIInput{Op: "offer"})
		if err != nil || offer.AI == nil || offer.AI.Consent == "" {
			return nil, ErrConflict
		}
		_, err = call(b.AIInput{Op: "accept", Task: tokenDigest(offer.AI.Consent)})
		return svc, err
	}
	_, e = svc.aiWeb(context.Background(), uid, aiWebInput{Action: "bind", Binding: tokenDigest(gen), TokenID: token, ID: "offline-only-request"})
	return svc, e
}
