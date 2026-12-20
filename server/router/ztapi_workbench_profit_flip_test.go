package router

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestZTAPIWorkbenchProfitFlipPreservesOwnedHold(t *testing.T) {
	path, pins, evidence := os.Getenv("ZTAPI_QIANXING_PAIRED_CATALOG"), os.Getenv("ZTAPI_QIANXING_BASELINE_WB_PINS"), os.Getenv("ZTAPI_PROFIT_CATALOG_FIXTURE")
	if path == "" || pins == "" || evidence == "" {
		t.Skip("requires local sanitized paired catalog, pins and reviewed cost fixture")
	}
	route := m2MediaRoute{"zt-gpt-6.3-astra", "gpt-6.3-astra", "gpt-6.3-astra", model.ZTAPIProviderOpenAI, "responses", "responses", "https://fast.qianxing.pro", "/v1/responses", 0, 12288}
	f := newM2MediaFixture(t, route, path)
	f.resume = true
	t.Setenv("ZTAPI_WORKBENCH_MARKET_HEALTH", "true")
	t.Setenv("ZTAPI_PROFIT_PUBLICATION_HMAC", strings.Repeat("ab", 32))
	require.True(t, f.db.Migrator().HasColumn(&model.ZTAPIModelPublicationSnapshot{}, "ProfitEvidenceJSON"))
	for _, table := range []any{&model.ZTAPIFXPolicy{}, &model.ZTAPICatalogLock{}, &model.Option{}} {
		if !f.db.Migrator().HasTable(table) {
			require.NoError(t, f.db.Migrator().CreateTable(table))
		}
	}
	var conf workbenchPilotConfig
	raw, err := os.ReadFile(pins)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &conf))
	for i := range conf.Models {
		conf.Models[i].CredentialSHA256 = common.HashZTAPIKey(m2MediaCredential(conf.Models[i].ChannelID))
	}
	var audit model.ZTAPIAuditEvent
	require.NoError(t, f.db.Where("action = ? AND public_name = ?", "model.qianxing_launch_20261215", route.public).First(&audit).Error)
	var proof struct {
		Digest string `json:"credential_evidence_sha256"`
	}
	require.NoError(t, json.Unmarshal([]byte(audit.Payload), &proof))
	claude, err := model.GetZTAPIRuntimePublication("zt-claude-fable-5-1")
	require.NoError(t, err)
	conf.QianxingTransition = &workbenchQianxingTransition{EvidenceSHA256: proof.Digest, CodexSHA256: common.HashZTAPIKey(m2MediaCredential(f.current.AllowedChannelIDs[0])), ClaudeSHA256: common.HashZTAPIKey(m2MediaCredential(claude.AllowedChannelIDs[0]))}
	f.engine = gin.New()
	require.NoError(t, mountWorkbenchPilotConfig(f.engine, conf))
	var fixture struct {
		Gate model.ZTAPIReferralPriceGateInput `json:"price_gate"`
	}
	raw, err = os.ReadFile(evidence)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &fixture))
	// The paired integration fixture uses synthetic channel IDs 9/10 in place
	// of the production IDs 13/14; the reviewed rate evidence is unchanged.
	remap := strings.NewReplacer("/channel:13/", "/channel:9/", "/channel:14/", "/channel:10/")
	for i := range fixture.Gate.RequiredKeys {
		fixture.Gate.RequiredKeys[i] = remap.Replace(fixture.Gate.RequiredKeys[i])
	}
	for i := range fixture.Gate.Items {
		fixture.Gate.Items[i].Key = remap.Replace(fixture.Gate.Items[i].Key)
	}
	before, keys, err := model.ZTAPIReferralCatalogIdentity(t.Context(), f.db)
	require.NoError(t, err)
	require.Equal(t, fixture.Gate.RequiredKeys, keys)
	now := time.Now().UTC()
	fx := model.ZTAPIFXPolicy{MarketCNYPerUSDT: "6.66", UpstreamCNYPerUSD: "6.706", PlatformCNYPerUSDT: "6.63", StopLossCNY: "0.03", MarketSource: "okx_alipay", UpstreamSource: "pboc_mid", Reason: "synthetic fixture", OperatorID: 1, CreatedAt: now.Unix()}
	require.NoError(t, f.db.Create(&fx).Error)
	attestation := model.ZTAPIReferralCostAttestation{Version: 1, CatalogSHA256: before, VerifiedAt: now.Unix(), ExpiresAt: now.Add(time.Hour).Unix(), FinanceCapability: "referral-v1", PlatformFeeKnown: true, PlatformFeeEvidence: "sanitized fixture", PriceGate: fixture.Gate}
	raw, err = json.Marshal(attestation)
	require.NoError(t, err)
	file := filepath.Join(t.TempDir(), "cost.json")
	require.NoError(t, os.WriteFile(file, raw, 0600))
	t.Setenv("ZTAPI_REFERRAL_COST_ATTESTATION_FILE", file)
	old := f.current
	var newID int64
	settled := f.runWire(t, old, func() {
		rows, err := model.ApplyZTAPIProfitPricing(t.Context(), f.db, 1, fx.ID, []model.ZTAPIProfitTarget{{ModelConfigID: old.ModelConfigID, ExpectedVersion: old.Version, TargetProfitPct: "20"}}, now)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		newID = rows[0].ID
	}, true, "xhigh")
	require.Equal(t, model.ZTAPISettlementSettled, settled.Status)
	require.Greater(t, newID, old.SnapshotID)
	current, err := model.GetZTAPIWorkbenchCurrentPublication(t.Context(), route.public)
	require.NoError(t, err)
	require.Equal(t, newID, current.SnapshotID)
	account := f.accountRequest(http.MethodGet, "/api/workbench/models", "")
	require.Equal(t, http.StatusOK, account.Code)
	var catalog struct {
		Data   []string
		Market []model.ZTAPIWorkbenchMarketItem
	}
	require.NoError(t, json.Unmarshal(account.Body.Bytes(), &catalog))
	require.Len(t, catalog.Data, 34)
	require.Len(t, catalog.Market, 37)
	for _, entry := range catalog.Market {
		require.Equal(t, "available", entry.Signal, entry.ModelName)
	}
	newHold := f.runWire(t, current, nil, true, "xhigh")
	require.Equal(t, model.ZTAPISettlementSettled, newHold.Status)
	var pending int64
	require.NoError(t, f.db.Model(&model.ZTAPIRequestSettlement{}).Where("user_id = ? AND status = ?", f.userID, model.ZTAPISettlementPending).Count(&pending).Error)
	require.Zero(t, pending)
}
