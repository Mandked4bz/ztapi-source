package router

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestZTAPIWorkbenchFirstPartyRouter(t *testing.T) {
	t.Setenv("ZTAPI_WORKBENCH_MARKET_HEALTH", "false")
	initializeRouterRelayTestColumnNames(t)
	require.NoError(t, i18n.Init())
	db := setupZTAPIAuthRouterTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Ability{}, &model.ZTAPIModelConfig{},
		&model.ZTAPIModelPriceSource{}, &model.ZTAPIModelPublicationSnapshot{}, &model.ZTAPIHealthState{}, &model.ZTAPIWorkbenchTask{},
		&model.BalanceLedger{}, &model.ZTAPIRequestSettlement{}, &model.ZTAPIRequestAttempt{}, &model.ZTAPISettlementFinalizationIntent{}))
	t.Cleanup(model.InvalidateZTAPIAliasCache)
	master := common.IsMasterNode
	common.IsMasterNode = false
	t.Cleanup(func() { common.IsMasterNode = master })
	t.Setenv("FRONTEND_BASE_URL", "https://frontend.invalid")
	seedZTAPIRouterUser(t, "workbench-pilot", "synthetic-password")
	seedZTAPIRouterUser(t, "workbench-other", "synthetic-password")
	var user model.User
	require.NoError(t, db.Where("username = ?", "workbench-pilot").Take(&user).Error)
	require.NoError(t, db.Model(&user).Updates(map[string]any{"group": "default", "quota": 265000}).Error)
	const gpt = "zt-gpt-5.5"
	const claude = "zt-claude-sonnet-5"
	pins := make([]WorkbenchAcceptanceModel, 0, 2)
	for i, pair := range [][2]string{{"gpt-5.5", gpt}, {"claude-sonnet-5", claude}, {"gpt-4.1", "zt-gpt-4.1"}} {
		channelID := 61 + i
		origin := "http://127.0.0.1:1"
		if i == 2 {
			origin = "https://api.openai.com" // Metadata only; this route is never dispatched.
		}
		channel := model.Channel{Id: channelID, Type: constant.ChannelTypeOpenAI, Status: common.ChannelStatusEnabled,
			Name: "fixture", Key: "synthetic", BaseURL: &origin, Models: pair[0], Group: "default"}
		require.NoError(t, db.Create(&channel).Error)
		require.NoError(t, db.Create(&model.Ability{Group: "default", Model: pair[0], ChannelId: channelID, Enabled: true}).Error)
		seedWorkbenchRouterPublicModel(t, db, channelID, pair[0], pair[1])
		if i < 2 {
			pub, err := model.GetZTAPIRuntimePublication(pair[1])
			require.NoError(t, err, "fixture publication %s", pair[1])
			pins = append(pins, WorkbenchAcceptanceModel{Model: pair[1], Version: pub.Version, SnapshotID: pub.SnapshotID,
				ChannelID: channelID, UpstreamOrigin: origin, CredentialSHA256: common.HashZTAPIKey(channel.Key)})
		}
	}
	const manifest = "/.well-known/ztapi-workbench"
	const directory = "/api/workbench/models"
	const keyRoute = "/api/workbench/keys"
	const budgetRoute = "/__workbench_budget/reserve"
	const configEnv = "ZTAPI_WORKBENCH_PILOT_CONFIG"
	path := filepath.Join(t.TempDir(), "pilot.json")
	config := WorkbenchAcceptanceConfig{TaskLimitQuota: 250000, UserIDs: []int{user.Id}, Models: pins}
	encoded, err := common.Marshal(config)
	require.NoError(t, err)
	build := func(configPath string) *gin.Engine {
		t.Helper()
		t.Setenv(configEnv, configPath)
		engine := gin.New()
		SetRouter(engine, ThemeAssets{})
		return engine
	}
	do := func(engine *gin.Engine, method, route, body, token string) (int, string) {
		t.Helper()
		if token != "" {
			token = "Bearer " + token
		}
		rec := performZTAPIRouterRequest(engine, method, route, body, token, "127.0.0.1:1100")
		return rec.Code, rec.Body.String()
	}
	checkDisabled := func(t *testing.T, engine *gin.Engine) {
		t.Helper()
		for _, route := range engine.Routes() {
			require.NotContains(t, []string{manifest, directory, keyRoute, budgetRoute}, route.Path)
		}
		status, _ := do(engine, "GET", "/api/status", "", "")
		require.Equal(t, http.StatusOK, status)
	}
	checkDisabled(t, build(""))
	require.NoError(t, os.WriteFile(path, []byte(`{"unknown":true}`), 0600))
	checkDisabled(t, build(path))
	for _, settings := range []string{"", `"read_only":false,`, `"dispatch_enabled":false,`,
		`"read_only":true,"dispatch_enabled":true,`, `"drain_only":true,"dispatch_enabled":true,`,
		`"read_only":true,"drain_only":true,`, `"dispatch_enabled":true,"dispatch_enabled":false,`} {
		payload := append([]byte("{"+settings), encoded[1:]...)
		require.NoError(t, os.WriteFile(path, payload, 0600))
		checkDisabled(t, build(path))
	}
	for _, binding := range []struct {
		origin string
		digest string
	}{
		{"", ""},
		{"", pins[0].CredentialSHA256},
		{pins[0].UpstreamOrigin, "not-a-digest"},
		{"http://upstream.invalid", pins[0].CredentialSHA256},
		{"https://upstream.invalid?unexpected=1", pins[0].CredentialSHA256},
	} {
		broken := config
		broken.Models = append([]WorkbenchAcceptanceModel(nil), pins...)
		broken.Models[0].UpstreamOrigin = binding.origin
		broken.Models[0].CredentialSHA256 = binding.digest
		data, err := common.Marshal(workbenchPilotConfig{WorkbenchAcceptanceConfig: broken, DispatchEnabled: true})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, data, 0600))
		checkDisabled(t, build(path))
	}
	dispatchConfig := append([]byte(`{"dispatch_enabled":true,`), encoded[1:]...)
	require.NoError(t, os.WriteFile(path, dispatchConfig, 0600))
	require.NoError(t, db.Migrator().DropTable(&model.ZTAPIWorkbenchTask{}))
	checkDisabled(t, build(path))
	require.NoError(t, db.AutoMigrate(&model.ZTAPIWorkbenchTask{}))
	t.Run("partial-settlement-migration", func(t *testing.T) {
		require.NoError(t, db.Migrator().DropColumn(&model.ZTAPIRequestSettlement{}, "WorkbenchBodySHA256"))
		t.Cleanup(func() {
			require.NoError(t, db.Migrator().AddColumn(&model.ZTAPIRequestSettlement{}, "WorkbenchBodySHA256"))
		})
		checkDisabled(t, build(path))
	})
	engine := build(path)
	code, body := do(engine, "GET", manifest, "", "")
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, body, `"account_routes":"workbench-v1"`)
	require.NotContains(t, body, `"mode":"acceptance"`)
	manifestResponse := performZTAPIRouterRequest(engine, "GET", manifest, "", "", "127.0.0.1:1100")
	require.Equal(t, "no-store", manifestResponse.Header().Get("Cache-Control"))
	login := func(name string) string {
		t.Helper()
		code, body := do(engine, "POST", "/api/auth/login", fmt.Sprintf(`{"username":%q,"password":"synthetic-password"}`, name), "")
		require.Equal(t, http.StatusOK, code, body)
		var result ztAPIRealRouterResponse
		require.NoError(t, common.Unmarshal([]byte(body), &result))
		require.NotEmpty(t, result.Data.AccessToken)
		return result.Data.AccessToken
	}
	access, other := login("workbench-pilot"), login("workbench-other")
	code, _ = do(engine, "GET", directory, "", "")
	require.Equal(t, http.StatusUnauthorized, code)
	code, _ = do(engine, "GET", directory, "", other)
	require.Equal(t, http.StatusForbidden, code)
	_, err = model.ListZTAPIPublicCatalog()
	require.NoError(t, err)
	var quotePasses atomic.Int32
	const countQuotePasses = "workbench_test:quote_passes"
	require.NoError(t, db.Callback().Row().After("gorm:row").Register(countQuotePasses, func(tx *gorm.DB) {
		if strings.Contains(tx.Statement.SQL.String(), "AS snapshot_price_policy") {
			quotePasses.Add(1)
		}
	}))
	t.Cleanup(func() { require.NoError(t, db.Callback().Row().Remove(countQuotePasses)) })
	code, body = do(engine, "GET", directory, "", access)
	require.Equal(t, http.StatusOK, code)
	require.EqualValues(t, 3, quotePasses.Load(), "one catalog read and one fresh validation per allowed model")
	for _, name := range []string{gpt, claude} {
		require.Contains(t, body, name)
	}
	require.Contains(t, body, `"project_tools":true`)
	for _, secret := range []string{"zt-gpt-4.1", "channel_id", "snapshot_id", "synthetic"} {
		require.NotContains(t, body, secret)
	}
	t.Run("market-health-is-not-account-permission", func(t *testing.T) {
		t.Setenv("ZTAPI_WORKBENCH_MARKET_HEALTH", "")
		marketEngine := build(path)
		code, _ := do(marketEngine, "GET", directory, "", access)
		require.Equal(t, http.StatusServiceUnavailable, code, "do not silently flatten a broken health store")
		require.NoError(t, db.AutoMigrate(&model.ZTAPIHealthEvent{}))
		pub, err := model.GetZTAPIRuntimePublication("zt-gpt-4.1")
		require.NoError(t, err)
		require.NoError(t, db.Exec("INSERT INTO ztapi_health_states (model_id, generation, completion_sequence, consecutive_failures, open, incident_id, updated_at) VALUES (?, 2, 1, 0, ?, 0, ?)",
			pub.ModelConfigID, false, time.Now().Unix()).Error)
		require.NoError(t, db.Create(&model.ZTAPIHealthEvent{ExecutionID: "synthetic-market-success", ModelID: pub.ModelConfigID,
			ConfigVersion: pub.Version, Generation: 2, PublicModel: pub.PublicName, Source: "real", Result: "success",
			Modality: "text", ChannelID: 63, CompletionSequence: 1, CompletedAt: time.Now().Unix()}).Error)
		code, body := do(marketEngine, "GET", directory, "", access)
		require.Equal(t, http.StatusOK, code)
		var result struct {
			Data    []string                         `json:"data"`
			Catalog []model.ZTAPIPublicCatalogItem   `json:"catalog"`
			Market  []model.ZTAPIWorkbenchMarketItem `json:"market"`
		}
		require.NoError(t, common.Unmarshal([]byte(body), &result))
		require.ElementsMatch(t, []string{gpt, claude}, result.Data)
		require.Len(t, result.Catalog, 2)
		require.Len(t, result.Market, 3)
		require.Contains(t, result.Market, model.ZTAPIWorkbenchMarketItem{ModelName: pub.PublicName, Modality: pub.Modality, Signal: "available", SupportsVision: pub.Modality == model.ZTAPIModalityText && common.ZTAPIRC70SupportsVision(pub.PublicName, pub.SourceModel)})
		for _, private := range []string{"channel_id", "snapshot_id", "synthetic-market-success"} {
			require.NotContains(t, body, private)
		}
		code, _ = do(marketEngine, "GET", directory, "", other)
		require.Equal(t, http.StatusForbidden, code)
	})
	policy := func(id string) string {
		return fmt.Sprintf(`{"name":%q,"status":1,"expired_time":%d,"remain_quota":2000,"unlimited_quota":false,"model_limits_enabled":true,"model_limits":%q,"group":"","cross_group_retry":false}`,
			"workbench-r37-"+uuid.NewString(), time.Now().Add(20*time.Minute).Unix(), id)
	}
	readOnlyConfig := append([]byte(`{"read_only":true,`), encoded[1:]...)
	require.NoError(t, os.WriteFile(path, readOnlyConfig, 0600))
	readOnly := build(path)
	code, body = do(readOnly, "GET", manifest, "", "")
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, body, `"dispatch":"locked"`)
	require.Contains(t, body, `"auth":"enabled"`)
	code, body = do(readOnly, "POST", "/api/auth/login", `{"username":"workbench-pilot","password":"synthetic-password"}`, "")
	require.Equal(t, http.StatusOK, code)
	var readOnlyLogin ztAPIRealRouterResponse
	require.NoError(t, common.Unmarshal([]byte(body), &readOnlyLogin))
	readAccess := readOnlyLogin.Data.AccessToken
	code, body = do(readOnly, "GET", "/api/workbench/self", "", readAccess)
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, body, `"quota":265000`)
	code, body = do(readOnly, "GET", directory, "", readAccess)
	require.Equal(t, http.StatusOK, code)
	for _, name := range []string{gpt, claude} {
		require.Contains(t, body, name)
	}
	require.Contains(t, body, `"project_tools":false`)
	require.NotContains(t, body, `"project_tools":true`)
	require.NotContains(t, body, "zt-gpt-4.1")
	code, _ = do(readOnly, "GET", directory, "", other)
	require.Equal(t, http.StatusForbidden, code)
	code, _ = do(readOnly, "POST", keyRoute, policy(gpt), readAccess)
	require.Equal(t, http.StatusServiceUnavailable, code)
	for _, route := range []string{budgetRoute, "/__workbench_budget/responses", "/__workbench_budget/release"} {
		code, _ = do(readOnly, "POST", route, "{}", readAccess)
		require.Equal(t, http.StatusServiceUnavailable, code)
	}
	t.Run("client-read-only", func(t *testing.T) {
		probePath := os.Getenv("R37_READONLY_ACCOUNT_PROBE")
		if probePath == "" {
			t.Skip("requires the desktop read-only account fixture")
		}
		api := httptest.NewServer(readOnly)
		t.Cleanup(api.Close)
		ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		node := "node"
		if app := os.Getenv("R37_QA_APP_ROOT"); app != "" && runtime.GOOS == "windows" {
			node = filepath.Join(app, "bin", "runtime", "node.exe")
		}
		probe := exec.CommandContext(ctx, node, probePath)
		probe.Env = append(probe.Environ(), "R37_READONLY_LOOPBACK="+api.URL, "NODE_OPTIONS=")
		output, err := probe.CombinedOutput()
		require.NoError(t, err, "%s", output)
		require.Equal(t, "R37_READONLY_PACKAGED_ACCOUNT_OK", strings.TrimSpace(string(output)))
	})
	for _, table := range []any{&model.Token{}, &model.ZTAPIRequestSettlement{}, &model.BalanceLedger{}} {
		var rows int64
		require.NoError(t, db.Model(table).Count(&rows).Error)
		require.Zero(t, rows)
	}
	code, _ = do(engine, "POST", keyRoute, policy(gpt), other)
	require.Equal(t, http.StatusForbidden, code)
	code, _ = do(engine, "POST", keyRoute, policy("zt-gpt-4.1"), access)
	require.Equal(t, http.StatusForbidden, code)
	code, _ = do(engine, "POST", keyRoute, strings.Replace(policy(gpt), "workbench-r37-", "rc39-hd-", 1), access)
	require.Equal(t, http.StatusForbidden, code, "a metering prefix cannot bypass the published Task Key contract")
	var rejectedKeys int64
	require.NoError(t, db.Model(&model.Token{}).Count(&rejectedKeys).Error)
	require.Zero(t, rejectedKeys)
	_, err = model.ListZTAPIPublicCatalog()
	require.NoError(t, err)
	quotePasses.Store(0)
	code, body = do(engine, "POST", keyRoute, policy(gpt), access)
	require.Equal(t, http.StatusOK, code, body)
	require.EqualValues(t, 2, quotePasses.Load(), "one workbench model check and one generic key restriction check")
	var issued struct {
		Data struct {
			ID  int
			Key string
		}
	}
	require.NoError(t, common.Unmarshal([]byte(body), &issued))
	require.True(t, common.IsValidZTAPIWorkbenchKey(issued.Data.Key))
	keyPath := fmt.Sprintf("%s/%d", keyRoute, issued.Data.ID)
	code, _ = do(engine, "GET", keyPath, "", other)
	require.Equal(t, http.StatusForbidden, code)
	code, _ = do(engine, "GET", keyPath, "", access)
	require.Equal(t, http.StatusOK, code)
	code, _ = do(engine, "POST", "/v1/responses", "{}", issued.Data.Key)
	require.Equal(t, http.StatusForbidden, code)
	code, _ = do(engine, "POST", budgetRoute, "{}", issued.Data.Key)
	require.Equal(t, http.StatusBadRequest, code)
	task, unused, dispatched := uuid.NewString(), uuid.NewString(), uuid.NewString()
	reserve := func(hold string) error {
		_, err := model.BeginZTAPIWorkbenchBatch(task, config.TaskLimitQuota, []model.ZTAPIWorkbenchLeg{{
			Stage: "main", Native: &model.ZTAPIWorkbenchNativeBounds{BodySHA256: common.HashZTAPIKey("fixture"), OutboundBytes: 1024, MaxOutput: 64},
			Settlement: model.ZTAPIRequestSettlement{OperationID: hold, RequestID: hold, UserID: user.Id, TokenID: issued.Data.ID,
				PublicModel: gpt, PriceSnapshotJSON: "{}", ReservedQuota: 100},
		}})
		return err
	}
	for _, hold := range []string{unused, dispatched} {
		require.NoError(t, reserve(hold))
	}
	credential := pins[0].CredentialSHA256
	_, err = model.ClaimZTAPIWorkbenchNativeAttempt(task, user.Id, issued.Data.ID, dispatched, pins[0].ChannelID, credential, "/v1/responses")
	require.NoError(t, err)
	drainConfig := append([]byte(`{"drain_only":true,`), encoded[1:]...)
	require.NoError(t, os.WriteFile(path, drainConfig, 0600))
	drain := build(path)
	code, body = do(drain, "GET", manifest, "", "")
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, body, `"dispatch":"locked"`)
	code, _ = do(drain, "POST", keyRoute, policy(gpt), access)
	require.Equal(t, http.StatusServiceUnavailable, code)
	code, body = do(drain, "GET", directory, "", access)
	require.Equal(t, http.StatusOK, code)
	require.JSONEq(t, `{"success":true,"data":[],"catalog":[]}`, body)
	code, _ = do(drain, "GET", "/api/status", "", "")
	require.Equal(t, http.StatusOK, code)
	for _, route := range []string{budgetRoute, "/__workbench_budget/responses"} {
		code, _ = do(drain, "POST", route, "{}", issued.Data.Key)
		require.Equal(t, http.StatusServiceUnavailable, code)
	}
	release := func(hold, key string) int {
		code, _ := do(drain, "POST", "/__workbench_budget/release", fmt.Sprintf(`{"task":%q,"hold":%q}`, task, hold), key)
		return code
	}
	require.Equal(t, http.StatusUnauthorized, release(unused, ""))
	require.Equal(t, http.StatusConflict, release(dispatched, issued.Data.Key))
	require.Equal(t, http.StatusOK, release(unused, issued.Data.Key))
	require.Equal(t, http.StatusOK, release(unused, issued.Data.Key))
	var account model.User
	require.NoError(t, db.First(&account, user.Id).Error)
	require.Equal(t, 264900, account.Quota)
	var ledger []model.BalanceLedger
	require.NoError(t, db.Where("request_id = ?", unused).Order("id").Find(&ledger).Error)
	require.Len(t, ledger, 2)
	require.Equal(t, model.BalanceLedgerSourceUsageReservation, ledger[0].SourceType)
	require.Equal(t, model.BalanceLedgerSourceBillingRefund, ledger[1].SourceType)
	var held model.ZTAPIRequestSettlement
	require.NoError(t, db.Where("operation_id = ?", dispatched).Take(&held).Error)
	require.True(t, held.Dispatched)
	require.Equal(t, model.ZTAPISettlementReserved, held.Status)
	require.NoError(t, db.Model(&model.ZTAPIModelConfig{}).Where("public_name = ?", gpt).Update("version", pins[0].Version+1).Error)
	model.InvalidateZTAPIAliasCache()
	code, body = do(engine, "GET", directory, "", access)
	require.Equal(t, http.StatusOK, code)
	require.NotContains(t, body, gpt)
	code, _ = do(engine, "POST", budgetRoute, "{}", issued.Data.Key)
	require.Equal(t, http.StatusForbidden, code)
	cancelled, waiting := uuid.NewString(), uuid.NewString()
	require.NoError(t, reserve(cancelled))
	require.NoError(t, reserve(waiting))
	_, err = model.ClaimZTAPIWorkbenchNativeAttempt(task, user.Id, issued.Data.ID, cancelled, pins[0].ChannelID, credential, "/v1/responses")
	require.NoError(t, err)
	for _, op := range []string{cancelled, waiting} {
		var bound model.ZTAPIRequestSettlement
		require.NoError(t, db.Where("operation_id = ?", op).Take(&bound).Error)
		digest := bound.WorkbenchBodySHA256
		if op == waiting {
			digest = common.HashZTAPIKey("different wire")
		}
		_, err = model.ReleaseZTAPIWorkbenchBeforeAttempt(op, task, user.Id, issued.Data.ID, digest)
		require.ErrorIs(t, err, model.ErrZTAPISettlementConflict)
	}
	var otherUser model.User
	require.NoError(t, db.Where("username = ?", "workbench-other").Take(&otherUser).Error)
	otherKey := model.Token{UserId: otherUser.Id, KeyHash: common.HashZTAPIKey("other-task"), WorkbenchOnly: true}
	ordinary := model.Token{UserId: user.Id, KeyHash: common.HashZTAPIKey("ordinary-token")}
	require.NoError(t, db.Create(&otherKey).Error)
	require.NoError(t, db.Create(&ordinary).Error)
	for _, id := range []int{otherKey.Id, ordinary.Id, ordinary.Id + 100} {
		code, _ = do(drain, "DELETE", fmt.Sprintf("%s/%d", keyRoute, id), "", access)
		require.Equal(t, http.StatusForbidden, code)
	}
	code, _ = do(drain, "DELETE", keyPath, "", other)
	require.Equal(t, http.StatusForbidden, code)
	for _, id := range []int{otherKey.Id, ordinary.Id} {
		var unchanged model.Token
		require.NoError(t, db.First(&unchanged, id).Error)
		require.Equal(t, common.TokenStatusEnabled, unchanged.Status)
	}
	for i := 0; i < 2; i++ {
		code, body = do(drain, "DELETE", keyPath, "", access)
		require.Equal(t, http.StatusOK, code, body)
		require.Contains(t, body, `"success":true`)
	}
	for op, want := range map[string]string{waiting: model.ZTAPISettlementReleased, dispatched: model.ZTAPISettlementReserved, cancelled: model.ZTAPISettlementReserved} {
		var frozen model.ZTAPIRequestSettlement
		require.NoError(t, db.Where("operation_id = ?", op).Take(&frozen).Error)
		require.Equal(t, want, frozen.Status)
	}
	code, _ = do(engine, "DELETE", fmt.Sprintf("/api/token/%d", ordinary.Id), "", access)
	require.Equal(t, http.StatusOK, code)
	require.ErrorIs(t, db.First(&model.Token{}, ordinary.Id).Error, gorm.ErrRecordNotFound)
	legacy := model.Token{UserId: user.Id, KeyHash: common.HashZTAPIKey("legacy-task"), WorkbenchOnly: true}
	require.NoError(t, db.Create(&legacy).Error)
	require.NoError(t, db.Delete(&legacy).Error)
	code, body = do(drain, "DELETE", fmt.Sprintf("%s/%d", keyRoute, legacy.Id), "", access)
	require.Equal(t, http.StatusOK, code)
	require.Contains(t, body, `"success":true`)
	slots, err := model.CountUserTokenSlots(user.Id)
	require.NoError(t, err)
	require.Zero(t, slots, "retained billing rows must not consume issuance slots")
	code, _ = do(engine, "POST", budgetRoute, "{}", issued.Data.Key)
	require.Equal(t, http.StatusUnauthorized, code)
	require.ErrorIs(t, reserve(uuid.NewString()), model.ErrZTAPISettlementInvalid, "stale auth must not permit new holds")
	_, err = model.ClaimZTAPIWorkbenchNativeAttempt(task, user.Id, issued.Data.ID, waiting, pins[0].ChannelID, credential, "/v1/responses")
	require.ErrorIs(t, err, model.ErrZTAPISettlementConflict)
	require.NoError(t, model.RecordZTAPIRequestAttemptResponse(dispatched, 1, pins[0].ChannelID, http.StatusOK, "fixture-settled"))
	require.NoError(t, model.RecordZTAPIRequestAttemptResponse(cancelled, 1, pins[0].ChannelID, http.StatusTooManyRequests, "fixture-rejected"))
	usage := `{"input":40}`
	dimensions := `[{"dimension":"input_tokens","units":"40","unit_quota":"1","charged_quota":40}]`
	for i := 0; i < 2; i++ {
		final, err := model.FinalizeZTAPIRequestSettlement(dispatched, 40, usage, dimensions)
		require.NoError(t, err)
		require.Equal(t, model.ZTAPISettlementSettled, final.Status)
		require.EqualValues(t, 40, final.TokenChargedQuota)
		rejected, err := model.ReleaseZTAPIDispatchedRejectedSettlement(cancelled)
		require.NoError(t, err)
		require.Equal(t, model.ZTAPISettlementReleased, rejected.Status)
		_, err = model.ReleaseZTAPIRequestSettlement(waiting)
		require.NoError(t, err)
	}
	for op, want := range map[string]int64{dispatched: 60, cancelled: 100, waiting: 100} {
		var entries []model.BalanceLedger
		require.NoError(t, db.Where("request_id = ?", op).Order("id").Find(&entries).Error)
		require.Len(t, entries, 2)
		require.EqualValues(t, -100, entries[0].Delta)
		require.Equal(t, want, entries[1].Delta)
		require.Equal(t, user.Id, entries[1].UserID)
	}
	require.NoError(t, db.First(&account, user.Id).Error)
	require.Equal(t, 264960, account.Quota)
	var revoked model.Token
	require.NoError(t, db.First(&revoked, issued.Data.ID).Error, "frozen refunds require a live token row")
	require.Equal(t, common.TokenStatusDisabled, revoked.Status)
	require.Equal(t, 1960, revoked.RemainQuota)
	require.Equal(t, 40, revoked.UsedQuota)
	// A legacy auth request may have read the key before revoke and then mark
	// its old quota exhausted. It must not overwrite the revocation.
	stale := revoked
	stale.Status = common.TokenStatusExhausted
	require.NoError(t, stale.SelectUpdate())
	require.NoError(t, db.First(&revoked, issued.Data.ID).Error)
	require.Equal(t, common.TokenStatusDisabled, revoked.Status)

	require.NoError(t, model.MigrateZTAPISupplierRefund(db))
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
		_, err := model.RecordZTAPISupplierRefundChargeTx(tx, model.ZTAPISupplierRefundCharge{
			RequestID: dispatched, Attempt: 1, ChannelID: pins[0].ChannelID, CredentialVersion: credential, UpstreamRequestID: "fixture-settled",
		})
		return err
	}))
	refund, err := model.SubmitZTAPISupplierRefund(model.ZTAPISupplierRefundSubmission{
		Source: "fixture", ProofID: "refund-1", RequestID: dispatched, UserID: user.Id, Attempt: 1,
		ChannelID: pins[0].ChannelID, CredentialVersion: credential, UpstreamRequestID: "fixture-settled",
		Mode: "full", EvidenceReference: "fixture-statement:1",
	})
	require.NoError(t, err)
	require.NoError(t, db.Model(&otherUser).Update("role", common.RoleAdminUser).Error)
	require.NoError(t, model.ApproveZTAPISupplierRefund(refund.ID, otherKey.UserId, "fixture-review:1"))
	for i := 0; i < 2; i++ {
		require.NoError(t, model.ProcessZTAPISupplierRefund(refund.ID))
	}
	require.NoError(t, db.First(&revoked, issued.Data.ID).Error)
	require.Equal(t, common.TokenStatusDisabled, revoked.Status)
	require.Equal(t, 2000, revoked.RemainQuota)
	require.Zero(t, revoked.UsedQuota)
	require.NoError(t, db.First(&account, user.Id).Error)
	require.Equal(t, 265000, account.Quota)
	var refunded []model.BalanceLedger
	require.NoError(t, db.Where("request_id = ? AND source_type = ?", dispatched, model.BalanceLedgerSourceSupplierRefund).Find(&refunded).Error)
	require.Len(t, refunded, 1)
	require.EqualValues(t, 40, refunded[0].Delta)
	checkDisabled(t, build(""))
}
