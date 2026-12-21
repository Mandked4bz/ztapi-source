package controller

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestZTAPIReferralAmountInputIsExact(t *testing.T) {
	for _, value := range []string{"-1", "+20", "2e1", "20.0000001", "020", "NaN", "", " 20", "99999999999999999999"} {
		_, err := parseZTAPIReferralAmount(value)
		require.Error(t, err, value)
	}
	for value, expected := range map[string]int64{"0": 0, "20": 20000000, "20.000001": 20000001, "19.999999": 19999999} {
		actual, err := parseZTAPIReferralAmount(value)
		require.NoError(t, err)
		require.Equal(t, expected, actual)
	}
}

func TestZTAPIReferralHandlersDenyAnonymousAndForeignWithdrawals(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, handler := range []gin.HandlerFunc{GetZTAPIReferralSelf, GetZTAPIReferralCommissions, GetZTAPIReferralWithdrawals, RequestZTAPIReferralWithdrawal, ConfirmZTAPIReferralWithdrawal, CancelZTAPIReferralWithdrawal, GetAdminZTAPIReferrals, GetAdminZTAPIReferralReadiness, UpdateZTAPIReferralCampaign, AdminZTAPIReferralWithdrawalAction} {
		recorder := httptest.NewRecorder()
		engine := gin.New()
		engine.POST("/", handler)
		engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{}`)))
		require.Contains(t, []int{401, 403}, recorder.Code)
	}
	old := model.DB
	t.Cleanup(func() { model.DB = old })
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:referral-http-%d?mode=memory&cache=shared", time.Now().UnixNano())), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	model.DB = db
	require.NoError(t, db.AutoMigrate(&model.User{}))
	require.NoError(t, model.MigrateZTAPIReferral(db))
	owner := model.User{Id: 1, Username: "owner", AffCode: "ownerInvite", Status: common.UserStatusEnabled, Role: common.RoleCommonUser}
	other := model.User{Id: 2, Username: "other", AffCode: "otherInvite", Status: common.UserStatusEnabled, Role: common.RoleCommonUser}
	require.NoError(t, db.Create(&owner).Error)
	require.NoError(t, db.Create(&other).Error)
	w := model.ZTAPIReferralWithdrawal{ID: 1, Version: 1, UserID: owner.Id, AmountMicros: 20000000, NetAmountMicros: 19000000, Address: model.USDTTopUpContractAddress, Status: "fee_quoted", CreatedAt: time.Now().Unix(), FeeExpiresAt: time.Now().Add(time.Hour).Unix(), IdempotencyKey: "test-only", RequestIdentity: "test-only"}
	require.NoError(t, db.Create(&w).Error)
	for _, action := range []struct {
		path    string
		handler gin.HandlerFunc
	}{{"confirm", ConfirmZTAPIReferralWithdrawal}, {"cancel", CancelZTAPIReferralWithdrawal}} {
		engine := gin.New()
		engine.Use(func(c *gin.Context) { c.Set("id", other.Id); c.Set("role", other.Role); c.Next() })
		engine.POST("/:id/"+action.path, action.handler)
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/1/"+action.path, strings.NewReader(`{"version":1}`)))
		require.Contains(t, []int{404, 409}, recorder.Code)
		var after model.ZTAPIReferralWithdrawal
		require.NoError(t, db.First(&after, 1).Error)
		require.Equal(t, w.Status, after.Status)
		require.Equal(t, w.Version, after.Version)
	}
}

func TestZTAPIReferralCampaignUsesFreshRootRole(t *testing.T) {
	old := model.DB
	t.Cleanup(func() { model.DB = old })
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:referral-role-%d?mode=memory&cache=shared", time.Now().UnixNano())), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	model.DB = db
	require.NoError(t, db.AutoMigrate(&model.User{}))
	operator := model.User{Id: 1, Username: "formerRoot", AffCode: "rootInvite", Status: common.UserStatusEnabled, Role: common.RoleFinanceUser}
	require.NoError(t, db.Create(&operator).Error)
	engine := gin.New()
	engine.Use(func(c *gin.Context) { c.Set("id", operator.Id); c.Set("role", common.RoleRootUser); c.Next() })
	engine.POST("/", UpdateZTAPIReferralCampaign)
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(`{"version":0,"enabled":true}`)))
	require.Equal(t, 403, recorder.Code)
}

func TestZTAPIReferralExistingWalletReadsSurviveCatalogFailure(t *testing.T) {
	old := model.DB
	t.Cleanup(func() { model.DB = old })
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:referral-wallet-catalog-%d?mode=memory&cache=shared", time.Now().UnixNano())), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	model.DB = db
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.TwoFA{}))
	require.NoError(t, model.MigrateZTAPIReferral(db))
	user := model.User{Id: 1, Username: "existingPromoter", AffCode: "existingInvite", Status: common.UserStatusEnabled, Role: common.RoleRootUser}
	require.NoError(t, db.Create(&user).Error)
	// No catalog tables: new promises must fail closed without blocking old wallet reads.
	for _, handler := range []gin.HandlerFunc{GetZTAPIReferralSelf, GetAdminZTAPIReferrals} {
		recorder := httptest.NewRecorder()
		engine := gin.New()
		engine.Use(func(c *gin.Context) { c.Set("id", user.Id); c.Set("role", user.Role); c.Next() })
		engine.GET("/", handler)
		engine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
		require.Equal(t, http.StatusOK, recorder.Code, recorder.Body.String())
		require.Contains(t, recorder.Body.String(), `"accepting_invites":false`)
		require.Contains(t, recorder.Body.String(), `"available_commission":"0.000000"`)
	}
}

func TestZTAPIReferralNullTrialSelfInitializesWithoutActivation(t *testing.T) {
	old := model.DB
	t.Cleanup(func() { model.DB = old })
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "trial-self.sqlite")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	model.DB = db
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.TwoFA{}, &model.ZTAPIClientTrial{}))
	require.NoError(t, model.MigrateZTAPIReferral(db))
	user := model.User{Id: 402, Username: "trial-fixture", Quota: 5000000, Status: common.UserStatusEnabled, Role: common.RoleCommonUser}
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", user.Id).UpdateColumn("aff_code", nil).Error)
	trial := model.ZTAPIClientTrial{UserID: user.Id, Batch: "self-test", BatchSHA256: strings.Repeat("a", 64), Slot: 99, AllowedModels: "zt-gpt-6.2-sol,zt-gpt-6.2-astra,zt-gpt-6.3-astra", WorkbenchClientOnly: true, GrantQuota: 5000000}
	require.NoError(t, db.Create(&trial).Error)
	engine := gin.New()
	engine.Use(func(c *gin.Context) { c.Set("id", user.Id); c.Set("role", user.Role); c.Next() })
	engine.GET("/api/referrals/self", GetZTAPIReferralSelf)
	var code string
	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/referrals/self", nil))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		var reply struct {
			Success bool
			Data    struct {
				InviteCode string `json:"invite_code"`
				Summary    map[string]any
			}
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &reply))
		require.True(t, reply.Success)
		require.Len(t, reply.Data.InviteCode, 12)
		require.NotEmpty(t, reply.Data.Summary)
		if i == 0 {
			code = reply.Data.InviteCode
		} else {
			require.Equal(t, code, reply.Data.InviteCode)
		}
	}
	var after model.ZTAPIClientTrial
	require.NoError(t, db.First(&after, user.Id).Error)
	require.Equal(t, trial, after)
	var u model.User
	require.NoError(t, db.First(&u, user.Id).Error)
	require.Equal(t, user.Quota, u.Quota)
}

func TestZTAPIReferralWebReadsSharedWorkerHeartbeat(t *testing.T) {
	oldDB, oldMaster := model.DB, common.IsMasterNode
	oldWorkerCheck, oldFinanceCheck := model.ZTAPIReferralWorkerCapabilityCheck, model.ZTAPIReferralFinanceCapabilityCheck
	t.Cleanup(func() {
		model.DB, common.IsMasterNode = oldDB, oldMaster
		model.ZTAPIReferralWorkerCapabilityCheck, model.ZTAPIReferralFinanceCapabilityCheck = oldWorkerCheck, oldFinanceCheck
	})
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "referral.db")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	model.DB, common.IsMasterNode = db, false
	t.Setenv("ZTAPI_REFERRAL_WORKER_ENABLED", "false")
	t.Setenv("ZTAPI_CNY_REFERRAL_WORKER_ENABLED", "false")
	model.ZTAPIReferralWorkerCapabilityCheck = service.ZTAPIReferralWorkerReady
	model.ZTAPIReferralFinanceCapabilityCheck = func(context.Context) bool { return true }
	require.False(t, service.GetZTAPIReferralWorkerStatus().Enabled)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.ZTAPIReferralHeartbeat{}, &model.Channel{},
		&model.Option{}, &model.ZTAPIModelConfig{}, &model.ZTAPIModelPriceSource{}, &model.ZTAPIModelPublicationSnapshot{}))
	require.NoError(t, model.MigrateZTAPIReferral(db))
	operator := model.User{Id: 1, Username: "referralAuditor", AffCode: "referralAudit", Role: common.RoleRootUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&operator).Error)
	require.NoError(t, db.Save(&model.ZTAPIReferralCampaign{ID: 1, Enabled: true, Version: 1, RuleVersion: model.ZTAPIReferralRuleVersion}).Error)
	seedZTAPIReferralWebAttestation(t, db)

	engine := gin.New()
	engine.GET("/api/referrals/status", GetZTAPIReferralPublicStatus)
	engine.GET("/api/admin/referrals/readiness", func(c *gin.Context) {
		c.Set("id", operator.Id)
		c.Set("role", operator.Role)
	}, GetAdminZTAPIReferralReadiness)
	get := func(t *testing.T, path string, result any) {
		t.Helper()
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), result))
	}
	now := time.Now().UTC()
	fresh := service.ZTAPIReferralWorkerStatus{Enabled: true, Running: true, LastHeartbeat: now.Unix(), LastSuccess: now.Unix(), LastScanned: 7}
	expired := fresh
	expired.LastHeartbeat, expired.LastSuccess = now.Add(-121*time.Second).Unix(), now.Add(-121*time.Second).Unix()
	failed := fresh
	failed.LastError = "reconciliation_unavailable"
	for _, tc := range []struct {
		name        string
		usdt        *service.ZTAPIReferralWorkerStatus
		cnyActiveAt int64
		accepting   bool
	}{
		{name: "fresh, inactive CNY", usdt: &fresh, accepting: true},
		{name: "fresh, stale CNY activation", usdt: &fresh, cnyActiveAt: now.Add(-61 * time.Second).Unix(), accepting: true},
		{name: "missing USDT"},
		{name: "expired USDT", usdt: &expired},
		{name: "failed USDT", usdt: &failed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, db.Where("kind IN ?", []string{"usdt-v1", "cny-v1"}).Delete(&model.ZTAPIReferralHeartbeat{}).Error)
			if tc.usdt != nil {
				raw, err := json.Marshal(tc.usdt)
				require.NoError(t, err)
				require.NoError(t, db.Create(&model.ZTAPIReferralHeartbeat{Kind: "usdt-v1", State: string(raw)}).Error)
			}
			cny, err := json.Marshal(struct {
				service.ZTAPIReferralWorkerStatus
				ActiveAt int64 `json:"cny_active_at"`
			}{fresh, tc.cnyActiveAt})
			require.NoError(t, err)
			require.NoError(t, db.Create(&model.ZTAPIReferralHeartbeat{Kind: "cny-v1", State: string(cny)}).Error)
			var public struct {
				Success bool
				Data    struct {
					Enabled            bool
					AcceptingInvites   *bool `json:"accepting_invites"`
					CNYAcceptingOrders *bool `json:"cny_accepting_orders"`
				}
			}
			get(t, "/api/referrals/status", &public)
			require.True(t, public.Success)
			require.True(t, public.Data.Enabled)
			require.NotNil(t, public.Data.AcceptingInvites)
			require.Equal(t, tc.accepting, *public.Data.AcceptingInvites)
			require.NotNil(t, public.Data.CNYAcceptingOrders)
			require.False(t, *public.Data.CNYAcceptingOrders)
			var admin struct {
				Success bool
				Data    struct {
					Readiness model.ZTAPIReferralReadinessReport
					Worker    service.ZTAPIReferralWorkerStatus
				}
			}
			get(t, "/api/admin/referrals/readiness", &admin)
			require.True(t, admin.Success)
			require.Equal(t, tc.accepting, admin.Data.Readiness.Ready, "%v", admin.Data.Readiness.BlockedReasons)
			require.Equal(t, tc.accepting, admin.Data.Readiness.WorkerReady)
			if tc.usdt == nil {
				require.Empty(t, admin.Data.Worker)
			} else {
				require.Equal(t, *tc.usdt, admin.Data.Worker)
			}
		})
	}
}

func seedZTAPIReferralWebAttestation(t *testing.T, db *gorm.DB) {
	t.Helper()
	name := "zt-gpt-5.5"
	config := model.ZTAPIModelConfig{PublicName: &name, SourceModel: "gpt-5.5", Family: model.ZTAPIModelFamilyOpenAI,
		Protocol: model.ZTAPIProtocolOpenAICompatible, ProviderFamily: model.ZTAPIProviderOpenAI,
		Published: true, Version: 1, EnabledGroups: `["default"]`}
	require.NoError(t, db.Create(&config).Error)
	now := time.Now().Unix()
	source := model.ZTAPIModelPriceSource{ModelConfigID: config.ID, SourceModel: config.SourceModel, ResourceType: "enterprise", SpendTier: "test",
		BillingDimensions: `["input_tokens","output_tokens"]`, Currency: "USD", InputPerMillion: "3", OutputPerMillion: "6",
		CacheReadPerMillion: "0", CacheWritePerMillion: "0", CacheWrite5mPerMillion: "0", CacheWrite1hPerMillion: "0",
		ImageUnitCost: "0", AudioUnitCost: "0", RequestUnitCost: "0", CNYPerUSD: "0",
		QuotationEffectiveAt: now, SourceDocumentChecksum: model.ZTAPIQuotationSHA256}
	require.NoError(t, db.Create(&source).Error)
	url := "https://supplier.invalid/v1"
	channel := model.Channel{Id: 11, Type: 1, Key: "fixture", BaseURL: &url, Models: config.SourceModel,
		Status: common.ChannelStatusEnabled, Group: "default"}
	require.NoError(t, db.Create(&channel).Error)
	snapshot := model.ZTAPIModelPublicationSnapshot{ModelConfigID: config.ID, ModelVersion: config.Version,
		SourceModel: config.SourceModel, PublicName: name, Protocol: config.Protocol, ProviderFamily: config.ProviderFamily, EnabledGroups: config.EnabledGroups,
		AllowedChannelIDs: "[11]", PriceSourceID: source.ID, InputPricePerMillion: 5, OutputPricePerMillion: 10,
		CacheReadRatio: 1, CacheCreationRatio: 1, CacheCreation5mRatio: 1, CacheCreation1hRatio: 1, ImageRatio: 1, AudioRatio: 1, AudioCompletionRatio: 1}
	require.NoError(t, db.Create(&snapshot).Error)
	require.NoError(t, db.Model(&config).Update("publication_snapshot_id", snapshot.ID).Error)
	fingerprint, keys, err := model.ZTAPIReferralCatalogIdentity(t.Context(), db)
	require.NoError(t, err)
	gate := model.ZTAPIReferralPriceGateInput{CatalogComplete: true, CatalogEvidence: "local fixture", RequiredKeys: keys}
	for _, key := range keys {
		gate.Items = append(gate.Items, model.ZTAPIReferralPriceGateItem{Key: key, CustomerRevenue: "1", SupplierCostUpperBound: "0.1",
			UsageUpperBound: "1", BonusRate: "0", GroupMultiplier: "1", CashMultiplier: "1", PlatformFee: "0",
			Evidence: "local fixture", ModelMappingKnown: true, CostKnown: true, UsageKnown: true, PlatformFeeKnown: true})
	}
	raw, err := json.Marshal(model.ZTAPIReferralCostAttestation{Version: 1, CatalogSHA256: fingerprint, VerifiedAt: now - 60, ExpiresAt: now + 3600,
		FinanceCapability: "referral-v1", PlatformFeeKnown: true, PlatformFeeEvidence: "local fixture", PriceGate: gate})
	require.NoError(t, err)
	file := filepath.Join(t.TempDir(), "attestation.json")
	require.NoError(t, os.WriteFile(file, raw, 0600))
	t.Setenv("ZTAPI_REFERRAL_COST_ATTESTATION_FILE", file)
}
