package router

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// Reuse the verified launch pair boundary, not a production evidence file.
// All channel, active publication, price and hold lookups use the test DB.
func w91Fixture(t *testing.T, name string) (m2MediaFixture, workbenchAcceptancePolicy, model.ZTAPIModelPublicationSnapshot) {
	t.Helper()
	id := int64(1769)
	if name == "zt-claude-sonnet-5.6" {
		id++
	}
	f := newWorkbenchClaude56SnapshotFixture(t, name, strings.ReplaceAll(name[3:], ".", "-"), id)
	var row model.ZTAPIModelPublicationSnapshot
	require.NoError(t, f.db.First(&row, id).Error)
	p := workbenchAcceptancePolicy{jointExecution: true, allActiveUsers: true, generationControls: true,
		qianxing:      &workbenchQianxingTransition{EvidenceSHA256: common.HashZTAPIKey("fixture-launch"), ClaudeSHA256: common.HashZTAPIKey(m2MediaCredential(14)), CodexSHA256: common.HashZTAPIKey("fixture-other")},
		promptCacheQA: &workbenchPromptCacheQA{UserID: f.userID, Models: []string{name}}}
	engine := gin.New()
	engine.Use(middleware.RequestId(), middleware.I18n(), func(c *gin.Context) {
		c.Set("ztapi_workbench_qianxing_pairs", workbenchQianxingPairsRead{pairs: map[string]model.ZTAPIWorkbenchQianxingPair{name: {After: row}}})
	})
	mountWorkbenchFirstPartyPilot(engine, workbenchPilotConfig{WorkbenchAcceptanceConfig: WorkbenchAcceptanceConfig{TaskLimitQuota: f.limit}, DispatchEnabled: true, JointExecution: true, AllActiveUsers: true, OpusBeta: true}, p, model.ZTAPIWorkbenchPilotPolicy{})
	f.engine = engine
	return f, p, row
}

