package support

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/model"
	b "github.com/QuantumNous/new-api/support/bridgeapi"
	"github.com/stretchr/testify/require"
)

func TestS90R3BindingHTTP(t *testing.T) {
	for _, mode := range []string{"wallet", "free", "omitted", "outside", "paused", "offline"} {
		t.Run(mode, func(t *testing.T) {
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

			switch mode {
			case "outside":
				t.Setenv("TELEGRAM_AI_ALLOW_UIDS", "107")
			case "paused":
				require.NoError(t, os.WriteFile(pause, nil, 0600))
			case "offline":
				acts.offline = true
			}
			const path = "/api/support/telegram-binding"
			read := func() map[string]any {
				rec := requestSupport(h, auth, 8, "GET", path, "", "")
				require.Equal(t, 200, rec.Code)
				return responseData(t, rec)
			}
			pending := read()
			require.Equal(t, float64(8), pending["account_id"])
			require.Equal(t, "fixture_bot", pending["bot_username"])
			enabled := mode != "outside" && mode != "paused"
			require.Equal(t, enabled, pending["ai_enabled"] == true)
			option := `,"enable_ai":true`
			if mode == "free" {
				option = `,"enable_ai":false`
			}
			if mode == "omitted" {
				option = ""
			}
			body := fmt.Sprintf(`{"action":"confirm","challenge_id":%q,"idempotency_key":"r3-confirm-submit"%s}`, v.Pending.ID, option)
			rec := requestSupport(h, auth, 8, "POST", path, body, "https://ztapi.example")
			success := enabled && mode != "offline"
			if success {
				require.Equal(t, 200, rec.Code)
				require.Equal(t, 200, requestSupport(h, auth, 8, "POST", path, body, "https://ztapi.example").Code)
			} else {
				require.GreaterOrEqual(t, rec.Code, 400)
			}
			after := read()
			require.Equal(t, success, after["bound"] == true)
			require.Equal(t, mode == "wallet", after["ai_granted"] == true)
			var count int64
			require.NoError(t, model.DB.Model(&model.Token{}).Where("key_hash LIKE ?", "tg2:%").Count(&count).Error)
			if mode == "wallet" {
				require.EqualValues(t, 1, count)
			} else {
				require.Zero(t, count)
			}
			require.EqualValues(t, count, acts.opens)
		})
	}
}
