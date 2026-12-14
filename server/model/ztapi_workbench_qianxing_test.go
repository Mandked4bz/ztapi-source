package model

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestZTAPIWorkbenchQianxingPinnedEvidence(t *testing.T) {
	require.Len(t, qianxingWorkbenchReceipts, 16)
	require.Empty(t, QianxingWorkbenchImageReceipt("claude-sonnet-5"))
	_, ok := ApprovedJointPlatformPin("zt-claude-sonnet-5", 42, ztapiWorkbenchQianxingOrigin, "messages", "messages", "claude-sonnet-5", "claude-sonnet-5", true)
	require.False(t, ok)
	_, ok = ApprovedJointPlatformPin("zt-claude-sonnet-5", 2, ZTAPIWorkbenchOpusBetaOrigin, "messages", "chat-completions", "claude-sonnet-5", "claude-sonnet-5-hc", true)
	require.True(t, ok)
	pin := ZTAPIWorkbenchExecution{Role: "project", ClientProtocol: "responses", UpstreamProtocol: "responses",
		SourceModel: "gpt-6.3-astra", UpstreamModel: "gpt-6.3-astra", PinnedChannelID: 42, PinnedUpstreamOrigin: ztapiWorkbenchQianxingOrigin,
		ImageInputs: ZTAPIWorkbenchInlineImageInputs, MaxInputTokensPerImage: 12288,
		ReceiptSHA256: strings.Repeat("b", 64), ImageReceiptSHA256: QianxingWorkbenchImageReceipt("gpt-6.3-astra")}
	require.Equal(t, []string{"low", "medium", "high"}, ZTAPIWorkbenchGenerationEfforts("zt-gpt-6.3-astra", pin))
	require.Equal(t, []string{"low", "medium", "high", "xhigh", "max"}, ZTAPIWorkbenchGenerationEffortsV2("zt-gpt-6.3-astra", pin))
	require.True(t, ApprovedWorkbenchVisionReceipt("zt-gpt-6.3-astra", 42, 1700, 10, pin))
	require.False(t, ApprovedWorkbenchVisionReceipt("zt-gpt-6.3-astra", 43, 1700, 10, pin))
	pin.ImageReceiptSHA256 = strings.Repeat("a", 64)
	require.False(t, ApprovedWorkbenchVisionReceipt("zt-gpt-6.3-astra", 42, 1700, 10, pin))
	pin.PinnedUpstreamOrigin = "https://fast.qianxing.pro.example.org"
	require.Empty(t, ZTAPIWorkbenchGenerationEffortsV2("zt-gpt-6.3-astra", pin))
}