func TestW91Catalog(t *testing.T) {
	for _, name := range []string{"zt-claude-opus-5.6", "zt-claude-sonnet-5.6"} {
		t.Run(name, func(t *testing.T) {
			f, p, row := w91Fixture(t, name)
			rec := f.accountRequest(http.MethodGet, "/api/workbench/models", "")
			require.Equal(t, 200, rec.Code)
			t.Logf("W91CAT=%s", rec.Body.String())
			require.Contains(t, rec.Body.String(), workbenchCacheDigests[name])
			require.Contains(t, rec.Body.String(), "system-ephemeral-bound-v1")
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("GET", "/", nil)
			c.Set("id", f.userID)
			c.Set("ztapi_workbench_qianxing_pairs", workbenchQianxingPairsRead{pairs: map[string]model.ZTAPIWorkbenchQianxingPair{name: {After: row}}})
			price := p.readUsableModelSnapshot(c, name, "default", nil)
			require.NotNil(t, price)
			live := *f.current
			auth := p.requestPin(c, name)
			require.Equal(t, workbenchCacheDigests[name], p.cacheBinding(c, f.userID, live, price))
			for i, l := range []int{28201, 28432} {
				q, err := service.ZTAPIWorkbenchQuote(price, 2*l+512, []int{2773, 2588}[i])
				require.NoError(t, err)
				expected := []int64{200000, 199999}
				if row.ID == 1770 {
					expected = []int64{100000, 100000}
				}
				require.Equal(t, expected[i], q)
				t.Logf("W91REF turn=%d bytes=%d reserve=%d", i+1, l, q)
			}
			for _, tc := range []string{"scope", "renamed", "protocol", "origin", "missing-pin", "different-source", "credential", "frozen-multi", "live-multi", "wrong-price", "successor", "stale-version", "no-cost", "wrong-user", "missing-dimension", "shifted-rule", "wrong-group"} {
				t.Run(tc, func(t *testing.T) {
					test := p
					candidate := auth
					e := *auth.pin.Execution
					candidate.pin.Execution = &e
					pc := price.Clone()
					runtime := live
					switch tc {
					case "scope":
						test.promptCacheQA = nil
					case "renamed":
						candidate.pin.Model = "other"
					case "protocol":
						e.UpstreamProtocol = "chat-completions"
					case "origin":
						candidate.pin.UpstreamOrigin = "https://example.invalid"
					case "missing-pin":
						candidate.pin.Execution = nil
					case "different-source":
						e.UpstreamModel = "other"
					case "credential":
						candidate.pin.CredentialSHA256 = p.qianxing.CodexSHA256
					case "frozen-multi":
						candidate.frozen.AllowedChannelIDs = "[14,2]"
					case "live-multi":
						runtime.AllowedChannelIDs = []int{14, 4}
					case "wrong-price":
						pc.SaleUSD["cache_read"] = "0.0000000001"
					case "successor":
						runtime.SnapshotID++
					case "stale-version":
						pc.PriceSourceVersion++
					case "no-cost":
						pc.QianxingCostSourceID = 0
					case "wrong-user":
						test.promptCacheQA = &workbenchPromptCacheQA{UserID: f.userID + 1, Models: []string{name}}
					case "missing-dimension":
						pc.BillingDimensions = pc.BillingDimensions[:4]
					case "shifted-rule":
						pc.TokenPriceRulesJSON = "[]"
					case "wrong-group":
						pc.AuthorizedGroup = "auto"
					}
					c.Set(workbenchRequestPinKey, candidate)
					require.Empty(t, test.cacheBinding(c, f.userID, runtime, pc))
				})
			}
			c.Set(workbenchRequestPinKey, auth)
			wire := fmt.Sprintf(`{"model":%q,"max_tokens":1024,"stream":true,"system":[{"type":"text","text":"fixture","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":"hello"}]}`, name)
			check := func(raw, stage string) bool {
				return service.ZTAPIWorkbenchCacheReserveAllowed(c, price, stage, []byte(raw))
			}
			require.False(t, check(wire, "main"))
			require.True(t, check(strings.Replace(wire, `,"cache_control":{"type":"ephemeral"}`, "", 1), "main"))
			p.bindPromptCacheCheck(c, f.userID, "default", name)
			require.True(t, check(wire, "main"))
			require.False(t, check(wire, "child"))
			for _, bad := range []string{
				strings.Replace(wire, `"ephemeral"`, `"ephemeral","ttl":"1h"`, 1),
				strings.Replace(wire, `"ephemeral"`, `"ephemeral","ttl":"5m"`, 1),
				strings.Replace(wire, `"type":"ephemeral"`, `"type":"other"`, 1),
				strings.Replace(wire, `"stream"`, `"cache_control":{"type":"ephemeral"},"stream"`, 1),
				strings.Replace(wire, `"hello"`, `[{"type":"text","text":"a","cache_control":{"type":"ephemeral"}}]`, 1),
				strings.Replace(wire, `"stream"`, `"tools":[{"cache_control":{"type":"ephemeral"}}],"stream"`, 1),
				strings.Replace(wire, `"cache_control"`, `"cache_control":null,"cache\u005fcontrol"`, 1),
			} {
				require.False(t, check(bad, "main"), bad)
			}
			require.NoError(t, f.db.Model(&model.Ability{}).Where("channel_id = ?", 14).Update("enabled", false).Error)
			require.False(t, check(wire, "main"))
		})
	}
}

func TestW91InvalidScope(t *testing.T) {
	for _, names := range [][]string{nil, {"*"}, {"zt-claude-opus-5.5"}, {"zt-claude-opus-5.6", "zt-claude-opus-5.6"}} {
		require.False(t, (&workbenchPromptCacheQA{UserID: 91, Models: names}).valid())
	}
	require.False(t, (&workbenchPromptCacheQA{Models: []string{"zt-claude-opus-5.6"}}).valid())
}
