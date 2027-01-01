package router

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

const (
	m2YunxinOrigin     = "https://ai.yunxinapi.com/hub"
	m2XcloudOrigin     = "https://www.xcloudtoken.com"
	m2TaskLimit        = 500_000
	m2OutputLimit      = 1024
	m2OpusImageReceipt = "09d41b9982a8f0d89cca5cffea34a3aa74f2d3a91dcbcb3c7e5de3ad60d39fb3"
)

type m2MediaRoute struct {
	public, source, upstream, provider string
	client, protocol, origin, path     string
	channel, imageBound                int
}

var m2OpusRoute = m2MediaRoute{"zt-claude-opus-5.5", "claude-opus-5-5", "claude-opus-5-5-hc", model.ZTAPIProviderAnthropic,
	"messages", "chat-completions", m2YunxinOrigin, "/v1/chat/completions", 2, 6656}
var m2SolAnchor = m2MediaRoute{"zt-gpt-6.1-sol", "gpt-6.1-sol", "gpt-6.1-sol-hc", model.ZTAPIProviderOpenAI,
	"responses", "responses", m2YunxinOrigin, "/v1/responses", 2, 4784}

func TestZTAPIWorkbenchQianxingSimulatedLedger(t *testing.T) {
	for _, route := range []m2MediaRoute{
		{"zt-gpt-6-sol", "gpt-6-sol", "gpt-6-sol", model.ZTAPIProviderOpenAI,
			"responses", "responses", "https://fast.qianxing.pro", "/v1/responses", 42, 12288},
		{"zt-claude-opus-5.5", "claude-opus-5-5", "claude-opus-5-5", model.ZTAPIProviderAnthropic,
			"messages", "messages", "https://fast.qianxing.pro", "/v1/messages", 14, 6656},
	} {
		t.Run(route.protocol, func(t *testing.T) {
			f := newM2MediaFixture(t, route)
			settled := f.runWire(t, f.current, nil, true)
			require.Equal(t, model.ZTAPISettlementSettled, settled.Status)
			var pending int64
			require.NoError(t, f.db.Model(&model.ZTAPIRequestSettlement{}).
				Where("user_id = ? AND status = ?", f.userID, model.ZTAPISettlementPending).Count(&pending).Error)
			require.Zero(t, pending)
		})
	}
}

func TestZTAPIWorkbenchMeteredTruncationResumesWithoutSecondDebit(t *testing.T) {
	f := newM2MediaFixture(t, m2MediaRoute{"zt-gpt-6-sol", "gpt-6-sol", "gpt-6-sol", model.ZTAPIProviderOpenAI,
		"responses", "responses", "https://fast.qianxing.pro", "/v1/responses", 42, 12288})
	f.truncatedResponses = true
	settled := f.runWire(t, f.current, nil, true)
	require.Equal(t, model.ZTAPISettlementSettled, settled.Status)
}

func TestZTAPIWorkbenchQianxingCodex135FrameReplay(t *testing.T) {
	fixture, err := os.ReadFile("../testdata/qianxing_codex_responses_22373.sse")
	require.NoError(t, err)
	for _, tc := range []struct {
		name   string
		header bool
	}{{"statement-header", true}, {"native-sse-receipt", false}} {
		t.Run(tc.name, func(t *testing.T) {
			f := newM2MediaFixture(t, m2MediaRoute{"zt-gpt-6-sol", "gpt-6-sol", "gpt-6-sol", model.ZTAPIProviderOpenAI,
				"responses", "responses", "https://fast.qianxing.pro", "/v1/responses", 13, 12288})
			f.codexSSE = string(fixture)
			f.codexHeader = tc.header
			row := f.runWire(t, f.current, nil, true)
			require.Equal(t, model.ZTAPISettlementSettled, row.Status)
		})
	}
}

func TestZTAPIWorkbenchQianxingPairedCatalogLedger(t *testing.T) {
	path := os.Getenv("ZTAPI_QIANXING_PAIRED_CATALOG")
	if path == "" {
		t.Skip("set ZTAPI_QIANXING_PAIRED_CATALOG to the main-server integration test output")
	}
	for _, route := range []m2MediaRoute{
		{"zt-gpt-6.3-astra", "gpt-6.3-astra", "gpt-6.3-astra", model.ZTAPIProviderOpenAI,
			"responses", "responses", "https://fast.qianxing.pro", "/v1/responses", 0, 12288},
		{"zt-claude-fable-5-1", "claude-fable-5-1", "claude-fable-5-1", model.ZTAPIProviderAnthropic,
			"messages", "messages", "https://fast.qianxing.pro", "/v1/messages", 0, 6656},
		{"zt-claude-haiku-5.5", "claude-haiku-5-5", "claude-haiku-5-5", model.ZTAPIProviderAnthropic,
			"messages", "messages", m2XcloudOrigin, "/v1/messages", 0, 0},
	} {
		t.Run(route.public, func(t *testing.T) {
			f := newM2MediaFixture(t, route, path)
			market, err := model.ZTAPIWorkbenchMarket(context.Background())
			require.NoError(t, err)
			require.Len(t, market, 37)
			for _, entry := range market {
				require.Equal(t, "available", entry.Signal, entry.ModelName)
			}
			sonnet, err := model.GetZTAPIRuntimePublication("zt-claude-sonnet-5")
			require.NoError(t, err)
			require.EqualValues(t, 1705, sonnet.SnapshotID)
			require.Equal(t, []int{2}, sonnet.AllowedChannelIDs)
			pub, err := model.GetZTAPIWorkbenchCurrentPublication(context.Background(), route.public)
			require.NoError(t, err)
			channel, err := model.ZTAPIWorkbenchCurrentDirectChannel(context.Background(), pub, "default", pub.AllowedChannelIDs[0])
			require.NoError(t, err)
			require.True(t, workbenchCredentialMatches(channel.Key, common.HashZTAPIKey(m2MediaCredential(channel.Id))))
			f.checkCatalog(t)
			if route.protocol == "responses" {
				row := f.runWire(t, f.current, nil, true, "xhigh")
				require.Equal(t, model.ZTAPISettlementSettled, row.Status)
				return
			}
			row := f.runWire(t, f.current, nil, route.imageBound > 0)
			require.Equal(t, model.ZTAPISettlementSettled, row.Status)
		})
	}
}

func TestZTAPIWorkbenchM2MediaE2E(t *testing.T) {
	for _, tc := range []struct {
		name string
		m2MediaRoute
	}{
		{"sonnet-native", m2MediaRoute{"zt-claude-sonnet-5.5", "claude-sonnet-5-5", "claude-sonnet-5-5", model.ZTAPIProviderAnthropic,
			"messages", "messages", m2XcloudOrigin, "/v1/messages", 4, 6656}},
		{"sonnet-bridge", m2MediaRoute{"zt-claude-sonnet-5.5", "claude-sonnet-5-5", "claude-sonnet-5-5-hc", model.ZTAPIProviderAnthropic,
			"messages", "chat-completions", m2YunxinOrigin, "/v1/chat/completions", 2, 6656}},
		{"kimi-bridge", m2MediaRoute{"zt-kimi-k2.5", "kimi-k2.5", "kimi-k2.5", model.ZTAPIProviderMoonshot,
			"responses", "chat-completions", m2YunxinOrigin, "/v1/chat/completions", 2, 8192}},
		{"gpt-astra", m2MediaRoute{"zt-gpt-6-astra", "gpt-6-astra", "gpt-6-astra-hc", model.ZTAPIProviderOpenAI,
			"responses", "responses", m2YunxinOrigin, "/v1/responses", 2, 12288}},
		{"gpt-sol", m2MediaRoute{"zt-gpt-6-sol", "gpt-6-sol", "gpt-6-sol-hc", model.ZTAPIProviderOpenAI,
			"responses", "responses", m2YunxinOrigin, "/v1/responses", 2, 12288}},
		{"gemini-bridge", m2MediaRoute{"zt-gemini-3.5-flash", "gemini-3.5-flash", "gemini-3.5-flash", model.ZTAPIProviderGoogle,
			"responses", "chat-completions", m2YunxinOrigin, "/v1/chat/completions", 2, 12288}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newM2MediaFixture(t, tc.m2MediaRoute)
			f.checkCatalog(t)
			f.run(t, f.current, nil)
		})
	}
}

