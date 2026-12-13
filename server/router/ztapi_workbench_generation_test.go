package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestWorkbenchV1ManifestGenerationControls(t *testing.T) {
	gpt := "zt-gpt-6.1-sol"
	claude := "zt-claude-sonnet-5.5"
	p := workbenchAcceptancePolicy{jointExecution: true, allActiveUsers: true, models: map[string]WorkbenchAcceptanceModel{
		gpt: {Model: gpt, ChannelID: 2, UpstreamOrigin: model.ZTAPIWorkbenchOpusBetaOrigin,
			Execution: &model.ZTAPIWorkbenchExecution{Role: "project", ClientProtocol: "responses",
				UpstreamProtocol: "responses", SourceModel: "gpt-6.1-sol", UpstreamModel: "gpt-6.1-sol-hc",
				ImageInputs: model.ZTAPIWorkbenchInlineImageInputs, MaxInputTokensPerImage: 4784}},
		claude: {Model: claude, ChannelID: 4, UpstreamOrigin: model.ZTAPIWorkbenchXcloudOrigin,
			Execution: &model.ZTAPIWorkbenchExecution{Role: "project", ClientProtocol: "messages",
				UpstreamProtocol: "messages", SourceModel: "claude-sonnet-5-5", UpstreamModel: "claude-sonnet-5-5"}},
	}}
	for _, disabled := range []bool{false, true} {
		engine := gin.New()
		cfg := workbenchPilotConfig{JointExecution: true, DispatchEnabled: true, DrainOnly: disabled}
		mountWorkbenchFirstPartyPilot(engine, cfg, p, model.ZTAPIWorkbenchPilotPolicy{})
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/.well-known/ztapi-workbench", nil))
		require.Equal(t, http.StatusOK, rec.Code)
		require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
		require.Less(t, rec.Body.Len(), 4096)
		var raw map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &raw))
		for field, value := range map[string]string{"budget": "wire-bound-v1", "responses": "wire-bound-v1",
			"messages": "wire-bound-v1", "protocol": "ztapi-workbench-first-party-v1"} {
			require.JSONEq(t, `"`+value+`"`, string(raw[field]))
		}
		if disabled {
			require.NotContains(t, raw, "generation_controls")
			require.NotContains(t, raw, "generation_controls_v2")
		} else {
			require.JSONEq(t, `{"version":1,"responses":{"zt-gpt-6.1-sol":["reasoning"]},"messages":{}}`,
				string(raw["generation_controls"]))
			require.JSONEq(t, `{"version":2,"responses":{"zt-gpt-6.1-sol":["low","medium","high"]},"messages":{"zt-claude-sonnet-5.5":["low","medium","high","max"]}}`,
				string(raw["generation_controls_v2"]))
		}
	}
}

func TestWorkbenchGenerationV2ExtrasAreNotV1Fields(t *testing.T) {
	luna := "zt-gpt-5.6-luna"
	pins := map[string]WorkbenchAcceptanceModel{luna: {Model: luna, ChannelID: 2, UpstreamOrigin: model.ZTAPIWorkbenchOpusBetaOrigin,
		Execution: &model.ZTAPIWorkbenchExecution{Role: "project", ClientProtocol: "responses", UpstreamProtocol: "responses",
			SourceModel: "gpt-5.6-luna", UpstreamModel: "gpt-5.6-luna-hc"}}}
	require.Equal(t, []string{"reasoning"}, workbenchV1GenerationControls(pins)["responses"].(map[string][]string)[luna])
	require.Equal(t, []string{"none", "low", "medium", "high", "xhigh", "max"}, workbenchV2GenerationControls(pins)["responses"].(map[string][]string)[luna])
}

func TestWorkbenchManifestGPT62IsLimitedToVerifiedRoutesAndLevels(t *testing.T) {
	for _, source := range []string{"gpt-6.2-sol", "gpt-6.2-astra"} {
		name := "zt-" + source
		p := WorkbenchAcceptanceModel{Model: name, ChannelID: 2, UpstreamOrigin: model.ZTAPIWorkbenchOpusBetaOrigin,
			Execution: &model.ZTAPIWorkbenchExecution{Role: "project", ClientProtocol: "responses", UpstreamProtocol: "responses",
				SourceModel: source, UpstreamModel: source + "-hc"}}
		pins := map[string]WorkbenchAcceptanceModel{name: p}
		require.Equal(t, []string{"reasoning"}, workbenchV1GenerationControls(pins)["responses"].(map[string][]string)[name])
		require.Equal(t, []string{"low", "medium", "high", "xhigh", "max"}, workbenchV2GenerationControls(pins)["responses"].(map[string][]string)[name])
		require.Empty(t, workbenchV1GenerationControls(pins)["messages"])
		p.ChannelID, p.UpstreamOrigin, p.Execution.UpstreamModel = 7, model.ZTAPIWorkbenchXcloudOrigin, source
		pins[name] = p
		require.Empty(t, workbenchV1GenerationControls(pins)["responses"])
		require.Empty(t, workbenchV2GenerationControls(pins)["responses"])
	}
}

func TestWorkbenchV1ManifestSizeDropsOnlyOptionalControls(t *testing.T) {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	renderWorkbenchV1Manifest(c, gin.H{"budget": "wire-bound-v1", "generation_controls": strings.Repeat("x", 4096)})
	require.Equal(t, http.StatusOK, rec.Code)
	require.Less(t, rec.Body.Len(), 4096)
	require.JSONEq(t, `{"budget":"wire-bound-v1"}`, rec.Body.String())
}

func TestWorkbenchManifestDropsV2BeforeV1(t *testing.T) {
	for _, size := range []int{8, 4096} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		v1 := workbenchV1GenerationControls(nil)
		renderWorkbenchV1Manifest(c, gin.H{"budget": "wire-bound-v1", "generation_controls": v1,
			"generation_controls_v2": strings.Repeat("x", size)})
		require.Equal(t, http.StatusOK, rec.Code)
		require.Less(t, rec.Body.Len(), 4096)
		var raw map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &raw))
		require.JSONEq(t, `{"version":1,"responses":{},"messages":{}}`, string(raw["generation_controls"]))
		require.Equal(t, size < 4096, len(raw["generation_controls_v2"]) > 0)
	}
}
