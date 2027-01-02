package support

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	b "github.com/QuantumNous/new-api/support/bridgeapi"
	"github.com/stretchr/testify/require"
)

// Exercise the public support handlers with a second isolated SQLite database
// for the accounting owner. Substitute only the process boundary and catalog.
type localWalletActions struct {
	offline       bool
	opens, closes int
}

func (a *localWalletActions) ExecuteAction(ctx context.Context, r b.ActionRequest) (b.ActionResult, error) {
	if a.offline || !r.Valid() {
		return b.ActionResult{}, errors.New("test unavailable")
	}
	m := r.AI
	res := b.ActionResult{State: "ok", AI: &b.AIResult{}}
	switch m.Input.Op {
	case "wallet_open":
		if !b.AIAllowed(m.UserID) {
			return b.ActionResult{}, ErrConflict
		}
		token, e := model.OpenTelegramWallet(ctx, &model.User{Id: m.UserID, Group: "default"}, m.Input.Generation, []string{"zt-example"})
		if e != nil {
			return b.ActionResult{}, e
		}
		a.opens++
		res.AI.Key = &b.AIKey{ID: token.Id}
		res.AI.Hash = token.KeyHash
	case "wallet_close":
		if m.Hash != model.TelegramWalletHash(m.UserID, m.Input.Generation) {
			return b.ActionResult{}, ErrConflict
		}
		a.closes++
		return res, model.CloseTelegramWallet(ctx, m.UserID, m.TokenID, m.Input.Generation)
	default:
		return b.ActionResult{}, errors.New("unexpected action")
	}
	return res, nil
}
func TestS90R21Shutdown(t *testing.T) {
	for _, mode := range []string{"removed", "off", "pause"} {
		for _, path := range []string{"website", "bot", "unbind"} {
			t.Run(mode+"/"+path, func(t *testing.T) {
				t.Setenv("TELEGRAM_AI_ENABLED", "true")
				pause := filepath.Join(t.TempDir(), "pause")
				t.Setenv("TELEGRAM_AI_PAUSE_FILE", pause)
				t.Setenv("TELEGRAM_AI_ALLOW_UIDS", "8")
				h, st, src, _, auth := supportHTTP(t)
				old := model.DB
				model.DB = testStore(t).db
				t.Cleanup(func() { model.DB = old })
				require.NoError(t, model.DB.AutoMigrate(&model.Token{}))
				acts := &localWalletActions{}
				svc, e := NewTelegramBridge(st, src, TelegramBridgeConfig{Secret: []byte(strings.Repeat("s", 32)), BotUsername: "fixture_bot", Actions: acts})
				require.NoError(t, e)
				h.(*handler).cfg.TelegramBridge = svc
				ctx := context.Background()
				v, e := svc.UpdateBinding(ctx, 8, BindingInput{Action: "create", IdempotencyKey: "shutdown-create"})
				require.NoError(t, e)
				_, e = svc.Execute(ctx, b.Request{Action: "claim_binding", TelegramID: 99, Token: challengeToken(t, v)})
				require.NoError(t, e)
				v, e = svc.UpdateBinding(ctx, 8, BindingInput{Action: "confirm", ChallengeID: v.Pending.ID, IdempotencyKey: "shutdown-confirm", EnableAI: true})
				require.NoError(t, e)
				require.True(t, v.AIGranted && v.AIEnabled)
				var grant aiGrant
				require.NoError(t, st.db.Take(&grant).Error)
				if mode == "removed" {
					t.Setenv("TELEGRAM_AI_ALLOW_UIDS", "107")
				} else if mode == "pause" {
					require.NoError(t, os.WriteFile(pause, nil, 0600))
				} else {
					t.Setenv("TELEGRAM_AI_ENABLED", "false")
				}
				v, e = svc.Binding(ctx, 8)
				require.NoError(t, e)
				require.True(t, v.Bound && v.AIGranted && !v.AIEnabled)
				get := func() map[string]any {
					rec := requestSupport(h, auth, 8, "GET", "/api/support/telegram-ai-key", "", "")
					require.Equal(t, 200, rec.Code)
					return responseData(t, rec)
				}
				view := get()
				require.Equal(t, true, view["invalid"])
				require.Equal(t, float64(grant.TokenID), view["current"])
				do := func(q b.AIInput) (b.Result, error) {
					return svc.Execute(ctx, b.Request{Action: b.AI, TelegramID: 99, AI: &q, IdempotencyKey: "tg-ai:v1:" + q.Task})
				}
				for _, op := range []string{"catalog", "offer", "accept", "decline", "invoke", "lookup", "ack"} {
					q := b.AIInput{Op: op}
					if op == "accept" || op == "decline" {
						q.Task = strings.Repeat("b", 64)
					}
					if op == "invoke" || op == "lookup" || op == "ack" {
						q.Task = strings.Repeat("a", 64)
						q.Generation = grant.Generation
					}
					require.True(t, q.Valid())
					denied, _ := do(q)
					require.False(t, denied.Bound)
					require.Nil(t, denied.AI)
				}
				status, e := do(b.AIInput{Op: "status"})
				require.NoError(t, e)
				require.Equal(t, grant.Generation, status.BindingGeneration)
				require.Equal(t, &b.AIKey{Disabled: "disabled"}, status.AI.Key)
				change := func() bool {
					switch path {
					case "bot":
						result, err := do(b.AIInput{Op: "revoke", Generation: grant.Generation})
						return err == nil && result.Bound
					case "website":
						body := fmt.Sprintf(`{"binding":%q,"action":"revoke","idempotency_key":"test-off-revoke"}`, view["binding"])
						rec := requestSupport(h, auth, 8, "POST", "/api/support/telegram-ai-key", body, "https://ztapi.example")
						if rec.Code != 200 {
							return false
						}
						require.Equal(t, float64(0), responseData(t, rec)["current"])
						return true
					default:
						rec := requestSupport(h, auth, 8, "POST", "/api/support/telegram-binding", `{"action":"unbind","idempotency_key":"test-off-unbind"}`, "https://ztapi.example")
						return rec.Code == 200
					}
				}
				acts.offline = true
				require.False(t, change())
				v, e = svc.Binding(ctx, 8)
				require.NoError(t, e)
				require.True(t, v.Bound && v.AIGranted)
				var saved aiGrant
				require.NoError(t, st.db.Take(&saved).Error)
				require.Equal(t, grant.Generation, saved.Generation)
				var row model.Token
				require.NoError(t, model.DB.First(&row, grant.TokenID).Error)
				require.Equal(t, common.TokenStatusEnabled, row.Status)
				acts.offline = false
				require.True(t, change())
				require.NoError(t, model.DB.First(&row, grant.TokenID).Error)
				require.Equal(t, common.TokenStatusDisabled, row.Status)
				require.Zero(t, row.UsedQuota)
				var count int64
				require.NoError(t, st.db.Model(&aiGrant{}).Count(&count).Error)
				require.Zero(t, count)
				v, e = svc.Binding(ctx, 8)
				require.NoError(t, e)
				require.Equal(t, path != "unbind", v.Bound)
				require.False(t, v.AIGranted)
				require.Equal(t, 404, requestSupport(h, auth, 8, "GET", "/api/support/telegram-ai-key", "", "").Code)
				require.Equal(t, 1, acts.opens)
				require.Equal(t, 1, acts.closes)
				t.Logf("offline rollback retained generation; disabled=%d grant_count=%d bound=%t usage=%d", row.Status, count, v.Bound, row.UsedQuota)
			})
		}
	}
}

func TestS90R21StorageError(t *testing.T) {
	t.Setenv("TELEGRAM_AI_ENABLED", "true")
	t.Setenv("TELEGRAM_AI_ALLOW_UIDS", "8")
	s, st, _, _ := bindingHarness(t)
	bindTestUser(t, s, 8, 99, "storage-fault")
	for _, table := range []any{&aiGrant{}, &telegramBinding{}} {
		require.NoError(t, st.db.Migrator().DropTable(table))
		for _, op := range []string{"status", "catalog"} {
			_, e := s.Execute(context.Background(), b.Request{Action: b.AI, TelegramID: 99, AI: &b.AIInput{Op: op}, IdempotencyKey: "tg-ai:v1:"})
			require.Error(t, e)
			require.NotErrorIs(t, e, ErrNotFound)
		}
	}
}
