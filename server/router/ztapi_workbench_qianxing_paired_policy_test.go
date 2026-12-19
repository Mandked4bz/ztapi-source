package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestZTAPIWorkbenchQianxingPairedPolicy(t *testing.T) {
	path, baseline := os.Getenv("ZTAPI_QIANXING_PAIRED_CATALOG"), os.Getenv("ZTAPI_QIANXING_BASELINE_WB_PINS")
	if path == "" || baseline == "" {
		t.Skip("paired catalog and sanitized existing production pins are required")
	}
	route := m2MediaRoute{"zt-gpt-6.3-astra", "gpt-6.3-astra", "gpt-6.3-astra", model.ZTAPIProviderOpenAI,
		"responses", "responses", "https://fast.qianxing.pro", "/v1/responses", 0, 12288}
	f := newM2MediaFixture(t, route, path)
	body, err := os.ReadFile(baseline)
	require.NoError(t, err)
	var conf workbenchPilotConfig
	require.NoError(t, json.Unmarshal(body, &conf))
	require.Len(t, conf.Models, 33)
	var obsoletePins []string
	for i, pin := range conf.Models {
		pub, err := model.GetZTAPIRuntimePublication(pin.Model)
		require.NoError(t, err, pin.Model)
		if !slices.Contains(pub.AllowedChannelIDs, pin.ChannelID) {
			obsoletePins = append(obsoletePins, pin.Model)
		}
		conf.Models[i].CredentialSHA256 = common.HashZTAPIKey(m2MediaCredential(pin.ChannelID))
	}
	t.Logf("Baseline execution pins excluded by the new frozen snapshot: %d (%v)", len(obsoletePins), obsoletePins)
	baselineEngine := gin.New()
	require.NoError(t, mountWorkbenchPilotConfig(baselineEngine, conf))
	f.engine = baselineEngine
	preSwitch := f.accountRequest(http.MethodGet, "/api/workbench/models", "")
	require.Equal(t, http.StatusOK, preSwitch.Code)
	var oldPolicyResponse struct{ Data []string }
	require.NoError(t, json.Unmarshal(preSwitch.Body.Bytes(), &oldPolicyResponse))
	for _, name := range obsoletePins {
		require.NotContains(t, oldPolicyResponse.Data, name)
	}
	t.Logf("Old pins on committed catalog: %d/%d text routes admitted", len(oldPolicyResponse.Data), len(conf.Models))
	conf.Models = append(conf.Models, WorkbenchAcceptanceModel{Model: route.public,
		Execution: &model.ZTAPIWorkbenchExecution{Role: "project"}})
	var migrated int
	for i, pin := range conf.Models {
		pub, err := model.GetZTAPIRuntimePublication(pin.Model)
		require.NoError(t, err, pin.Model)
		require.Len(t, pub.AllowedChannelIDs, 1)
		pin.Version, pin.SnapshotID, pin.ChannelID = pub.Version, pub.SnapshotID, pub.AllowedChannelIDs[0]
		e := pin.Execution
		require.NotNil(t, e)
		e.PriceSourceID, e.PriceSourceVersion = pub.PriceSourceID, pub.PriceSourceVersion
		pin.CredentialSHA256 = common.HashZTAPIKey(m2MediaCredential(pin.ChannelID))
		if pub.QianxingCostSourceID > 0 {
			migrated++
			pin.UpstreamOrigin = route.origin
			e.SourceModel, e.UpstreamModel = pub.SourceModel, pub.SourceModel
			e.ReceiptSHA256 = common.HashZTAPIKey("paired-catalog-fixture:" + pub.SourceModel)
			e.ImageReceiptSHA256 = model.QianxingWorkbenchImageReceipt(pub.SourceModel)
			e.ImageInputs = model.ZTAPIWorkbenchInlineImageInputs
			e.ClientProtocol, e.UpstreamProtocol, e.MaxInputTokensPerImage = "responses", "responses", 12288
			if pub.ProviderFamily == model.ZTAPIProviderAnthropic {
				e.ClientProtocol, e.UpstreamProtocol, e.MaxInputTokensPerImage = "messages", "messages", 6656
			}
		}
		if pub.SourceModel == "claude-haiku-5-5" {
			pin.UpstreamOrigin = model.ZTAPIWorkbenchXcloudOrigin
			e.ClientProtocol, e.UpstreamProtocol, e.UpstreamModel = "messages", "messages", pub.SourceModel
		}
		conf.Models[i] = pin
	}
	require.Equal(t, 16, migrated)
	engine := gin.New()
	require.NoError(t, mountWorkbenchPilotConfig(engine, conf))
	f.engine = engine
	account := f.accountRequest(http.MethodGet, "/api/workbench/models", "")
	require.Equal(t, http.StatusOK, account.Code)
	var catalog struct {
		Data    []string
		Catalog []struct {
			ModelName string `json:"model_name"`
			Workbench struct {
				ImageInputs string `json:"image_inputs"`
			}
		}
	}
	require.NoError(t, json.Unmarshal(account.Body.Bytes(), &catalog))
	var want, vision []string
	for _, pin := range conf.Models {
		want = append(want, pin.Model)
	}
	for _, row := range catalog.Catalog {
		if row.Workbench.ImageInputs == model.ZTAPIWorkbenchInlineImageInputs {
			vision = append(vision, row.ModelName)
		}
	}
	require.ElementsMatch(t, want, catalog.Data)
	var expectedVision []string
	for _, pin := range conf.Models {
		if common.ZTAPIRC70SupportsVision(pin.Model, pin.Execution.SourceModel) {
			expectedVision = append(expectedVision, pin.Model)
		}
	}
	require.Len(t, expectedVision, 20)
	require.ElementsMatch(t, expectedVision, vision)
	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/.well-known/ztapi-workbench", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Less(t, rec.Body.Len(), 4096)
	var manifest struct {
		V1 struct {
			Responses map[string][]string
			Messages  map[string][]string
		} `json:"generation_controls"`
		V2 struct {
			Responses map[string][]string
			Messages  map[string][]string
		} `json:"generation_controls_v2"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &manifest))
	require.Empty(t, manifest.V1.Messages)
	require.Equal(t, 17, len(manifest.V2.Responses)+len(manifest.V2.Messages))
	for _, pin := range conf.Models {
		pub, err := model.GetZTAPIRuntimePublication(pin.Model)
		require.NoError(t, err)
		if pub.QianxingCostSourceID > 0 && pub.ProviderFamily == model.ZTAPIProviderOpenAI {
			require.Equal(t, []string{"reasoning"}, manifest.V1.Responses[pin.Model])
			require.Equal(t, []string{"low", "medium", "high", "xhigh", "max"}, manifest.V2.Responses[pin.Model])
		}
	}
	require.Positive(t, f.userID)
}
