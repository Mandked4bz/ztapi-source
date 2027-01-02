package common

import "context"

type walletContextKey struct{}
type TelegramWalletScope struct {
	UID, TokenID                              int
	Generation, Path, Model, Price, RequestID string
}

// Only the signed support action constructs this in-process request. Headers
// (including X-Request-ID) never confer permission to charge a wallet.
func WithTelegramWallet(ctx context.Context, scope TelegramWalletScope) context.Context {
	return context.WithValue(ctx, walletContextKey{}, scope)
}
func TelegramWalletFrom(ctx context.Context) (TelegramWalletScope, bool) {
	s, ok := ctx.Value(walletContextKey{}).(TelegramWalletScope)
	return s, ok
}
func (s TelegramWalletScope) MatchesTask(ctx context.Context) bool {
	return s.RequestID != "" && ctx.Value(telegramTaskContextKey{}) == s.RequestID
}
