package model

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestZTAPIWorkbenchReasoningIsDistinctFromControls(t *testing.T) {
	for _, name := range []string{"gpt-6.2-astra", "claude-fable-5-2", "deepseek-v4-flash", "glm-5.3", "kimi-k2.7-code"} {
		require.True(t, ZTAPIWorkbenchSupportsReasoning(name), name)
	}
	for _, name := range []string{"gpt-4.1", "gpt-4.1-mini", "gpt-4o-mini", "gpt-image-2", "unregistered-model"} {
		require.False(t, ZTAPIWorkbenchSupportsReasoning(name), name)
	}
}

func TestZTAPIWorkbenchGenerationEffortsRequireExactEvidence(t *testing.T) {
	for _, tt := range []struct {
		model, source, upstream, client, protocol string
		channel                                   int
		want                                      bool
	}{
		{"zt-gpt-6.1-sol", "gpt-6.1-sol", "gpt-6.1-sol-hc", "responses", "responses", 2, true},
		{"zt-gpt-6.1-sol", "gpt-6.1-sol", "gpt-6.1-sol-hc", "responses", "responses", 0, false},
		{"zt-gpt-6.1-sol", "gpt-6.1-sol", "gpt-6.1-sol", "responses", "responses", 2, false},
		{"zt-gpt-6.2-sol", "gpt-6.2-sol", "gpt-6.2-sol-hc", "responses", "responses", 2, true},
		{"zt-gpt-6.2-sol", "gpt-6.2-sol", "gpt-6.2-sol", "responses", "responses", 7, false},
		{"zt-gpt-6.2-astra", "gpt-6.2-astra", "gpt-6.2-astra-hc", "responses", "responses", 2, true},
		{"zt-gpt-6.2-astra", "gpt-6.2-astra", "gpt-6.2-astra", "responses", "responses", 7, false},
		{"zt-gpt-5.6-luna", "gpt-5.6-luna", "gpt-5.6-luna-hc", "responses", "responses", 2, true},
		{"zt-gpt-5.6-sol", "gpt-5.6-sol", "gpt-5.6-sol-hc", "responses", "responses", 2, true},
		{"zt-gpt-5.6-terra", "gpt-5.6-terra", "gpt-5.6-terra-hc", "responses", "responses", 2, true},
		{"zt-gpt-6-astra", "gpt-6-astra", "gpt-6-astra-hc", "responses", "responses", 2, true},
		{"zt-gpt-6-luna", "gpt-6-luna", "gpt-6-luna-hc", "responses", "responses", 2, true},
		{"zt-gpt-6-sol", "gpt-6-sol", "gpt-6-sol-hc", "responses", "responses", 2, true},
		{"zt-gpt-6.1-terra", "gpt-6.1-terra", "gpt-6.1-terra-hc", "responses", "responses", 2, true},
		{"zt-deepseek-v4-pro", "deepseek-v4-pro", "deepseek-v4-pro-prime", "responses", "chat-completions", 2, true},
		{"zt-deepseek-v4-pro", "deepseek-v4-pro", "deepseek-v4-pro", "responses", "responses", 2, false},
		{"zt-kimi-k3.1-pro-highspeed", "kimi-k3.1-pro-highspeed", "kimi-k3.1-pro-highspeed-prime", "responses", "chat-completions", 2, true},
		{"zt-glm-5", "glm-5", "glm-5", "responses", "chat-completions", 2, true},
		{"zt-glm-5.1", "glm-5.1", "glm-5.1", "responses", "chat-completions", 2, true},
		{"zt-glm-5.2", "glm-5.2", "glm-5.2", "responses", "chat-completions", 2, false},
		{"zt-kimi-k2.7-code", "kimi-k2.7-code", "kimi-k2.7-code", "responses", "chat-completions", 2, true},
		{"zt-kimi-k3", "kimi-k3", "kimi-k3-prime", "responses", "chat-completions", 2, false},
		{"zt-claude-sonnet-5.5", "claude-sonnet-5-5", "claude-sonnet-5-5", "messages", "messages", 4, false},
		{"zt-claude-opus-5.5", "claude-opus-5-5", "claude-opus-5-5-hc", "messages", "chat-completions", 2, false},
	} {
		t.Run(tt.model+"/"+tt.upstream, func(t *testing.T) {
			e := ZTAPIWorkbenchExecution{Role: "project", ClientProtocol: tt.client, UpstreamProtocol: tt.protocol,
				SourceModel: tt.source, UpstreamModel: tt.upstream, PinnedChannelID: tt.channel}
			if tt.source == "gpt-6.1-sol" {
				e.ImageInputs, e.MaxInputTokensPerImage = ZTAPIWorkbenchInlineImageInputs, 4784
			}
			got := ZTAPIWorkbenchGenerationEfforts(tt.model, e)
			if tt.want {
				require.Equal(t, []string{"low", "medium", "high"}, got)
			} else {
				require.Empty(t, got)
			}
		})
	}
}

func TestZTAPIWorkbenchGenerationV2EffortsAreProtocolAndReceiptBound(t *testing.T) {
	e := ZTAPIWorkbenchExecution{Role: "project", ClientProtocol: "responses", UpstreamProtocol: "responses",
		SourceModel: "gpt-5.6-luna", UpstreamModel: "gpt-5.6-luna-hc", PinnedChannelID: 2}
	require.Equal(t, []string{"low", "medium", "high"}, ZTAPIWorkbenchGenerationEfforts("zt-gpt-5.6-luna", e))
	require.Equal(t, []string{"none", "low", "medium", "high", "xhigh", "max"}, ZTAPIWorkbenchGenerationEffortsV2("zt-gpt-5.6-luna", e))
	e.PinnedChannelID = 4
	require.Empty(t, ZTAPIWorkbenchGenerationEffortsV2("zt-gpt-5.6-luna", e))
	sol := ZTAPIWorkbenchExecution{Role: "project", ClientProtocol: "responses", UpstreamProtocol: "responses",
		SourceModel: "gpt-6.2-sol", UpstreamModel: "gpt-6.2-sol-hc", PinnedChannelID: 2}
	require.Equal(t, []string{"low", "medium", "high", "xhigh", "max"}, ZTAPIWorkbenchGenerationEffortsV2("zt-gpt-6.2-sol", sol))

	for _, tc := range []struct {
		public, source string
	}{
		{"zt-claude-sonnet-5.5", "claude-sonnet-5-5"},
		{"zt-claude-fable-5-2", "claude-fable-5-2"},
	} {
		native := ZTAPIWorkbenchExecution{Role: "project", ClientProtocol: "messages", UpstreamProtocol: "messages",
			SourceModel: tc.source, UpstreamModel: tc.source, PinnedChannelID: 4}
		require.Empty(t, ZTAPIWorkbenchGenerationEfforts(tc.public, native), "V1 legacy manual budget remains closed")
		require.Equal(t, []string{"low", "medium", "high", "max"}, ZTAPIWorkbenchGenerationEffortsV2(tc.public, native))
		native.PinnedChannelID = 2
		require.Empty(t, ZTAPIWorkbenchGenerationEffortsV2(tc.public, native))
	}
}