func TestZTAPIWorkbenchM2ReencodedHistoryE2E(t *testing.T) {
	for _, route := range []m2MediaRoute{
		{"zt-claude-sonnet-5.5", "claude-sonnet-5-5", "claude-sonnet-5-5", model.ZTAPIProviderAnthropic,
			"messages", "messages", m2XcloudOrigin, "/v1/messages", 4, 6656},
		{"zt-gpt-6-sol", "gpt-6-sol", "gpt-6-sol-hc", model.ZTAPIProviderOpenAI,
			"responses", "responses", m2YunxinOrigin, "/v1/responses", 2, 12288},
		{"zt-claude-sonnet-5.5", "claude-sonnet-5-5", "claude-sonnet-5-5-hc", model.ZTAPIProviderAnthropic,
			"messages", "chat-completions", m2YunxinOrigin, "/v1/chat/completions", 2, 6656},
	} {
		t.Run(route.protocol, func(t *testing.T) {
			f := newM2MediaFixture(t, route)
			f.runWire(t, f.current, nil, true)
		})
	}
}

func TestZTAPIWorkbenchGenerationMediaE2E(t *testing.T) {
	kimi := m2MediaRoute{"zt-kimi-k2.5", "kimi-k2.5", "kimi-k2.5", model.ZTAPIProviderMoonshot,
		"responses", "chat-completions", m2YunxinOrigin, "/v1/chat/completions", 2, 8192}
	for _, route := range []m2MediaRoute{m2SolAnchor, kimi} {
		t.Run(route.public, func(t *testing.T) {
			f := newM2MediaFixture(t, route)
			if route == m2SolAnchor {
				useWorkbenchRedisFixture(t)
			}
			f.checkCatalog(t)
			f.run(t, f.current, nil, "medium")
		})
	}
}

func TestZTAPIWorkbenchM2PromotedSnapshotE2E(t *testing.T) {
	f := newM2MediaFixture(t, m2OpusRoute)
	f.checkCatalog(t)
	var promoted *model.ZTAPIRuntimePublication
	old := f.run(t, f.current, func() {
		// Publish after the old hold is funded, without remounting or editing pins.
		promoted = publishM2MediaTariff(t, f.db, m2OpusRoute, f.current.ModelConfigID, 1665, 1920, 14, 3)
		f.checkCatalog(t)
	})
	settled := f.run(t, promoted, nil)
	require.NotEqual(t, old.PriceSnapshotJSON, settled.PriceSnapshotJSON)
	var oldBasis, newBasis model.ZTAPIModelPriceSource
	require.NoError(t, f.db.First(&oldBasis, f.current.PriceSourceID).Error)
	require.NoError(t, f.db.First(&newBasis, promoted.PriceSourceID).Error)
	require.NotEqual(t, oldBasis.InputPerMillion, newBasis.InputPerMillion)
	// The supplier admission tariff keeps retail fixed when supplier FX changes.
	require.Equal(t, old.InitialReservedQuota, settled.InitialReservedQuota)
	require.Equal(t, old.ChargedQuota, settled.ChargedQuota)
	t.Logf("Opus promotion: reserved quota %d -> %d; charged quota %d -> %d",
		old.InitialReservedQuota, settled.InitialReservedQuota, old.ChargedQuota, settled.ChargedQuota)
	var previous model.ZTAPIRequestSettlement
	require.NoError(t, f.db.First(&previous, old.ID).Error)
	require.Equal(t, old.PriceSnapshotJSON, previous.PriceSnapshotJSON)
	require.Equal(t, old.ChargedQuota, previous.ChargedQuota)
}

func TestZTAPIWorkbenchM2RetailRepriceE2E(t *testing.T) {
	route := m2MediaRoute{"zt-kimi-k2.5", "kimi-k2.5", "kimi-k2.5", model.ZTAPIProviderMoonshot,
		"responses", "chat-completions", m2YunxinOrigin, "/v1/chat/completions", 2, 8192}
	f := newM2MediaFixture(t, route)
	f.checkCatalog(t)
	var promoted *model.ZTAPIRuntimePublication
	old := f.run(t, f.current, func() {
		promoted = publishM2MediaTariff(t, f.db, route, f.current.ModelConfigID, 0, 0,
			f.current.Version+1, f.current.PriceSourceVersion+1)
		f.checkCatalog(t)
	})
	current := f.run(t, promoted, nil)
	require.Greater(t, current.InitialReservedQuota, old.InitialReservedQuota)
	require.Greater(t, current.ChargedQuota, old.ChargedQuota)
	t.Logf("Kimi retail reprice: reserved quota %d -> %d; charged quota %d -> %d",
		old.InitialReservedQuota, current.InitialReservedQuota, old.ChargedQuota, current.ChargedQuota)
}

type m2MediaFixture struct {
	db                 *gorm.DB
	engine             *gin.Engine
	route              m2MediaRoute
	routes             []m2MediaRoute
	userID             int
	access             string
	current            *model.ZTAPIRuntimePublication
	limit              int64
	resume             bool
	truncatedResponses bool
	codexSSE           string
	codexHeader        bool
}

func newM2MediaFixture(t *testing.T, target m2MediaRoute, pairedCatalog ...string) m2MediaFixture {
	t.Helper()
	return newM2MediaFixtureWithDB(t, target, setupZTAPIAuthRouterTestDB, pairedCatalog...)
}

func newM2MediaFixtureWithDB(t *testing.T, target m2MediaRoute, setup func(*testing.T) *gorm.DB, pairedCatalog ...string) m2MediaFixture {
	return newM2MediaFixtureWithMarket(t, target, setup, false, pairedCatalog...)
}

func newM2MediaFixtureWithMarket(t *testing.T, target m2MediaRoute, setup func(*testing.T) *gorm.DB, market bool, pairedCatalog ...string) m2MediaFixture {
	return newSeededM2Fixture(t, target, setup, market, nil, pairedCatalog...)
}

