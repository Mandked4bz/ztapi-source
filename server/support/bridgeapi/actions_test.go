package bridgeapi

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDetectSupportActionDoesNotConfuseHashOrLooseID(t *testing.T) {
	const tx = "aee87b7bb3e375c7e5e96f8b1a770c1fac60d483f56267fd77e663a3e9512a1a"
	const id = "ba2f6757-c5bf-48ac-b0ee-83859443130f"
	for raw, want := range map[string]ActionRequest{
		id: {Action: ReconcileRequest, ID: id},
		"model: zt-gpt-6.2-sol\nrequest_id: " + id + "\nHTTP: 504": {Action: ReconcileRequest, ID: id},
		tx:                                {Action: CheckUSDTTransaction, ID: tx},
		"USDT 到账？ " + strings.ToUpper(tx): {Action: CheckUSDTTransaction, ID: tx},
	} {
		got, ok := DetectAction(raw)
		require.True(t, ok)
		require.Equal(t, want, got)
	}
	for _, bad := range []string{"SHA256: " + tx, "this build hash: " + tx, id + " arbitrary prose",
		"request_id: " + id + "\nrequest_id: " + id, "USDT " + tx + " " + tx,
		"request_id: " + id + " " + tx, "request_id: 00000000000000000000000000000000", "txid: 123"} {
		_, ok := DetectAction(bad)
		require.False(t, ok, bad)
	}
}
