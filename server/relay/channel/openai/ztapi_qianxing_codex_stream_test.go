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

	rewritten := strings.Replace(wire, `"timing_scope":"logical_turn","response_id":"resp_0e5c70e63f8d6d8a016b2203b1dcd887d297543d332818859d"`,
		`"timing_scope":"logical_turn","response_id":"resp_other"`, 1)
	require.NotEqual(t, wire, rewritten)
	_, apiErr, _, _, replay := runNativeResponses(t, true, true, rewritten)
	require.Nil(t, apiErr)
	require.Equal(t, out, replay)
}

func TestZTAPIVendorTelemetryBoundaries(t *testing.T) {
	const terminal = "data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_outer\",\"status\":\"completed\",\"usage\":{\"input_tokens\":3,\"output_tokens\":1,\"total_tokens\":4}}}\n\n"
	const created = "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_outer\"}}\n\n"
	t.Run("business identity must not change", func(t *testing.T) {
		_, apiErr, _, info, out := runNativeResponses(t, true, true, created+strings.Replace(terminal, "resp_outer", "resp_other", 1))
		require.NotNil(t, apiErr)
		require.NotContains(t, out, "response.completed")
		require.Zero(t, info.ZTAPIMetering.Sanitized().UsageObservations)
	})
	for _, kind := range []string{"responsesapi.websocket_timing", "codex.response.metadata"} {
		t.Run(kind, func(t *testing.T) {
			start := "data: {\"type\":\"" + kind + "\","
			diagnostic := start + `"id":"diag","response_id":"resp_internal","error":null,"usage":null,"response":null,"timing_metrics":{"response_id":"resp_internal","error":null,"usage":null}}` + "\n\n"
			usage, apiErr, _, info, out := runNativeResponses(t, true, true, diagnostic+created+diagnostic+terminal)
			require.Nil(t, apiErr)
			require.Equal(t, 4, usage.TotalTokens)
			require.Equal(t, 1, info.ZTAPIMetering.Sanitized().UsageObservations)
			require.Contains(t, out, "response.completed")
			require.NotContains(t, out, "diag")
			require.NotContains(t, out, "resp_internal")
			for _, field := range []string{`"usage":{}`, `"error":false`, `"timing_metrics":{"usage":0}`, `"timing_metrics":{"error":"err"}`, `"response":{"error":{}}`, `"response":{"usage":{"input_tokens":1}}`, `"id":1,"id":2`, "\"id\":\"\xff\""} {
				_, failed, _, _, body := runNativeResponses(t, true, true, created+start+field+"}\n\n"+terminal)
				require.NotNil(t, failed, field)
				require.NotContains(t, body, "response.completed")
			}
		})
	}
}