func newSeededM2Fixture(t *testing.T, target m2MediaRoute, setup func(*testing.T) *gorm.DB, market bool, seed func(*gorm.DB, string) error, pairedCatalog ...string) m2MediaFixture {
	t.Helper()
	t.Setenv("ZTAPI_HEALTH_ENABLED", "false")
	t.Setenv("ZTAPI_WORKBENCH_MARKET_HEALTH", fmt.Sprint(market))
	if market {
		t.Setenv("ZTAPI_UPSTREAM_MASTER_KEY", strings.Repeat("fixture-only-", 3))
	}
	t.Setenv("ZTAPI_WORKBENCH_DISABLE_STREAM_RESUME", "true")
	if len(pairedCatalog) == 1 {
		t.Setenv("ZTAPI_UPSTREAM_MASTER_KEY", "synthetic-cross-workspace-catalog-key")
	}
	if target.origin == "https://fast.qianxing.pro" || os.Getenv("ZTAPI_WORKBENCH_SINGLE_UPLOAD") == "true" {
		if target.origin == "https://fast.qianxing.pro" && len(pairedCatalog) == 0 {
			t.Setenv("ZTAPI_UPSTREAM_MASTER_KEY", strings.Repeat("fixture-only-", 3))
		}
		t.Setenv("ZTAPI_WORKBENCH_DISABLE_STREAM_RESUME", "false")
		oldCrypto := common.CryptoSecret
		common.CryptoSecret = "local-qianxing-resume-fixture-only"
		t.Cleanup(func() { common.CryptoSecret = oldCrypto })
		t.Cleanup(service.SetWorkbenchStreamStoreForTest(service.NewMemoryWorkbenchStreamStore()))
	}
	translate := common.TranslateMessage
	require.NoError(t, i18n.Init())
	t.Cleanup(func() { common.TranslateMessage = translate })
	initializeRouterRelayTestColumnNames(t)
	db := setup(t)
	oldRate, oldBatch, oldQuota := setting.ModelRequestRateLimitEnabled, common.BatchUpdateEnabled, common.QuotaPerUnit
	oldGlobal, oldCritical := common.GlobalApiRateLimitEnable, common.CriticalRateLimitEnable
	setting.ModelRequestRateLimitEnabled, common.BatchUpdateEnabled, common.QuotaPerUnit = false, false, 500_000
	common.GlobalApiRateLimitEnable, common.CriticalRateLimitEnable = false, false
	t.Cleanup(func() {
		setting.ModelRequestRateLimitEnabled, common.BatchUpdateEnabled, common.QuotaPerUnit = oldRate, oldBatch, oldQuota
		common.GlobalApiRateLimitEnable, common.CriticalRateLimitEnable = oldGlobal, oldCritical
		model.InvalidateZTAPIAliasCache()
	})
	ratio_setting.InitRatioSettings()
	service.InitTokenEncoders()
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.BalanceLedger{}, &model.BillingRefundPending{},
		&model.ZTAPIRequestSettlement{}, &model.ZTAPIRequestAttempt{}, &model.ZTAPISettlementFinalizationIntent{},
		&model.ZTAPIWorkbenchTask{}, &model.ZTAPIModelConfig{}, &model.ZTAPIModelPriceSource{},
		&model.ZTAPIModelPublicationSnapshot{}, &model.ZTAPIAuditEvent{}, &model.ZTAPIHealthState{}, &model.ZTAPIHealthEvent{}))
	if os.Getenv("ZTAPI_WORKBENCH_SINGLE_UPLOAD") == "true" {
		require.NoError(t, db.AutoMigrate(&model.ZTAPIWorkbenchFusedAttempt{}, &model.ZTAPIWorkbenchRecoveryOwner{}))
	}
	require.NoError(t, model.MigrateZTAPISupplierRefund(db))
	require.NoError(t, model.MigrateZTAPIAttemptBilling(db))
	require.NoError(t, model.MigrateZTAPISettlementLogOutbox(db))
	require.NoError(t, model.MigrateLogDBZTAPISettlementLogs(db))
	require.NoError(t, model.MigrateZTAPIFinanceAlerts(db))
	if len(pairedCatalog) == 1 {
		importM2PairedCatalog(t, db, pairedCatalog[0])
		pub, err := model.GetZTAPIRuntimePublication(target.public)
		require.NoError(t, err)
		require.Len(t, pub.AllowedChannelIDs, 1)
		target.channel = pub.AllowedChannelIDs[0]
		require.NoError(t, model.MigrateZTAPIXcloudSampleMargin(db))
		// Seed collector state for both catalog generations, including routes
		// other than this test's dispatch target and the rollback generation.
		for ch, sources := range map[int][]string{
			4: {"claude-haiku-5-5", "claude-sonnet-5-5", "claude-fable-5-2"},
			7: {"gpt-6.1-terra", "gpt-6.2-astra", "gpt-6.2-sol"},
		} {
			for _, source := range sources {
				require.NoError(t, model.ObserveXcloudSamplePoll(db, source, ch,
					common.HashZTAPIKey(m2MediaCredential(ch)), time.Now()))
			}
		}
	}

	if service.GetHttpClient() == nil {
		service.InitHttpClient()
	}
	client := service.GetHttpClient()
	oldTransport := client.Transport
	t.Cleanup(func() { client.Transport = oldTransport })
	client.Transport = rc39TestTransport(func(req *http.Request) (*http.Response, error) {
		t.Errorf("unexpected HTTP request outside the dispatch step: %s", req.URL)
		return nil, fmt.Errorf("unexpected offline fixture request")
	})

	limit := int64(m2TaskLimit)
	if len(pairedCatalog) == 1 {
		limit = 2_147_483_647 // Read back from the current production policy.
	}
	user := model.User{Username: "m2-media", AffCode: "m2-media", Status: common.UserStatusEnabled,
		Role: common.RoleCommonUser, Group: "default", Quota: int(min(2*limit, model.MaxBalanceLedgerQuota))}
	require.NoError(t, db.Create(&user).Error)
	access, err := service.IssueZTAPIAccessToken(user.Id, time.Now())
	require.NoError(t, err)
	f := m2MediaFixture{db: db, route: target, routes: []m2MediaRoute{m2OpusRoute, m2SolAnchor}, userID: user.Id, access: access, limit: limit}
	if target.public == m2OpusRoute.public && target != m2OpusRoute {
		f.routes[0] = target
	} else if target != m2OpusRoute {
		f.routes[0].imageBound = 0 // Only the promotion test needs the Opus image route.
		if target != m2SolAnchor {
			f.routes = append(f.routes, target)
		}
	}
	if len(pairedCatalog) == 1 {
		const origin = "https://fast.qianxing.pro"
		f.routes = []m2MediaRoute{
			{"zt-claude-opus-5.5", "claude-opus-5-5", "claude-opus-5-5", model.ZTAPIProviderAnthropic, "messages", "messages", origin, "/v1/messages", 0, 6656},
			{"zt-gpt-6.1-sol", "gpt-6.1-sol", "gpt-6.1-sol", model.ZTAPIProviderOpenAI, "responses", "responses", origin, "/v1/responses", 0, 12288},
			target,
		}
	}
	pins := make([]WorkbenchAcceptanceModel, 0, len(f.routes))
	for i, v := range f.routes {
		if len(pairedCatalog) == 0 && (v.public == m2OpusRoute.public || v.channel != m2OpusRoute.channel) {
			mapping := map[string]string{}
			var sources []string
			for _, r := range f.routes {
				if r.channel == v.channel {
					mapping[r.source] = r.upstream
					sources = append(sources, r.source)
				}
			}
			raw, err := common.Marshal(mapping)
			require.NoError(t, err)
			origin, mapped := v.origin, string(raw)
			family := model.ZTAPIModelFamilyOpenAI
			if v.provider == model.ZTAPIProviderAnthropic {
				family = model.ZTAPIModelFamilyClaude
			}
			if market {
				family = model.ZTAPIModelFamilyOpenAI // The production pool is a managed OpenAI-compatible channel.
			}
			if seed != nil && v == target {
				family = model.ZTAPIModelFamilyGemini
			}
			require.NoError(t, db.Create(&model.Channel{Id: v.channel, Name: m2MediaCredential(v.channel),
				Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled, Key: m2MediaCredential(v.channel),
				ZTAPIManaged: market || v.origin == "https://fast.qianxing.pro",
				ZTAPIFamily:  family,
				BaseURL:      &origin, Group: "default", Models: strings.Join(sources, ","), ModelMapping: &mapped}).Error)
		}
		var pub *model.ZTAPIRuntimePublication
		if len(pairedCatalog) == 1 {
			pub, err = model.GetZTAPIRuntimePublication(v.public)
			require.NoError(t, err, v.public)
			require.Len(t, pub.AllowedChannelIDs, 1)
			v.channel = pub.AllowedChannelIDs[0]
			f.routes[i] = v
		} else {
			require.NoError(t, db.Create(&model.Ability{Group: "default", Model: v.source, ChannelId: v.channel, Enabled: true, Weight: 1}).Error)
			switch {
			case seed != nil && v == target:
				require.NoError(t, seed(db, v.source))
				pub, err = model.GetZTAPIRuntimePublication(v.public)
				require.NoError(t, err)
			case v.channel == 4:
				require.NoError(t, model.MigrateZTAPIXcloudSampleMargin(db))
				require.NoError(t, model.ObserveXcloudSamplePoll(db, v.source, v.channel,
					common.HashZTAPIKey(m2MediaCredential(v.channel)), time.Now()))
				seedWorkbenchRouterPublicTariff(t, db, v.channel, v.source, v.public, true)
				pub, err = model.GetZTAPIRuntimePublication(v.public)
				require.NoError(t, err)
			case v.source == "kimi-k3":
				pub = publishM2MediaTariff(t, db, v, 0, 1765, 1986, 14, 6)
			case v.source == "kimi-k3.1-pro":
				pub = publishM2MediaTariff(t, db, v, 0, 1674, 1929, 2, 1)
			case v.source == "gpt-5.6-luna" && v.imageBound == 0:
				pub = publishM2MediaTariff(t, db, v, 0, 1618, 1872, 53, 35)
			case v.public == m2OpusRoute.public:
				pub = publishM2MediaTariff(t, db, v, 0, 1659, 1914, 13, 2)
			default:
				pub = publishM2MediaTariff(t, db, v, 0, 0, 0, 1, 1)
			}
		}
		if v == target {
			f.current = pub
		}
		execution := &model.ZTAPIWorkbenchExecution{Role: "project", ClientProtocol: v.client, UpstreamProtocol: v.protocol,
			SourceModel: v.source, UpstreamModel: v.upstream, PriceSourceID: pub.PriceSourceID, PriceSourceVersion: pub.PriceSourceVersion,
			ReceiptSHA256: common.HashZTAPIKey("m2-text-" + v.public)}
		if v.imageBound > 0 {
			execution.ImageInputs = model.ZTAPIWorkbenchInlineImageInputs
			execution.MaxInputTokensPerImage = v.imageBound
			execution.ImageReceiptSHA256 = common.HashZTAPIKey("m2-image-" + v.public)
			if v.origin == "https://fast.qianxing.pro" {
				execution.ImageReceiptSHA256 = model.QianxingWorkbenchImageReceipt(v.source)
			}
			if v.public == m2OpusRoute.public && v.origin != "https://fast.qianxing.pro" {
				execution.ImageReceiptSHA256 = m2OpusImageReceipt
			}
		}
		pins = append(pins, WorkbenchAcceptanceModel{Model: v.public, Version: pub.Version, SnapshotID: pub.SnapshotID,
			ChannelID: v.channel, UpstreamOrigin: v.origin, CredentialSHA256: common.HashZTAPIKey(m2MediaCredential(v.channel)),
			Execution: execution})
	}
	f.engine = gin.New()
	f.engine.Use(middleware.RequestId(), middleware.I18n())
	require.NoError(t, mountWorkbenchPilotConfig(f.engine, workbenchPilotConfig{
		WorkbenchAcceptanceConfig: WorkbenchAcceptanceConfig{TaskLimitQuota: f.limit, Models: pins},
		OpusBeta:                  true, JointExecution: true, AllActiveUsers: true, DispatchEnabled: true,
	}))
	return f
}

