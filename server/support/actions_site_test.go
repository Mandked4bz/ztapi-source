package support

import (
	"context"
	"fmt"
	"testing"

	"github.com/QuantumNous/new-api/support/bridgeapi"
	"github.com/stretchr/testify/require"
)

type fixtureActionClient func(context.Context, bridgeapi.ActionRequest) (bridgeapi.ActionResult, error)

func (f fixtureActionClient) ExecuteAction(ctx context.Context, input bridgeapi.ActionRequest) (bridgeapi.ActionResult, error) {
	return f(ctx, input)
}

func TestSupportSiteActionBypassesProviderAndReplaysLocalResponse(t *testing.T) {
	h, store, _, provider, token := supportHTTP(t)
	const hash = "aee87b7bb3e375c7e5e96f8b1a770c1fac60d483f56267fd77e663a3e9512a1a"
	now := h.(*handler).cfg.Now()
	c, err := store.CreateConversation(context.Background(), 8, "deterministic-conversation", now)
	require.NoError(t, err)
	calls := 0
	h.(*handler).cfg.Actions = fixtureActionClient(func(_ context.Context, input bridgeapi.ActionRequest) (bridgeapi.ActionResult, error) {
		calls++
		require.Equal(t, bridgeapi.ActionRequest{Action: bridgeapi.CheckUSDTTransaction, ID: hash}, input)
		return bridgeapi.ActionResult{State: "unmatched_on_receiving_address"}, nil
	})
	path := "/api/support/conversations/" + c.ID + "/messages"
	body := fmt.Sprintf(`{"content":"USDT 转账 %s","idempotency_key":"fixture-tx-request"}`, hash)
	w := requestSupport(h, token, 8, "POST", path, body, "https://ztapi.example")
	require.Equal(t, 200, w.Code, w.Body.String())
	reply := responseData(t, w)["reply"].(map[string]any)["content"].(string)
	require.NotContains(t, reply, hash)
	require.Contains(t, reply, "已登记给负责人核查")
	again := requestSupport(h, token, 8, "POST", path, body, "https://ztapi.example")
	require.Equal(t, 200, again.Code)
	require.JSONEq(t, w.Body.String(), again.Body.String())
	require.Equal(t, 1, calls)
	require.Zero(t, provider.calls.Load())
	var n int64
	require.NoError(t, store.db.Model(&callRecord{}).Count(&n).Error)
	require.Zero(t, n)
	require.NoError(t, store.db.Model(&ticketAlert{}).Count(&n).Error)
	require.EqualValues(t, 1, n)
}
