package router

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestZTAPIWorkbenchQianxingAtomicFlipAndRollback(t *testing.T) {
	before, active := os.Getenv("ZTAPI_QIANXING_CATALOG_BEFORE_OUTPUT"), os.Getenv("ZTAPI_QIANXING_PAIRED_CATALOG")
	rollback, baseline := os.Getenv("ZTAPI_QIANXING_CATALOG_ROLLBACK_OUTPUT"), os.Getenv("ZTAPI_QIANXING_BASELINE_WB_PINS")
	if before == "" || active == "" || rollback == "" || baseline == "" {
		t.Skip("run with the three main migration fixtures and the original deployment pins")
	}
	qianxing := "https://fast.qianxing.pro"
	newAstra := m2MediaRoute{"zt-gpt-6.3-astra", "gpt-6.3-astra", "gpt-6.3-astra", model.ZTAPIProviderOpenAI,
		"responses", "responses", qianxing, "/v1/responses", 0, 12288}
	oldAstra := m2MediaRoute{"zt-gpt-6.2-astra", "gpt-6.2-astra", "gpt-6.2-astra-hc", model.ZTAPIProviderOpenAI,
		"responses", "responses", m2YunxinOrigin, "/v1/responses", 2, 12288}
	fable := m2MediaRoute{"zt-claude-fable-5-1", "claude-fable-5-1", "claude-fable-5-1", model.ZTAPIProviderAnthropic,
		"messages", "messages", qianxing, "/v1/messages", 0, 6656}
	f := newM2MediaFixture(t, newAstra, active)
	t.Setenv("ZTAPI_WORKBENCH_MARKET_HEALTH", "true")
	f.resume = true
	var conf workbenchPilotConfig
	raw, err := os.ReadFile(baseline)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &conf))
	for i := range conf.Models {
		pin := &conf.Models[i]
		pin.CredentialSHA256 = common.HashZTAPIKey(m2MediaCredential(pin.ChannelID))
	}
	newAstra.channel = f.current.AllowedChannelIDs[0]
	var qFable *model.ZTAPIRuntimePublication
	qFable, err = model.GetZTAPIRuntimePublication(fable.public)
	require.NoError(t, err)
	fable.channel = qFable.AllowedChannelIDs[0]
	conf.QianxingTransition = &workbenchQianxingTransition{EvidenceSHA256: strings.Repeat("a", 64),
		CodexSHA256: common.HashZTAPIKey(m2MediaCredential(newAstra.channel)), ClaudeSHA256: common.HashZTAPIKey(m2MediaCredential(fable.channel))}
	f.engine = gin.New()
	require.NoError(t, mountWorkbenchPilotConfig(f.engine, conf))
	fixtureSwitch(t, f.db, before)
	readCounts := func() (int, int, error) {
		r := f.accountRequest(http.MethodGet, "/api/workbench/models", "")
		if r.Code != http.StatusOK {
			return 0, 0, fmt.Errorf("account catalog HTTP %d", r.Code)
		}
		var payload struct {
			Data   []string
			Market []model.ZTAPIWorkbenchMarketItem
		}
		if err := json.Unmarshal(r.Body.Bytes(), &payload); err != nil {
			return 0, 0, err
		}
		for _, row := range payload.Market {
			if row.Signal != "available" {
				return 0, 0, fmt.Errorf("%s not available: %s", row.ModelName, row.Signal)
			}
		}
		return len(payload.Data), len(payload.Market), nil
	}
	assertGeneration := func(text int, hasNew bool) {
		t.Helper()
		admitted, market, err := readCounts()
		require.NoError(t, err)
		require.Equal(t, text, admitted)
		require.Equal(t, text+3, market)
		r := httptest.NewRecorder()
		f.engine.ServeHTTP(r, httptest.NewRequest(http.MethodGet, "/.well-known/ztapi-workbench", nil))
		require.Equal(t, http.StatusOK, r.Code)
		require.Less(t, r.Body.Len(), 4096)
		var manifest struct {
			V2 struct {
				Responses map[string][]string
				Messages  map[string][]string
			} `json:"generation_controls_v2"`
		}
		require.NoError(t, json.Unmarshal(r.Body.Bytes(), &manifest))
		if hasNew {
			require.Equal(t, 17, len(manifest.V2.Responses)+len(manifest.V2.Messages))
			require.Equal(t, []string{"low", "medium", "high", "xhigh", "max"}, manifest.V2.Responses[newAstra.public])
		} else {
			require.NotContains(t, manifest.V2.Responses, newAstra.public)
		}
		s, err := model.GetZTAPIRuntimePublication("zt-claude-sonnet-5")
		require.NoError(t, err)
		require.EqualValues(t, 1705, s.SnapshotID)
		require.Equal(t, []int{2}, s.AllowedChannelIDs)
	}
	setRoute := func(route m2MediaRoute) {
		t.Helper()
		f.route = route
		f.current, err = model.GetZTAPIRuntimePublication(route.public)
		require.NoError(t, err)
	}
	flipWhileReading := func(path string) {
		ready := make(chan struct{})
		result := make(chan error, 1)
		go func() {
			close(ready)
			for i := 0; i < 3; i++ {
				text, market, err := readCounts()
				if err != nil || (text != 33 && text != 34) || market != text+3 {
					result <- fmt.Errorf("mixed generation text=%d market=%d: %v", text, market, err)
					return
				}
			}
			result <- nil
		}()
		<-ready
		fixtureSwitch(t, f.db, path)
		require.NoError(t, <-result)
	}
	assertGeneration(33, false)
	setRoute(oldAstra)
	beforeHold := f.runWire(t, f.current, func() { flipWhileReading(active) }, false)
	require.Equal(t, model.ZTAPISettlementSettled, beforeHold.Status)
	assertGeneration(34, true)
	setRoute(newAstra)
	newHold := f.runWire(t, f.current, nil, true, "xhigh")
	require.Equal(t, model.ZTAPISettlementSettled, newHold.Status)
	setRoute(fable)
	fableHold := f.runWire(t, f.current, nil, true)
	require.Equal(t, model.ZTAPISettlementSettled, fableHold.Status)
	// Rollback removes 6.3 Astra from the live directory, but not its owned hold.
	setRoute(newAstra)
	newBeforeRollback := f.runWire(t, f.current, func() { flipWhileReading(rollback) }, true, "xhigh")
	require.Equal(t, model.ZTAPISettlementSettled, newBeforeRollback.Status)
	assertGeneration(33, false)
	setRoute(oldAstra)
	oldAfterRollback := f.runWire(t, f.current, nil, false)
	require.Equal(t, model.ZTAPISettlementSettled, oldAfterRollback.Status)
	var pending int64
	require.NoError(t, f.db.Model(&model.ZTAPIRequestSettlement{}).Where("status = ?", model.ZTAPISettlementPending).Count(&pending).Error)
	require.Zero(t, pending)
}