func importM2PairedCatalog(t *testing.T, db *gorm.DB, path string) {
	t.Helper()
	_, err := os.Stat(path)
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	conn.SetMaxOpenConns(1)
	require.NoError(t, db.Exec("ATTACH DATABASE ? AS paired", path).Error)
	for _, name := range []string{"channels", "abilities", "ztapi_model_configs", "ztapi_model_price_sources", "ztapi_model_publication_snapshots", "ztapi_audit_events"} {
		var dest, source []string
		require.NoError(t, db.Raw("SELECT name FROM pragma_table_info(?, 'main')", name).Scan(&dest).Error)
		require.NoError(t, db.Raw("SELECT name FROM pragma_table_info(?, 'paired')", name).Scan(&source).Error)
		exists := map[string]bool{}
		for _, field := range source {
			exists[field] = true
		}
		pass := []string{}
		for _, field := range dest {
			if exists[field] {
				pass = append(pass, "`"+strings.ReplaceAll(field, "`", "``")+"`")
			}
		}
		require.NotEmpty(t, pass, name)
		columns := strings.Join(pass, ",")
		require.NoError(t, db.Exec("INSERT INTO main."+name+" ("+columns+") SELECT "+columns+" FROM paired."+name).Error, name)
	}
	require.NoError(t, db.Exec("DETACH DATABASE paired").Error)
	model.InvalidateZTAPIAliasCache()
}

func publishM2MediaTariff(t *testing.T, db *gorm.DB, v m2MediaRoute, configID int, snapshotID, priceID int64,
	version, priceVersion uint64) *model.ZTAPIRuntimePublication {
	t.Helper()
	now := common.GetTimestamp()
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		cfg := model.ZTAPIModelConfig{ID: configID, SourceModel: v.source, PublicName: &v.public, ProviderFamily: v.provider,
			Family: model.ZTAPIModelFamilyOpenAI, Protocol: model.ZTAPIProtocolOpenAICompatible,
			EnabledGroups: `["default"]`, CreatedAt: now, UpdatedAt: now}
		switch v.provider {
		case model.ZTAPIProviderAnthropic:
			cfg.Family = model.ZTAPIModelFamilyClaude
		case model.ZTAPIProviderGoogle:
			cfg.Family = model.ZTAPIModelFamilyGemini
		}
		if configID == 0 {
			// RC70 uses the genuine B-tier config identities when exercising
			// either newly text-only GPT route with the local supplier fixture.
			switch v.source {
			case "kimi-k3":
				cfg.ID = 32
			case "kimi-k3.1-pro":
				cfg.ID = 161
			case "gpt-5.6-luna":
				if priceVersion == 35 {
					cfg.ID = 81
				}
			case "gpt-6-luna":
				cfg.ID = 135
			case "gpt-6.2-astra":
				cfg.ID = 159
			}
			if err := tx.Create(&cfg).Error; err != nil {
				return err
			}
		}
		var price model.ZTAPIModelPriceSource
		var err error
		if v.channel == 8 && v.source == "deepseek-v4.1-flash" {
			group, ok := model.ZTAPIXcloudChannelGroup20261128(v.channel)
			require.True(t, ok)
			price, err = model.BuildZTAPIXcloudPriceSource20261128(cfg, group, 1, "")
		} else if v.source == "gpt-5.6-luna" && priceVersion == 35 {
			price = seedYunxinLunaRetail(t, tx)
		} else {
			price, err = m2PriceSource(v, cfg.ID, now, priceVersion)
		}
		if err != nil {
			return err
		}
		price.ID, price.Version, price.CreatedAt = priceID, priceVersion, now
		preview, err := model.BuildZTAPIModelPricePreview(&price)
		if err != nil {
			return err
		}
		if err := tx.Create(&price).Error; err != nil {
			return err
		}
		snapshot := model.ZTAPIModelPublicationSnapshot{ID: snapshotID, ModelConfigID: cfg.ID, ModelVersion: version,
			SourceModel: v.source, PublicName: v.public, Protocol: cfg.Protocol, ProviderFamily: v.provider, EnabledGroups: cfg.EnabledGroups,
			AllowedChannelIDs: fmt.Sprintf("[%d]", v.channel), PriceSourceID: price.ID, PricePolicy: price.PricePolicy,
			TokenPriceRulesJSON: price.TokenPriceRulesJSON, SaleMultiplier: price.SaleMultiplier,
			InputPricePerMillion:  decimal.RequireFromString(preview.InputSaleUSDPerMillion).InexactFloat64(),
			OutputPricePerMillion: decimal.RequireFromString(preview.OutputSaleUSDPerMillion).InexactFloat64(),
			CacheReadRatio:        0.25, CacheCreationRatio: 1.25, CacheCreation5mRatio: 1.25, CacheCreation1hRatio: 2,
			ImageRatio: 1, AudioRatio: 1, AudioCompletionRatio: 2, VerificationIDs: "[]", IdentityUpdatedAt: now, CreatedAt: now}
		inputCost := decimal.RequireFromString(preview.InputCostUSDPerMillion)
		for dimension, ratio := range map[string]*float64{
			model.ZTAPIBillingDimensionCacheRead:    &snapshot.CacheReadRatio,
			model.ZTAPIBillingDimensionCacheWrite:   &snapshot.CacheCreationRatio,
			model.ZTAPIBillingDimensionCacheWrite5m: &snapshot.CacheCreation5mRatio,
			model.ZTAPIBillingDimensionCacheWrite1h: &snapshot.CacheCreation1hRatio,
		} {
			if cost, ok := preview.CostUSD[dimension]; ok {
				*ratio = decimal.RequireFromString(cost).Div(inputCost).Round(8).InexactFloat64()
			}
		}
		if v.origin == "https://fast.qianxing.pro" {
			retail := snapshot
			retail.ID, retail.ModelVersion, retail.AllowedChannelIDs = 0, max(1, version), "[2]"
			if err := tx.Create(&retail).Error; err != nil {
				return err
			}
			if err := tx.First(&retail, retail.ID).Error; err != nil {
				return err
			}
			cost, err := model.BuildZTAPIQianxingProcurementSource(v.source, cfg.ID, 1, now, common.HashZTAPIKey("local-procurement-fixture"))
			if err != nil {
				return err
			}
			if err := tx.Create(&cost).Error; err != nil {
				return err
			}
			version = retail.ModelVersion + 1
			snapshot = retail
			snapshot.ID, snapshot.ModelVersion = 0, version
			snapshot.AllowedChannelIDs = fmt.Sprintf("[%d]", v.channel)
			snapshot.QianxingRetailSnapshotID, snapshot.QianxingCostSourceID = retail.ID, cost.ID
		}
		if err := tx.Create(&snapshot).Error; err != nil {
			return err
		}
		return tx.Model(&cfg).Updates(map[string]any{"published": true, "version": version, "publication_snapshot_id": snapshot.ID,
			"input_price_per_million": snapshot.InputPricePerMillion, "output_price_per_million": snapshot.OutputPricePerMillion}).Error
	}))
	model.InvalidateZTAPIAliasCache()
	pub, err := model.GetZTAPIRuntimePublication(v.public)
	require.NoError(t, err, "publication %s", v.public)
	require.Equal(t, version, pub.Version)
	require.Equal(t, priceVersion, pub.PriceSourceVersion)
	if snapshotID != 0 && v.origin != "https://fast.qianxing.pro" {
		require.Equal(t, snapshotID, pub.SnapshotID)
		require.Equal(t, priceID, pub.PriceSourceID)
	}
	return pub
}

