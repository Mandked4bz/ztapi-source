package support

import (
	"context"
	b "github.com/QuantumNous/new-api/support/bridgeapi"
	"github.com/stretchr/testify/require"
	"strings"
	"testing"
	"time"
)

type walletActions struct {
	opens, closes int
	refused       bool
}

func (w *walletActions) ExecuteAction(_ context.Context, a b.ActionRequest) (b.ActionResult, error) {
	if w.refused {
		return b.ActionResult{}, ErrConflict
	}
	if a.AI.Input.Op == "wallet_open" {
		w.opens++
	}
	if a.AI.Input.Op == "wallet_close" {
		w.closes++
	}
	return b.ActionResult{State: "ok", AI: &b.AIResult{Key: &b.AIKey{ID: 71}, Hash: "tg2:" + strings.Repeat("b", 60)}}, nil
}
func TestS90R2Consent(t *testing.T) {
	t.Setenv("TELEGRAM_AI_ENABLED", "true")
	t.Setenv("TELEGRAM_AI_ALLOW_UIDS", "8,9")
	ctx := context.Background()
	s, store, _, clock := bindingHarness(t)
	w := &walletActions{}
	s.cfg.Actions = w
	call := func(tg int64, op, task string) (b.Result, error) {
		return s.Execute(ctx, b.Request{Action: b.AI, TelegramID: tg, AI: &b.AIInput{Op: op, Task: task}, IdempotencyKey: "tg-ai:v1:" + task})
	}
	offer := func() string {
		r, e := call(99, "offer", "")
		require.NoError(t, e)
		require.Len(t, r.AI.Consent, 32)
		return tokenDigest(r.AI.Consent)
	}
	bindTestUser(t, s, 8, 99, "s90-private-binding")
	bindTestUser(t, s, 9, 100, "s90-foreign-binding")
	r, e := call(99, "catalog", "")
	require.NoError(t, e)
	require.Nil(t, r.AI.Key)
	a := offer()
	_, e = call(100, "accept", a)
	require.Error(t, e)
	*clock = clock.Add(6 * time.Minute)
	_, e = call(99, "accept", a)
	require.Error(t, e)
	a = offer()
	_, e = call(99, "decline", a)
	require.NoError(t, e)
	_, e = call(99, "accept", a)
	require.Error(t, e)
	a = offer()
	_, e = s.UpdateBinding(ctx, 8, BindingInput{Action: "unbind", IdempotencyKey: "old-link-unbind"})
	require.NoError(t, e)
	bindTestUser(t, s, 8, 99, "s90-private-rebind")
	_, e = call(99, "accept", a)
	require.Error(t, e)
	require.Zero(t, w.opens)
	a = offer()
	first := a
	a = offer()
	_, e = call(99, "accept", first)
	require.Error(t, e)
	done := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { _, err := call(99, "accept", a); done <- err }()
	}
	require.NotEqual(t, <-done == nil, <-done == nil)
	require.Equal(t, 1, w.opens)
	v, e := s.aiWeb(ctx, 8, aiWebInput{})
	require.NoError(t, e)
	require.Equal(t, 71, v.Current)
	require.Empty(t, v.Keys)
	_, e = s.aiWeb(ctx, 8, aiWebInput{Action: "bind", Binding: v.Binding, TokenID: 2, ID: "old-web-form"})
	require.Error(t, e)
	w.refused = true
	_, e = s.aiWeb(ctx, 8, aiWebInput{Action: "revoke", Binding: v.Binding, ID: "revoke-grant"})
	require.Error(t, e)
	w.refused = false
	_, e = s.aiWeb(ctx, 8, aiWebInput{Action: "revoke", Binding: v.Binding, ID: "revoke-grant"})
	require.NoError(t, e)
	require.Equal(t, 1, w.closes)
	_, e = call(99, "accept", a)
	require.Error(t, e)
	_, e = call(99, "accept", offer())
	require.NoError(t, e)
	_, e = s.aiWeb(ctx, 8, aiWebInput{Action: "revoke", Binding: v.Binding, ID: "stale-web-form"})
	require.Error(t, e)
	_, e = s.UpdateBinding(ctx, 8, BindingInput{Action: "unbind", IdempotencyKey: "new-link-unbind"})
	require.NoError(t, e)
	require.Equal(t, 2, w.closes)
	var n int64
	require.NoError(t, store.db.Model(&aiGrant{}).Count(&n).Error)
	require.Zero(t, n)
}

func TestS90R2Binding(t *testing.T) {
	t.Setenv("TELEGRAM_AI_ENABLED", "true")
	t.Setenv("TELEGRAM_AI_ALLOW_UIDS", "8")
	ctx := context.Background()
	s, _, _, _ := bindingHarness(t)
	w := &walletActions{}
	s.cfg.Actions = w
	v, e := s.UpdateBinding(ctx, 8, BindingInput{Action: "create", IdempotencyKey: "create-consent"})
	require.NoError(t, e)
	_, e = s.Execute(ctx, b.Request{Action: "claim_binding", TelegramID: 99, Token: challengeToken(t, v)})
	require.NoError(t, e)
	in := BindingInput{Action: "confirm", IdempotencyKey: "confirm-wallet", ChallengeID: v.Pending.ID, EnableAI: true}
	t.Setenv("TELEGRAM_AI_ALLOW_UIDS", "107")
	_, e = s.UpdateBinding(ctx, 8, in)
	require.Error(t, e)
	t.Setenv("TELEGRAM_AI_ALLOW_UIDS", "8")
	w.refused = true
	_, e = s.UpdateBinding(ctx, 8, in)
	require.Error(t, e)
	v, e = s.Binding(ctx, 8)
	require.NoError(t, e)
	require.False(t, v.Bound)
	w.refused = false
	for i := 0; i < 2; i++ {
		v, e = s.UpdateBinding(ctx, 8, in)
		require.NoError(t, e)
		require.True(t, v.Bound)
	}
	in.EnableAI = false
	_, e = s.UpdateBinding(ctx, 8, in)
	require.Error(t, e)
	require.Equal(t, 1, w.opens)
}
