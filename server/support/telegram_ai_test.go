package support

import (
	"context"
	"errors"
	"fmt"
	b "github.com/QuantumNous/new-api/support/bridgeapi"
	"github.com/stretchr/testify/require"
	"strings"
	"testing"
)

type aiActionMock struct{ revoked bool }

func (m *aiActionMock) ExecuteAction(ctx context.Context, a b.ActionRequest) (b.ActionResult, error) {
	if a.AI.UserID != 8 || a.AI.TokenID != 0 && a.AI.TokenID != 4 || m.revoked {
		return b.ActionResult{}, errors.New("denied")
	}
	key := b.AIKey{ID: 4, Name: "own"}
	return b.ActionResult{State: "ok", AI: &b.AIResult{Keys: []b.AIKey{key}, Key: &key, Hash: strings.Repeat("e", 64)}}, nil
}
func TestS90WebsiteAndPrivateRevoke(t *testing.T) {
	t.Setenv("TELEGRAM_AI_ENABLED", "true")
	t.Setenv("TELEGRAM_AI_ALLOW_UIDS", "8")
	h, store, source, _, token := supportHTTP(t)
	mock := &aiActionMock{}
	svc, e := NewTelegramBridge(store, source, TelegramBridgeConfig{Secret: []byte(strings.Repeat("s", 32)), BotUsername: "ztapi_bot", Now: h.(*handler).cfg.Now, Actions: mock})
	require.NoError(t, e)
	h.(*handler).cfg.TelegramBridge = svc
	path := "/api/support/telegram-ai-key"
	read := func() string {
		rec := requestSupport(h, token, 8, "GET", path, "", "")
		require.Equal(t, 200, rec.Code)
		require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
		require.NotContains(t, rec.Body.String(), strings.Repeat("e", 64))
		return responseData(t, rec)["binding"].(string)
	}
	require.Equal(t, 401, requestSupport(h, "", 8, "GET", path, "", "").Code)
	require.Equal(t, 403, requestSupport(h, token, 8, "POST", path, "{}", "https://evil.example").Code)
	bindTestUser(t, svc, 8, 99, "s90-website-bind")
	binding := read()
	for _, allowed := range []string{"", "107", "8,no", "8,*", "08", "8,"} {
		t.Setenv("TELEGRAM_AI_ALLOW_UIDS", allowed)
		v, err := svc.bindingView(context.Background(), 8)
		require.NoError(t, err)
		require.False(t, v.AIEnabled)
		require.Equal(t, 404, requestSupport(h, token, 8, "GET", path, "", "").Code)
		_, err = svc.aiWeb(context.Background(), 8, aiWebInput{})
		require.Error(t, err)
	}
	t.Setenv("TELEGRAM_AI_ALLOW_UIDS", "107,8")
	v, err := svc.bindingView(context.Background(), 8)
	require.NoError(t, err)
	require.True(t, v.AIEnabled)
	mutate := func(action, id string, key int) int {
		return requestSupport(h, token, 8, "POST", path, fmt.Sprintf(`{"action":%q,"idempotency_key":%q,"binding":%q,"token_id":%d}`, action, id, binding, key), "https://ztapi.example").Code
	}
	require.NotEqual(t, 200, mutate("bind", "foreign-key", 7))
	require.Equal(t, 400, mutate("bind", "bind-key-1", 4))
	// Simulate pre-upgrade explicit grants without reopening the customer endpoint.
	legacy := func(id string, key int) error {
		_, err := svc.aiWeb(context.Background(), 8, aiWebInput{Action: "bind", Binding: binding, ID: id, TokenID: key})
		return err
	}
	require.Error(t, legacy("foreign-key", 7))
	require.NoError(t, legacy("bind-key-1", 4))
	call := func(tg int64, op, gen string) b.Result {
		r, _ := svc.Execute(context.Background(), b.Request{Action: b.AI, AI: &b.AIInput{Op: op, Generation: gen}, TelegramID: tg, IdempotencyKey: "tg-ai:v1:"})
		return r
	}
	r := call(99, "status", "")
	require.True(t, r.Bound)
	require.Empty(t, r.AI.Hash)
	gen := r.BindingGeneration
	t.Setenv("TELEGRAM_AI_ALLOW_UIDS", "107")
	paused := call(99, "status", gen)
	require.True(t, paused.Bound)
	require.Equal(t, gen, paused.BindingGeneration)
	require.Equal(t, &b.AIKey{Disabled: "disabled"}, paused.AI.Key)
	require.False(t, call(99, "catalog", gen).Bound)
	t.Setenv("TELEGRAM_AI_ALLOW_UIDS", "*")
	require.True(t, call(99, "status", gen).Bound)
	require.NoError(t, legacy("bind-key-1", 4))
	require.Equal(t, gen, call(99, "status", "").BindingGeneration)
	require.False(t, call(88, "status", gen).Bound)
	call(88, "revoke", gen)
	require.True(t, call(99, "status", gen).Bound)
	require.Equal(t, 200, mutate("revoke", "web-revoke", 0))
	require.False(t, call(99, "status", gen).Bound)
	require.NoError(t, legacy("bind-key-2", 4))
	require.False(t, call(99, "status", gen).Bound)
	gen = call(99, "status", "").BindingGeneration
	require.Len(t, gen, 64)
	mock.revoked = true
	require.False(t, call(99, "status", gen).Bound)
	mock.revoked = false
	call(99, "revoke", gen)
	require.False(t, call(99, "status", gen).Bound)
	require.NoError(t, legacy("bind-key-3", 4))
	_, e = svc.UpdateBinding(context.Background(), 8, BindingInput{Action: "unbind", IdempotencyKey: "unbind-session"})
	require.NoError(t, e)
	bindTestUser(t, svc, 8, 99, "s90-website-again")
	require.NotEqual(t, binding, read())
	require.NotEqual(t, 200, mutate("bind", "old-binding", 4))
	require.Error(t, legacy("old-binding", 4))
	require.False(t, call(99, "status", "").Bound)
	var n int64
	require.NoError(t, store.db.Model(&aiGrant{}).Count(&n).Error)
	require.Zero(t, n)
}