func m2PriceSource(v m2MediaRoute, configID int, now int64, priceVersion uint64) (model.ZTAPIModelPriceSource, error) {
	switch v.source {
	case "kimi-k3":
		return model.BuildZTAPIYunxinKimiK3CacheSource20261219(1)
	case "gpt-6-luna", "gpt-6.2-astra", "kimi-k3.1-pro":
		return model.BuildZTAPIYunxinBTierPriceSource20261210(v.source, configID, 1)
	case "kimi-k2.5":
		input, output := "6", "12"
		if priceVersion > 1 {
			input, output = "12", "24"
		}
		return model.ZTAPIModelPriceSource{ModelConfigID: configID, SourceModel: v.source,
			ResourceType: "enterprise", PricePolicy: string(model.ZTAPIPricePolicyEnterprise40Margin),
			SpendTier: "test", BillingDimensions: `["input_tokens","output_tokens"]`, Currency: "USD",
			InputPerMillion: input, OutputPerMillion: output, CacheReadPerMillion: "0", CacheWritePerMillion: "0",
			CacheWrite5mPerMillion: "0", CacheWrite1hPerMillion: "0", ImageUnitCost: "0", AudioUnitCost: "0",
			RequestUnitCost: "0", CNYPerUSD: "0", QuotationEffectiveAt: now, OperatorID: 1,
			SourceDocumentChecksum: model.ZTAPIQuotationSHA256}, nil
	case "gemini-3.5-flash":
		quote, err := model.ZTAPIQuotationABEntries()
		if err != nil {
			return model.ZTAPIModelPriceSource{}, err
		}
		return model.BuildZTAPIABTextPriceSource(quote, "Gemini 3.5 Flash", configID, 1, now)
	}
	label := map[string]string{"claude-opus-5-5": "Claude Opus 5.5", "claude-sonnet-5-5": "Claude Sonnet 5.5",
		"gpt-5.6-luna": "GPT 5.6 Luna", "gpt-6-astra": "GPT 6 Astra", "gpt-6-sol": "GPT 6 Sol", "gpt-6.1-sol": "GPT 6.1 Sol"}[v.source]
	upstreamFX := "6.7628"
	if priceVersion == 3 {
		upstreamFX = "6.60"
	}
	return model.BuildZTAPISupplierAdmissionTextPriceSource20261019(label, configID, 1, now, model.ZTAPIABFXParams{
		Mode: model.ZTAPIFXModePlatformV1, PlatformRate: decimal.RequireFromString("6.63"), UpstreamUSDRate: decimal.RequireFromString(upstreamFX),
	})
}

func (f m2MediaFixture) accountRequest(method, path, body string) *httptest.ResponseRecorder {
	return performZTAPIRouterRequest(f.engine, method, path, body, "Bearer "+f.access, "127.0.0.1:1100")
}

func (f m2MediaFixture) checkCatalog(t *testing.T) {
	t.Helper()
	rec := f.accountRequest(http.MethodGet, "/api/workbench/models", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var reply struct {
		Success bool
		Data    []string
		Catalog []struct {
			ModelName string `json:"model_name"`
			Workbench struct {
				Contract     string
				Role         string
				ProjectTools bool     `json:"project_tools"`
				ImageInputs  string   `json:"image_inputs"`
				Reasoning    bool     `json:"reasoning"`
				Efforts      []string `json:"reasoning_efforts"`
			}
		}
	}
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &reply))
	require.True(t, reply.Success)
	var want, seen []string
	for _, route := range f.routes {
		want = append(want, route.public)
		for _, row := range reply.Catalog {
			if row.ModelName == route.public {
				seen = append(seen, row.ModelName)
				require.Equal(t, "ztapi-workbench-"+route.client+"-v1", row.Workbench.Contract)
				require.Equal(t, "project", row.Workbench.Role)
				require.True(t, row.Workbench.ProjectTools)
				switch {
				case route.origin == "https://fast.qianxing.pro":
					// Extra levels are advertised in the V2 manifest, not in the
					// legacy catalog filter that would truncate RC55's choices.
					require.Empty(t, row.Workbench.Efforts)
				case route.source == "gpt-6.1-sol" || route.source == "kimi-k2.5":
					require.True(t, row.Workbench.Reasoning)
					require.Equal(t, []string{"low", "medium", "high"}, row.Workbench.Efforts)
				case route.source == "claude-sonnet-5-5" || route.source == "claude-opus-5-5":
					require.True(t, row.Workbench.Reasoning)
					require.Empty(t, row.Workbench.Efforts)
				}
				if route.imageBound == 0 {
					require.Empty(t, row.Workbench.ImageInputs)
				} else {
					require.Equal(t, "inline-base64-v1", row.Workbench.ImageInputs)
				}
			}
		}
	}
	require.ElementsMatch(t, want, reply.Data)
	require.ElementsMatch(t, want, seen)
	require.Len(t, reply.Catalog, len(want))
}

func m2MediaCredential(channel int) string {
	return fmt.Sprintf("synthetic-m2-channel-%d", channel)
}

func m2MediaWire(t *testing.T, route m2MediaRoute) (string, []string) {
	t.Helper()
	if route.imageBound == 0 {
		require.Equal(t, "messages", route.client)
		return fmt.Sprintf(`{"model":%q,"max_tokens":1024,"stream":true,"messages":[{"role":"user","content":[{"type":"text","text":"Reply OK."}]}]}`, route.public), nil
	}
	var images []string
	for _, pixel := range []color.RGBA{{R: 255, A: 255}, {G: 255, A: 255}, {B: 255, A: 255}} {
		raster := image.NewRGBA(image.Rect(0, 0, 1, 1))
		raster.SetRGBA(0, 0, pixel)
		var b bytes.Buffer
		require.NoError(t, png.Encode(&b, raster))
		images = append(images, base64.StdEncoding.EncodeToString(b.Bytes()))
	}
	messages := route.client == "messages"
	imagePart := func(encoded string) gin.H {
		if messages {
			return gin.H{"type": "image", "source": gin.H{"type": "base64", "media_type": "image/png", "data": encoded}}
		}
		return gin.H{"type": "input_image", "image_url": "data:image/png;base64," + encoded, "detail": "auto"}
	}
	userText, assistantText := "input_text", "output_text"
	if messages {
		userText, assistantText = "text", "text"
	}
	input := []gin.H{
		{"role": "user", "content": []gin.H{{"type": userText, "text": "Look at the first image."}, imagePart(images[0])}},
		{"role": "assistant", "content": []gin.H{{"type": assistantText, "text": "I see the first image."}}},
		{"role": "user", "content": []gin.H{{"type": userText, "text": "Compare it to these two."}, imagePart(images[1]), imagePart(images[2])}},
	}
	wire := gin.H{"model": route.public, "stream": true}
	if messages {
		wire["messages"], wire["max_tokens"] = input, m2OutputLimit
	} else {
		wire["input"], wire["max_output_tokens"], wire["store"] = input, m2OutputLimit, false
	}
	raw, err := common.Marshal(wire)
	require.NoError(t, err)
	return string(raw), images
}

func (f m2MediaFixture) run(t *testing.T, want *model.ZTAPIRuntimePublication, afterReserve func(), effort ...string) model.ZTAPIRequestSettlement {
	t.Helper()
	return f.runWire(t, want, afterReserve, false, effort...)
}

