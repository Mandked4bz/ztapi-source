package openai

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestS7011SonnetLengthSettlesUnchangedHold(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:s7011_sonnet?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	oldDB, oldLog, oldSQLite, oldRedis, oldUnit := model.DB, model.LOG_DB, common.UsingSQLite, common.RedisEnabled, common.QuotaPerUnit
	model.DB, model.LOG_DB, common.UsingSQLite, common.RedisEnabled, common.QuotaPerUnit = db, db, true, false, 500000
	t.Cleanup(func() {
		model.DB, model.LOG_DB, common.UsingSQLite, common.RedisEnabled, common.QuotaPerUnit = oldDB, oldLog, oldSQLite, oldRedis, oldUnit
		_ = sqlDB.Close()
	})
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.BalanceLedger{}, &model.Channel{}, &model.Log{}, &model.ZTAPIRequestSettlement{}, &model.ZTAPISettlementFinalizationIntent{}, &model.ZTAPIRequestAttempt{}, &model.ZTAPISettlementLogReceipt{}))
	require.NoError(t, model.MigrateZTAPISupplierRefund(db))
	require.NoError(t, model.MigrateZTAPISettlementLogOutbox(db))
	require.NoError(t, model.MigrateZTAPIXcloudSampleMargin(db))
	user := model.User{Username: "sonnet-length-fixture", Quota: 10000, Role: common.RoleCommonUser, Status: common.UserStatusEnabled}
	require.NoError(t, db.Create(&user).Error)
	token := model.Token{UserId: user.Id, KeyHash: "fixture", RemainQuota: 10000, Status: common.TokenStatusEnabled, ExpiredTime: -1}
	require.NoError(t, db.Create(&token).Error)
	require.NoError(t, db.Create(&model.Channel{Id: 4, Name: "offline simulated supplier", Status: common.ChannelStatusEnabled}).Error)
	const credential = "offline-fixture-only"
	require.NoError(t, model.ObserveXcloudSamplePoll(db, "claude-sonnet-5-5", 4, fmt.Sprintf("%x", sha256.Sum256([]byte(credential))), time.Now().Add(-time.Second)))
	c, rec, info := usageRegressionContext(types.RelayFormatOpenAI, true)
	c.Request.URL.Path = "/v1/responses"
	info.OriginModelName, info.RequestId, info.UserId, info.TokenId = "zt-claude-sonnet-5.5", "s7011-fixture", user.Id, token.Id
	info.UsingGroup, info.RequireDeliverableOutput = "default", true
	info.ChannelMeta = &rc.ChannelMeta{ChannelId: 4, UpstreamModelName: "claude-sonnet-5-5", ApiKey: credential}
	// Frozen shape from snapshot 1651; the entry reservation is unchanged.
	info.ZTAPIPublicationSnapshot = &rc.ZTAPIPublicationSnapshot{
		GuardSnapshotID: 1651, PublicationID: 128, Version: 3, PricePolicy: types.ZTAPITokenQuotaGuardPolicyV1,
		PublicName: info.OriginModelName, SourceModel: "claude-sonnet-5-5", Modality: "text", PriceSourceID: 1906, PriceSourceVersion: 2, SaleMultiplier: "1",
		AllowedChannelIDs: []int{4}, AllowedGroups: []string{"default"}, AuthorizedGroup: "default",
		BillingDimensions:   []string{"input_tokens", "output_tokens", "cache_read", "cache_write_5m", "cache_write_1h"},
		SaleUSD:             map[string]string{"cache_read": "0.0637000000", "cache_write_1h": "2.5455000000", "cache_write_5m": "1.5910000000", "input_tokens": "1.2728000000", "output_tokens": "1.2728000000"},
		TokenPriceRulesJSON: `[{"conditions":[],"sale":{"cache_read":"0.0637000000","cache_write_1h":"2.5455000000","cache_write_5m":"1.5910000000","input_tokens":"1.2728000000","output_tokens":"1.2728000000"},"retail_basis_id":1896}]`,
	}
	require.Nil(t, service.PreConsumeBilling(c, 2925, info))
	require.NoError(t, service.BeginZTAPIBillingAttempt(info, "/v1/chat/completions"))
	resp := &http.Response{StatusCode: 200, Header: http.Header{common.RequestIdKey: []string{"fixture-s7011-wire"}}, Body: io.NopCloser(strings.NewReader("data: {\"id\":\"chatcmpl-s7011\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"length\"}],\"usage\":{\"prompt_tokens\":613,\"completion_tokens\":4096,\"total_tokens\":4709}}\n\ndata: [DONE]\n\n"))}
	require.NoError(t, service.ObserveZTAPIBillingResponse(info, resp))
	usage, apiErr := OaiChatToResponsesStreamHandler(c, info, resp, nil)
	require.Nil(t, apiErr)
	require.NotNil(t, usage)
	require.Contains(t, rec.Body.String(), `"response.incomplete"`)
	service.PostTextConsumeQuota(c, info, usage, nil)
	require.NoError(t, service.FinishZTAPIBilling(c, info))
	var row model.ZTAPIRequestSettlement
	require.NoError(t, db.Where("request_id = ?", info.RequestId).Take(&row).Error)
	require.Equal(t, model.ZTAPISettlementSettled, row.Status)
	require.EqualValues(t, 2925, row.ReservedQuota)
	require.EqualValues(t, 2997, row.ChargedQuota)
	require.NoError(t, db.First(&user, user.Id).Error)
	require.EqualValues(t, 7003, user.Quota)
	require.EqualValues(t, 2997, user.UsedQuota)
	require.EqualValues(t, 1, user.RequestCount)
	var tail model.BalanceLedger
	require.NoError(t, db.Where("user_id = ?", user.Id).Order("id DESC").Take(&tail).Error)
	require.EqualValues(t, -72, tail.Delta)
	require.EqualValues(t, user.Quota, tail.BalanceAfter)
	require.NoError(t, service.FinishZTAPIBilling(c, info))
	var count int64
	require.NoError(t, db.Model(&model.ZTAPIRequestSettlement{}).Where("status = ?", model.ZTAPISettlementPending).Count(&count).Error)
	require.Zero(t, count)
	require.NoError(t, db.Model(&model.Log{}).Where("request_id = ? AND type = ?", info.RequestId, model.LogTypeConsume).Count(&count).Error)
	require.EqualValues(t, 1, count)
}
