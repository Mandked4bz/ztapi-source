package claude

import (
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
	"strings"
	"testing"
)

func TestZTAPIClaude56NativeSearchEvidence(t *testing.T) {
	for _, bad := range []string{"", `{"server_tool_use":{"web_search_requests":3}}`, `{"server_tool_use":{"web_search_requests":1,"other":1}}`, `{"cache_unknown":9}`, `{"server_tool_use":{"web_search_requests":1,"web_search_requests":1}}`, `{"output_tokens_details":{"audio_tokens":1}}`} {
		info := &relaycommon.RelayInfo{ZTAPIPublicationSnapshot: &relaycommon.ZTAPIPublicationSnapshot{}, ZTAPIMetering: &relaycommon.ZTAPIMeteringEvidence{Version: 1, QianxingNoToolsWireSHA256: strings.Repeat("a", 64)}}
		captureClaudeStreamUsageEvidence(info, `{"message":{"usage":{"input_tokens":343,"output_tokens":1}}}`, "message_start")
		captureClaudeStreamUsageEvidence(info, `{"usage":{"output_tokens":1046,"server_tool_use":{"web_search_requests":1}}}`, "message_delta")
		require.EqualValues(t, 1, info.ZTAPIMetering.QianxingSearchCalls)
		require.NotEmpty(t, info.ZTAPIMetering.QianxingNoToolsWireSHA256)
		if bad != "" {
			captureQianxingSearchEvidence(info, bad)
			require.Empty(t, info.ZTAPIMetering.QianxingNoToolsWireSHA256)
		}
	}
}