func (f m2MediaFixture) runWire(t *testing.T, want *model.ZTAPIRuntimePublication, afterReserve func(), reencodedHistory bool, effort ...string) model.ZTAPIRequestSettlement {
	t.Helper()
	v := f.route
	var user model.User
	require.NoError(t, f.db.First(&user, f.userID).Error)
	before := int64(user.Quota)
	keyQuota := min(f.limit, before)
	key := f.accountRequest(http.MethodPost, "/api/workbench/keys",
		fmt.Sprintf(`{"name":%q,"status":1,"expired_time":%d,"remain_quota":%d,"model_limits_enabled":true,"model_limits":%q}`,
			"workbench-r37-"+uuid.NewString(), time.Now().Add(10*time.Minute).Unix(), keyQuota, v.public))
	require.Equal(t, http.StatusOK, key.Code, key.Body.String())
	var minted struct {
		Success bool
		Data    struct {
			ID  int
			Key string
		}
	}
	require.NoError(t, common.Unmarshal(key.Body.Bytes(), &minted))
	require.True(t, minted.Success)
	require.Positive(t, minted.Data.ID)
	require.True(t, common.IsValidZTAPIWorkbenchKey(minted.Data.Key))

	wire, images := m2MediaWire(t, v)
	if reencodedHistory {
		wire = strings.Replace(wire, "I see the first image.", "I see the first image. "+
			strings.Repeat(`<div class=\"x\">& > && </div> `, 1200)+"\u2028\u2029", 1)
		require.Contains(t, wire, "<div ")
		if v.protocol == "messages" && v.origin != "https://fast.qianxing.pro" {
			wire = strings.Replace(wire, `"max_tokens":1024`, `"max_tokens":1024,"thinking":{"type":"adaptive"},"output_config":{"effort":"low"}`, 1)
			require.Contains(t, wire, `"type":"adaptive"`)
		}
	}
	if v.origin == "https://fast.qianxing.pro" && v.protocol == "responses" {
		wire = strings.Replace(wire, `"store":false`, `"store":false,"service_tier":"fast","prompt_cache_retention":"24h","prompt_cache_options":{"ttl":"12h"}`, 1)
		wire = strings.Replace(wire, `"text":"Look at the first image."`,
			`"text":"Look at the first image.","prompt_cache_breakpoint":{"mode":"explicit","ttl":"12h"}`, 1)
		require.Contains(t, wire, `"service_tier":"fast"`)
		require.Contains(t, wire, `"prompt_cache_breakpoint"`)
	}
	maxOutput := m2OutputLimit
	if len(effort) != 0 {
		maxOutput = 128
		wire = strings.Replace(wire, `"max_output_tokens":1024`, `"max_output_tokens":128,"reasoning":{"effort":"`+effort[0]+`"}`, 1)
	}
	task := uuid.NewString()
	post := func(path, hold, body string, duplicateHeaders ...string) *httptest.ResponseRecorder {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		req := httptest.NewRequest(http.MethodPost, "/__workbench_budget"+path, strings.NewReader(body)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+minted.Data.Key)
		req.Header.Set("X-ZTAPI-Task", task)
		if hold != "" {
			req.Header.Set("X-ZTAPI-Hold", hold)
			if (v.origin == "https://fast.qianxing.pro" || f.resume) && path == "/"+v.client {
				req.Header.Set("X-ZTAPI-Workbench-Stream", "resumable-v1")
			}
		}
		for _, header := range duplicateHeaders {
			req.Header.Add(header, req.Header.Get(header))
		}
		rec := httptest.NewRecorder()
		f.engine.ServeHTTP(rec, req)
		return rec
	}
	reservePath := "/reserve"
	if v.client == "messages" {
		reservePath = "/messages/reserve"
	}
	reserve := func(body string) *httptest.ResponseRecorder {
		return post(reservePath, "", fmt.Sprintf(`{"task":%q,"request":%q,"model":%q,"legs":[{"stage":"main","wire":%q}]}`,
			task, uuid.NewString(), v.public, body))
	}
	if len(effort) != 0 {
		require.GreaterOrEqual(t, reserve(strings.Replace(wire, `"effort":"`+effort[0]+`"`, `"effort":"unsupported"`, 1)).Code, 400)
	}
	rec := reserve(wire)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	resumeToken := rec.Header().Get("X-ZTAPI-Workbench-Resume-Token")
	if v.origin == "https://fast.qianxing.pro" && v.protocol == "messages" {
		require.Regexp(t, `^[0-9a-f]{64}$`, resumeToken)
	}
	var reservation struct{ Holds []struct{ ID, Stage string } }
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &reservation))
	require.Len(t, reservation.Holds, 1)
	require.Equal(t, "main", reservation.Holds[0].Stage)
	hold := reservation.Holds[0].ID
	require.Len(t, hold, 36)
	var reserved model.ZTAPIRequestSettlement
	require.NoError(t, f.db.Where("operation_id = ?", hold).Take(&reserved).Error)
	require.Equal(t, model.ZTAPISettlementReserved, reserved.Status)
	require.False(t, reserved.Dispatched)
	require.Equal(t, task, reserved.WorkbenchTaskID)
	require.Equal(t, minted.Data.ID, reserved.TokenID)
	require.Equal(t, v.public, reserved.PublicModel)
	require.Equal(t, v.client == "messages", reserved.WorkbenchMessages)
	require.Equal(t, common.HashZTAPIKey(wire), reserved.WorkbenchBodySHA256)
	wantOutboundMax := len(wire)
	if len(images) == 0 {
		wantOutboundMax = min(service.ZTAPIWorkbenchMaxWire, 2*len(wire)+512)
	}
	require.Equal(t, wantOutboundMax, reserved.WorkbenchOutboundMax)
	require.Equal(t, maxOutput, reserved.WorkbenchOutputMax)
	baseInput := decimal.RequireFromString(want.SaleUSD[model.ZTAPIBillingDimensionInputTokens])
	imageOnlyQuota := baseInput.Mul(decimal.NewFromInt(int64(len(images) * v.imageBound))).Div(decimal.NewFromInt(2)).Floor().IntPart()
	require.Greater(t, reserved.InitialReservedQuota, imageOnlyQuota)
	require.Equal(t, reserved.InitialReservedQuota, reserved.TokenReservedQuota)
	var frozen relaycommon.ZTAPIPublicationSnapshot
	require.NoError(t, common.DecodeJsonStrict(strings.NewReader(reserved.PriceSnapshotJSON), &frozen))
	raw, err := common.Marshal(&frozen)
	require.NoError(t, err)
	require.Equal(t, reserved.PriceSnapshotJSON, string(raw), "frozen bytes must survive adoption")
	require.Equal(t, want.ModelConfigID, frozen.PublicationID)
	require.Equal(t, want.SnapshotID, frozen.WorkbenchSnapshotID)
	require.Equal(t, want.Version, frozen.Version)
	require.Equal(t, want.PriceSourceID, frozen.PriceSourceID)
	require.Equal(t, want.PriceSourceVersion, frozen.PriceSourceVersion)
	require.Equal(t, want.QianxingCostSourceID, frozen.QianxingCostSourceID)
	require.Equal(t, want.SaleUSD, frozen.SaleUSD)
	require.Equal(t, []int{v.channel}, frozen.AllowedChannelIDs)
	assertBalances := func(wallet, token int64) {
		t.Helper()
		var owner model.User
		var key model.Token
		require.NoError(t, f.db.First(&owner, f.userID).Error)
		require.NoError(t, f.db.First(&key, minted.Data.ID).Error)
		require.EqualValues(t, wallet, owner.Quota)
		require.EqualValues(t, token, key.RemainQuota)
	}
	assertBalances(before-reserved.ReservedQuota, keyQuota-reserved.ReservedQuota)
	readLedger := func() []model.BalanceLedger {
		t.Helper()
		var ledger []model.BalanceLedger
		require.NoError(t, f.db.Where("request_id = ? AND user_id = ?", reserved.RequestID, f.userID).Order("id").Find(&ledger).Error)
		return ledger
	}
	ledger := readLedger()
	require.Len(t, ledger, 1)
	require.Equal(t, model.BalanceLedgerSourceUsageReservation, ledger[0].SourceType)
	require.Equal(t, -reserved.ReservedQuota, ledger[0].Delta)
	if afterReserve != nil {
		afterReserve()
		for _, header := range []string{"X-ZTAPI-Task", "X-ZTAPI-Hold"} {
			denied := post("/"+v.client, hold, wire, header)
			require.Equal(t, http.StatusBadRequest, denied.Code, header)
		}
		var stillReserved model.ZTAPIRequestSettlement
		require.NoError(t, f.db.First(&stillReserved, reserved.ID).Error)
		require.Equal(t, model.ZTAPISettlementReserved, stillReserved.Status)
		require.False(t, stillReserved.Dispatched)
		require.Len(t, readLedger(), 1)
	}

	client := service.GetHttpClient()
	noDispatch := client.Transport
	defer func() { client.Transport = noDispatch }()
	type upstreamRequest struct {
		header http.Header
		body   []byte
	}
	var seen []upstreamRequest
	var seenMu sync.Mutex
	idPrefix := map[string]string{"messages": "msg_", "chat-completions": "chatcmpl_", "responses": "resp_"}[v.protocol]
	supplierID := idPrefix + strings.ReplaceAll(uuid.NewString(), "-", "")
	const codexNativeID = "resp_0e5c70e63f8d6d8a016b2203b1dcd887d297543d332818859d"
	if f.codexSSE != "" {
		supplierID = codexNativeID
		if f.codexHeader {
			supplierID = "202612160317101944525968268d9d6AP8YPEtC"
		}
	}
	client.Transport = rc39TestTransport(func(req *http.Request) (*http.Response, error) {
		if req.Method != http.MethodPost || req.URL.String() != v.origin+v.path {
			t.Errorf("unexpected upstream request: %s %s", req.Method, req.URL)
			return nil, fmt.Errorf("unexpected offline fixture route")
		}
		body, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		if v.origin == "https://fast.qianxing.pro" && (v.channel == 13 || v.channel == 14) {
			require.NotNil(t, req.GetBody)
			replay, err := req.GetBody()
			require.NoError(t, err)
			raw, err := io.ReadAll(replay)
			require.NoError(t, err)
			require.NoError(t, replay.Close())
			require.EqualValues(t, len(body), req.ContentLength)
			require.Equal(t, body, raw, "rewind must reuse the final, validated bytes")
		}
		seenMu.Lock()
		seen = append(seen, upstreamRequest{req.Header.Clone(), body})
		seenMu.Unlock()
		sse := m2MediaSSE(v, supplierID)
		headers := http.Header{"Content-Type": {"text/event-stream"}}
		if f.codexSSE != "" {
			sse = strings.Replace(f.codexSSE, `"input_tokens":3,"output_tokens":1,"total_tokens":4`,
				`"input_tokens":12,"output_tokens":3,"total_tokens":15`, 1)
			if f.codexHeader {
				headers.Set(common.RequestIdKey, supplierID)
			}
		}
		if f.truncatedResponses {
			sse = strings.ReplaceAll(sse, "response.completed", "response.incomplete")
			sse = strings.Replace(sse, `"status":"completed","output"`,
				`"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output"`, 1)
		}
		if v.origin == "https://fast.qianxing.pro" && v.protocol == "messages" {
			sse = strings.Replace(sse, `"input_tokens":12,"output_tokens":0`,
				`"input_tokens":16,"output_tokens":0,"cache_read_input_tokens":0,"cache_creation_input_tokens":16335,"cache_creation":{"ephemeral_5m_input_tokens":4397,"ephemeral_1h_input_tokens":11938}`, 1)
			sse = strings.Replace(sse, `"usage":{"output_tokens":3}`, `"usage":{"output_tokens":4}`, 1)
		}
		return &http.Response{StatusCode: http.StatusOK, Header: headers,
			Body: io.NopCloser(strings.NewReader(sse)), Request: req}, nil
	})
	if len(effort) != 0 {
		changed := post("/"+v.client, hold, strings.Replace(wire, `"effort":"`+effort[0]+`"`, `"effort":"low"`, 1))
		require.GreaterOrEqual(t, changed.Code, 400)
		require.Empty(t, seen)
	}
	if reencodedHistory {
		changed := post("/"+v.client, hold, strings.Replace(wire, "first image. <", "first image.!<", 1))
		require.GreaterOrEqual(t, changed.Code, 400)
		require.Empty(t, seen)
	}
	if v.origin == "https://fast.qianxing.pro" {
		changedImage := post("/"+v.client, hold, strings.Replace(wire, images[0], images[1], 1))
		require.GreaterOrEqual(t, changedImage.Code, 400)
		require.Empty(t, seen, "tampered image must not reach the simulated provider")
	}
	if f.resume {
		responses := make(chan *httptest.ResponseRecorder, 2)
		for i := 0; i < 2; i++ {
			go func() { responses <- post("/"+v.client, hold, wire) }()
		}
		first, second := <-responses, <-responses
		rec = first
		if second.Code == http.StatusOK {
			rec = second
		}
	} else {
		rec = post("/"+v.client, hold, wire)
	}
	require.Len(t, seen, 1, "dispatch must reach the exact offline upstream: %d %s", rec.Code, rec.Body.String())
	require.Empty(t, seen[0].header.Get("X-ZTAPI-Hold"))
	require.Empty(t, seen[0].header.Get("X-ZTAPI-Task"))
	if v.protocol == "messages" {
		require.Equal(t, m2MediaCredential(v.channel), seen[0].header.Get("x-api-key"))
	} else {
		require.Equal(t, "Bearer "+m2MediaCredential(v.channel), seen[0].header.Get("Authorization"))
	}
	checkM2MediaOutbound(t, v, seen[0].body, images, maxOutput)
	if v.origin == "https://fast.qianxing.pro" && v.protocol == "responses" {
		for _, key := range []string{"service_tier", "prompt_cache_retention", "prompt_cache_options", "prompt_cache_breakpoint"} {
			require.NotContains(t, string(seen[0].body), key)
		}
	}
	if reencodedHistory {
		require.Greater(t, len(seen[0].body), len(wire)+256)
		require.Contains(t, string(seen[0].body), `\u003cdiv`)
		if v.protocol == "messages" && v.origin != "https://fast.qianxing.pro" {
			require.Contains(t, string(seen[0].body), `"type":"adaptive"`)
		}
	}
	if len(effort) != 0 {
		if v.protocol == "responses" {
			require.Contains(t, string(seen[0].body), `"reasoning":{"effort":"`+effort[0]+`"}`)
		} else {
			require.Contains(t, string(seen[0].body), `"reasoning_effort":"`+effort[0]+`"`)
		}
	}
	var settled model.ZTAPIRequestSettlement
	require.NoError(t, f.db.First(&settled, reserved.ID).Error)
	require.Equal(t, http.StatusOK, rec.Code, "settlement=%s missing=%s response=%s", settled.Status, settled.MissingDimensionsJSON, rec.Body.String())
	require.Equal(t, hold, rec.Header().Get("X-ZTAPI-Budget-Hold"))
	if f.codexSSE != "" {
		require.Contains(t, rec.Body.String(), "event: response.function_call_arguments.done")
		require.NotContains(t, rec.Body.String(), "codex.response.metadata")
		require.NotContains(t, rec.Body.String(), "responsesapi.websocket_timing")
	} else {
		require.Contains(t, rec.Body.String(), "m2-image-result")
	}
	if v.client == "messages" {
		require.Contains(t, rec.Body.String(), "event: message_stop")
	} else if f.truncatedResponses {
		require.Contains(t, rec.Body.String(), "event: response.incomplete")
		require.NotContains(t, rec.Body.String(), "event: response.completed")
	} else {
		require.Contains(t, rec.Body.String(), "event: response.completed")
	}

	require.Equal(t, model.ZTAPISettlementSettled, settled.Status, settled.MissingDimensionsJSON)
	require.True(t, settled.Dispatched)
	require.Equal(t, 1, settled.FinalAttempt)
	require.Equal(t, reserved.PriceSnapshotJSON, settled.PriceSnapshotJSON)
	require.Equal(t, reserved.InitialReservedQuota, settled.InitialReservedQuota)
	// The mock's small usage is in the first (or only) quoted token tier.
	rates := want.SaleUSD
	if want.TokenPriceRulesJSON != "" {
		var tiers []struct{ Sale map[string]string }
		require.NoError(t, common.UnmarshalJsonStr(want.TokenPriceRulesJSON, &tiers))
		require.NotEmpty(t, tiers)
		rates = tiers[0].Sale
	}
	inputRate := decimal.RequireFromString(rates[model.ZTAPIBillingDimensionInputTokens])
	outputRate := decimal.RequireFromString(rates[model.ZTAPIBillingDimensionOutputTokens])
	charged := max(int64(1), inputRate.Mul(decimal.NewFromInt(12)).Add(outputRate.Mul(decimal.NewFromInt(3))).
		Div(decimal.NewFromInt(2)).Round(0).IntPart())
	if v.origin == "https://fast.qianxing.pro" && v.protocol == "messages" {
		rate5m := decimal.RequireFromString(rates["cache_write_5m"])
		rate1h := decimal.RequireFromString(rates["cache_write_1h"])
		charged = inputRate.Mul(decimal.NewFromInt(16)).Add(outputRate.Mul(decimal.NewFromInt(4))).
			Add(rate5m.Mul(decimal.NewFromInt(4397))).Add(rate1h.Mul(decimal.NewFromInt(11938))).
			Div(decimal.NewFromInt(2)).Round(0).IntPart()
	}
	if want.PricePolicy == string(model.ZTAPIPricePolicyTokenQuotaGuardV1) {
		units := make(map[string]int64, len(want.BillingDimensions))
		for _, dim := range want.BillingDimensions {
			units[dim] = 0
		}
		units[model.ZTAPIBillingDimensionInputTokens], units[model.ZTAPIBillingDimensionOutputTokens] = 12, 3
		_, guarded, err := model.ZTAPIFrozenGuardQuote(&frozen, v.channel, units)
		require.NoError(t, err)
		charged = guarded
	}
	require.Equal(t, charged, settled.ChargedQuota)
	require.Equal(t, charged, settled.TokenChargedQuota)
	var attempts []model.ZTAPIRequestAttempt
	require.NoError(t, f.db.Where("settlement_id = ?", settled.ID).Find(&attempts).Error)
	require.Len(t, attempts, 1)
	require.Equal(t, v.channel, attempts[0].ChannelID)
	wantPath := v.path
	if v.origin == m2YunxinOrigin {
		wantPath = "/hub" + wantPath
	}
	require.Equal(t, wantPath, attempts[0].Protocol)
	require.Equal(t, supplierID, attempts[0].UpstreamRequestID)
	require.Equal(t, http.StatusOK, attempts[0].HTTPStatus)
	ledger = readLedger()
	require.Len(t, ledger, 2)
	require.Equal(t, model.BalanceLedgerSourceUsageSettlement, ledger[1].SourceType)
	require.Equal(t, reserved.ReservedQuota-charged, ledger[1].Delta)
	require.Equal(t, before, ledger[0].BalanceBefore)
	require.Equal(t, ledger[0].BalanceAfter, ledger[1].BalanceBefore)
	require.Equal(t, before-charged, ledger[1].BalanceAfter)
	assertBalances(before-charged, keyQuota-charged)
	if v.origin == "https://fast.qianxing.pro" || f.resume {
		require.Equal(t, "resumable-v1", rec.Header().Get("X-ZTAPI-Workbench-Stream"))
		subscribe := fmt.Sprintf(`{"task":%q,"hold":%q,"after_seq":1,"resume_token":%q}`, task, hold, resumeToken)
		first := post("/"+v.client+"/subscribe", "", subscribe)
		second := post("/"+v.client+"/subscribe", "", subscribe)
		require.Equal(t, http.StatusOK, first.Code, first.Body.String())
		require.Equal(t, http.StatusOK, second.Code, second.Body.String())
		require.Equal(t, first.Body.String(), second.Body.String())
		require.Contains(t, first.Body.String(), "id: 2\n")
		require.NotContains(t, first.Body.String(), "id: 1\n")
		if f.codexSSE != "" {
			require.Contains(t, first.Body.String(), "event: response.function_call_arguments.done")
			require.Equal(t, 1, strings.Count(first.Body.String(), "event: response.completed"))
		} else {
			require.Contains(t, first.Body.String(), "m2-image-result")
		}
		if f.truncatedResponses {
			require.Contains(t, first.Body.String(), "event: response.incomplete")
		}
		require.Len(t, seen, 1, "subscribers cannot dispatch a second supplier request")
		require.Len(t, readLedger(), 2, "subscribers cannot post a second debit")
		assertBalances(before-charged, keyQuota-charged)
		if f.resume {
			duplicate := post("/"+v.client, hold, wire)
			require.GreaterOrEqual(t, duplicate.Code, http.StatusBadRequest)
			require.Len(t, seen, 1)
			require.Len(t, readLedger(), 2)
		}
	}
	return settled
}

