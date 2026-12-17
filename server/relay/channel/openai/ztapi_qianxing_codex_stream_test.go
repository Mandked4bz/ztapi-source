package openai

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// This fixture reconstructs the observed #22373 envelope and frame order.
// Tool arguments, header values, and the terminal usage are synthetic.
func TestZTAPINativeQianxingCodexTelemetryStream(t *testing.T) {
	raw, err := os.ReadFile("../../../testdata/qianxing_codex_responses_22373.sse")
	require.NoError(t, err)
	wire := strings.ReplaceAll(string(raw), "\r\n", "\n")
	frames := strings.Split(strings.TrimSpace(wire), "\n\n")
	require.Len(t, frames, 135)
	require.Contains(t, frames[0], "event: codex.response.metadata")
	require.Contains(t, frames[133], "event: responsesapi.websocket_timing")
	require.Contains(t, frames[134], "event: response.completed")
	usage, apiErr, _, info, out := runNativeResponses(t, true, true, wire)
	require.Nil(t, apiErr)
	require.Equal(t, 4, usage.TotalTokens)
	require.Equal(t, 1, info.ZTAPIMetering.Sanitized().UsageObservations)
	require.Equal(t, strings.Join(frames[1:133], "\n\n")+"\n\n"+frames[134]+"\n\n", out)

	t.Run("timing does not match the response", func(t *testing.T) {
		bad := strings.Replace(wire, `"timing_scope":"logical_turn","response_id":"resp_0e5c70e63f8d6d8a016b2203b1dcd887d297543d332818859d"`,
			`"timing_scope":"logical_turn","response_id":"resp_other"`, 1)
		_, apiErr, _, _, out := runNativeResponses(t, true, true, bad)
		require.NotNil(t, apiErr)
		require.NotContains(t, out, "event: response.completed")
	})
}
