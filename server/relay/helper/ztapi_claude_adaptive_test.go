package helper

import (
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"testing"
)

func TestZTAPIClaude56Adaptive(t *testing.T) {
	for _, name := range []string{"claude-opus-5-6", "claude-sonnet-5-6", "claude-opus-5-5", "claude-opus-4-7"} {
		for _, tc := range []struct {
			hint   string
			budget int
			effort string
		}{
			{"", 1024, "low"}, {"", 2048, "medium"}, {"", 4096, "high"}, {"", 8192, "max"}, {"-thinking", 0, "high"}, {"-medium", 0, "medium"}, {"-high", 0, "high"}, {"-low", 0, "low"}, {"-max", 0, "max"}, {"-none", 0, "none"},
		} {
			n := tc.budget
			temp := .7
			top := 4
			req := &dto.ClaudeRequest{Model: name + tc.hint, Temperature: &temp, TopP: &temp, TopK: &top}
			if n > 0 {
				req.Thinking = &dto.Thinking{Type: "enabled", BudgetTokens: &n}
			}
			ok, err := NormalizeClaudeAdaptiveThinking(req, nil, true)
			require.NoError(t, err)
			require.True(t, ok)
			require.Equal(t, name, req.Model)
			require.Nil(t, req.Temperature)
			require.Nil(t, req.TopP)
			require.Nil(t, req.TopK)
			require.Nil(t, req.Thinking.BudgetTokens)
			if tc.effort == "none" {
				require.Equal(t, "disabled", req.Thinking.Type)
				continue
			}
			require.Equal(t, "adaptive", req.Thinking.Type)
			require.Equal(t, "summarized", req.Thinking.Display)
			require.Equal(t, tc.effort, gjson.GetBytes(req.OutputConfig, "effort").String())
		}
	}
}