func checkM2MediaOutbound(t *testing.T, v m2MediaRoute, raw []byte, images []string, maxOutput int) {
	t.Helper()
	type message struct {
		Role    string
		Content json.RawMessage
	}
	var body struct {
		Model     string
		Input     []message
		Messages  []message
		Stream    bool
		MaxTokens int `json:"max_tokens"`
		MaxOutput int `json:"max_output_tokens"`
		MaxChat   int `json:"max_completion_tokens"`
	}
	require.NoError(t, common.Unmarshal(raw, &body))
	require.Equal(t, v.upstream, body.Model)
	require.True(t, body.Stream)
	require.Equal(t, maxOutput, max(body.MaxTokens, body.MaxOutput, body.MaxChat))
	if len(images) == 0 {
		require.Empty(t, body.Input)
		require.Len(t, body.Messages, 1)
		require.Contains(t, string(body.Messages[0].Content), "Reply OK.")
		return
	}
	history := body.Messages
	if v.protocol == "responses" {
		require.Empty(t, body.Messages)
		history = body.Input
	} else {
		require.Empty(t, body.Input)
	}
	require.Len(t, history, 3)
	require.Equal(t, []string{"user", "assistant", "user"}, []string{history[0].Role, history[1].Role, history[2].Role})
	require.Contains(t, string(history[1].Content), "I see the first image.")
	want := [][]string{images[:1], nil, images[1:]}
	for _, idx := range []int{0, 2} {
		var parts []struct {
			Type, Text string
			ImageURL   json.RawMessage `json:"image_url"`
			Source     struct {
				Type      string
				MediaType string `json:"media_type"`
				Data      string
			}
		}
		require.NoError(t, common.Unmarshal(history[idx].Content, &parts))
		require.Len(t, parts, 1+len(want[idx]))
		require.Equal(t, map[int]string{0: "Look at the first image.", 2: "Compare it to these two."}[idx], parts[0].Text)
		for j, encoded := range want[idx] {
			part := parts[j+1]
			switch v.protocol {
			case "messages":
				require.Equal(t, "image", part.Type)
				require.Equal(t, "base64", part.Source.Type)
				require.Equal(t, "image/png", part.Source.MediaType)
				require.Equal(t, encoded, part.Source.Data)
			case "responses":
				require.Equal(t, "input_image", part.Type)
				var url string
				require.NoError(t, common.Unmarshal(part.ImageURL, &url))
				require.Equal(t, "data:image/png;base64,"+encoded, url)
			default:
				require.Equal(t, "image_url", part.Type)
				var image struct{ URL string }
				require.NoError(t, common.Unmarshal(part.ImageURL, &image))
				require.Equal(t, "data:image/png;base64,"+encoded, image.URL)
			}
		}
	}
}

