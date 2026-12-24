package model

import (
	"context"
	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestZTAPIWorkbenchQianxingPinnedEvidence(t *testing.T) {
	require.Len(t, qianxingWorkbenchReceipts, 18)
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
func TestZTAPIClaude56WorkbenchPins(t *testing.T) {
	for source, receipt := range qianxingWorkbenchReceipts {
		if source != "claude-opus-5-6" && source != "claude-sonnet-5-6" {
			continue
		}
		e := ZTAPIWorkbenchExecution{Role: "project", ClientProtocol: "messages", UpstreamProtocol: "messages", SourceModel: source, UpstreamModel: source,
			PinnedChannelID: 14, PinnedUpstreamOrigin: ztapiWorkbenchQianxingOrigin, ImageInputs: ZTAPIWorkbenchInlineImageInputs, MaxInputTokensPerImage: 6656,
			ReceiptSHA256: strings.Repeat("a", 64), ImageReceiptSHA256: QianxingWorkbenchImageReceipt(source)}
		require.True(t, ApprovedWorkbenchVisionReceipt(receipt.public, 14, 1, 2, e))
		require.Empty(t, ZTAPIWorkbenchGenerationEfforts(receipt.public, e))
		require.Equal(t, []string{"low", "medium", "high", "max"}, ZTAPIWorkbenchGenerationEffortsV2(receipt.public, e))
		e.PinnedChannelID = 13
		require.Empty(t, ZTAPIWorkbenchGenerationEffortsV2(receipt.public, e))
		require.False(t, ApprovedWorkbenchVisionReceipt(receipt.public, 13, 1, 2, e))
	}
}

func TestZTAPIClaude56SharedCatalog(t *testing.T) {
	path := os.Getenv("ZTAPI_CLAUDE56_CATALOG_OUTPUT")
	if path == "" {
		t.Skip("set ZTAPI_CLAUDE56_CATALOG_OUTPUT to a sanitized launch fixture")
	}
	t.Setenv("ZTAPI_UPSTREAM_MASTER_KEY", "synthetic-cross-workspace-catalog-key")
	db, err := gorm.Open(sqlite.Open("file:"+path+"?mode=ro"), &gorm.Config{})
	require.NoError(t, err)
	previous := DB
	DB = db
	conn, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { DB = previous; _ = conn.Close() })
	var events []ZTAPIAuditEvent
	require.NoError(t, db.Where("action=?", qianxingWorkbenchLaunchAction).Find(&events).Error)
	require.Len(t, events, 17)
	var proof struct {
		Digest string `json:"credential_evidence_sha256"`
	}
	require.NoError(t, common.UnmarshalJsonStr(events[0].Payload, &proof))
	pairs, err := LoadZTAPIWorkbenchQianxingPairs(context.Background(), proof.Digest)
	require.NoError(t, err)
	require.Len(t, pairs, 19)
	pubs, err := loadZTAPIQuotedPublications(db)
	require.NoError(t, err)
	require.Equal(t, 39, len(pubs))
	for _, p := range pubs {
		if p.PublicName == "zt-claude-opus-5.6" || p.PublicName == "zt-claude-sonnet-5.6" {
			pair := pairs[p.PublicName]
			require.Equal(t, p.SnapshotID, pair.After.ID)
			require.True(t, pair.AllowsFrozen(context.Background(), p.SnapshotID))
		}
	}
}