// Load only the pointer and audit changes emitted by the main-server migration.
// Both snapshot rows and the synthetic channel keys remain in this SQLite DB.
func fixtureSwitch(t *testing.T, db *gorm.DB, state string) {
	t.Helper()
	require.NoError(t, db.Exec("ATTACH DATABASE ? AS flip", state).Error)
	defer func() { require.NoError(t, db.Exec("DETACH DATABASE flip").Error) }()
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		for _, query := range []string{
			`UPDATE main.ztapi_model_configs SET published = 0, publication_snapshot_id = 0 WHERE id NOT IN (SELECT id FROM flip.ztapi_model_configs)`,
			`UPDATE main.ztapi_model_configs AS c SET version = f.version, published = f.published, publication_snapshot_id = f.publication_snapshot_id FROM flip.ztapi_model_configs AS f WHERE c.id = f.id`,
			`DELETE FROM main.ztapi_audit_events`,
			`INSERT INTO main.ztapi_audit_events (id, model_config_id, public_name, version, action, operator_id, created_at, payload) SELECT id, model_config_id, public_name, version, action, operator_id, created_at, payload FROM flip.ztapi_audit_events`,
		} {
			if err := tx.Exec(query).Error; err != nil {
				return err
			}
		}
		return nil
	}))
	model.InvalidateZTAPIAliasCache()
}