func m2MediaSSE(v m2MediaRoute, id string) string {
	switch v.protocol {
	case "chat-completions":
		return fmt.Sprintf("data: {\"id\":%q,\"object\":\"chat.completion.chunk\",\"model\":%q,\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"m2-image-result\"}}]}\n\n"+
			"data: {\"id\":%q,\"object\":\"chat.completion.chunk\",\"model\":%q,\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":12,\"completion_tokens\":3,\"total_tokens\":15}}\n\ndata: [DONE]\n\n",
			id, v.upstream, id, v.upstream)
	case "messages":
		return fmt.Sprintf("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"type\":\"message\",\"id\":%q,\"role\":\"assistant\",\"model\":%q,\"content\":[],\"usage\":{\"input_tokens\":12,\"output_tokens\":0}}}\n\n", id, v.upstream) +
			"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n" +
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"m2-image-result\"}}\n\n" +
			"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n" +
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":3}}\n\n" +
			"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"
	default:
		details := ""
		switch v.source {
		case "gpt-5.6-luna", "gpt-6-astra", "gpt-6-sol":
			details = `,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0,"cache_write_tokens_details":{"ttl_30m_tokens":0,"ttl_12h_tokens":0}}`
		}
		return fmt.Sprintf("event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":%q,\"model\":%q,\"status\":\"in_progress\"}}\n\n"+
			"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"m2-image-result\"}\n\n"+
			"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":%q,\"model\":%q,\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":12,\"output_tokens\":3,\"total_tokens\":15%s}}}\n\n",
			id, v.upstream, id, v.upstream, details)
	}
}
