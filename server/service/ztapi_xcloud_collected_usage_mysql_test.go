package service

import (
	"context"
	"encoding/base64"
	"net"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/require"
	gormmysql "gorm.io/driver/mysql"
	"gorm.io/gorm"
)

// Commercial prices only, from the verified 613/1-token Sonnet receipt.
const collectedSonnetFrozen = `{"guard_snapshot_id":1651,"PricePolicy":"xcloud_token_quota_guard_v1","PublicationID":128,"Version":12,"PublicName":"zt-claude-sonnet-5.5","SourceModel":"claude-sonnet-5-5","Modality":"text","PriceSourceID":1906,"PriceSourceVersion":3,"sale_multiplier":"1.0000000000","BillingDimensions":["cache_read","cache_write_1h","cache_write_5m","input_tokens","output_tokens"],"SaleUSD":{"cache_read":"0.0637000000","cache_write_1h":"2.5455000000","cache_write_5m":"1.5910000000","input_tokens":"1.2728000000","output_tokens":"1.2728000000"},"TokenPriceRulesJSON":"[{\"conditions\":[],\"sale\":{\"cache_read\":\"0.0637000000\",\"cache_write_1h\":\"2.5455000000\",\"cache_write_5m\":\"1.5910000000\",\"input_tokens\":\"1.2728000000\",\"output_tokens\":\"1.2728000000\"},\"retail_basis_id\":1896}]","AllowedGroups":["default"],"AllowedChannelIDs":[4],"AuthorizedGroup":"default"}`

func TestZTAPICollectedXcloudFrozenGuardQuote(t *testing.T) {
	parent, sub := attemptBillingPriceFixture(t)
	parent.PublicModel = "zt-claude-sonnet-5.5"
	parent.PriceSnapshotJSON = collectedSonnetFrozen
	parent.Status = model.ZTAPISettlementPending
	sub.ChannelID = 4
	sub.UsageSemantic = "anthropic"
	sub.Usage = []model.ZTAPIAttemptBillingQuantity{{Dimension: "input_tokens", Quantity: 613}, {Dimension: "output_tokens", Quantity: 1}}
	got, err := PriceZTAPIAttemptBilling(parent, sub)
	require.NoError(t, err)
	require.Equal(t, 391, got.ConsumeLog.Quota)
}

func TestZTAPICollectedXcloudRealMySQL(t *testing.T) {
	dsn := os.Getenv("ZTAPI_COMMERCIAL_MYSQL_TEST_DSN")
	if dsn == "" {
		if os.Getenv("ZTAPI_REQUIRE_COMMERCIAL_MYSQL") == "true" {
			t.Fatal("dedicated commercial MySQL fixture required")
		}
		t.Skip("local MySQL fixture absent")
	}
	cfg, err := mysqldriver.ParseDSN(dsn)
	require.NoError(t, err)
	host, _, err := net.SplitHostPort(cfg.Addr)
	require.NoError(t, err)
	require.Equal(t, "tcp", cfg.Net)
	require.Equal(t, "ztapi_commercial_test", cfg.DBName)
	require.Contains(t, []string{"localhost", "127.0.0.1", "::1"}, host)
	cfg.ParseTime = true
	cfg.MultiStatements = false
	db, err := gorm.Open(gormmysql.Open(cfg.FormatDSN()), &gorm.Config{})
	require.NoError(t, err)
	sql, err := db.DB()
	require.NoError(t, err)
	oldDB, oldRedis, oldQuota := model.DB, common.RedisEnabled, common.QuotaPerUnit
	model.DB = db
	common.RedisEnabled = false
	common.QuotaPerUnit = 500000
	t.Cleanup(func() {
		model.DB = oldDB
		common.RedisEnabled = oldRedis
		common.QuotaPerUnit = oldQuota
		_ = sql.Close()
	})
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}, &model.Channel{}, &model.BalanceLedger{}, &model.ZTAPIRequestSettlement{}, &model.ZTAPIRequestAttempt{}, &model.ZTAPISettlementFinalizationIntent{}, &model.ZTAPIPendingResolution{}, &model.ZTAPIAttemptBillingReview{}, &model.ZTAPIAttemptBillingProof{}, &model.ZTAPIAttemptBillingApproval{}, &model.ZTAPISettlementLogReceipt{}, &model.Log{}))
	require.NoError(t, model.MigrateZTAPIAttemptBilling(db))
	require.NoError(t, model.MigrateZTAPISettlementLogOutbox(db))
	require.NoError(t, model.MigrateZTAPIXcloudSampleMargin(db))
	var channel model.Channel
	if err = db.First(&channel, 4).Error; err != nil {
		require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		require.NoError(t, db.Create(&model.Channel{Id: 4, Name: "sample-guard", Type: 1, Status: 1}).Error)
	}
	u := model.User{Username: "xcloud-proof-" + common.GetUUID()[:8], Password: "fixture", Status: common.UserStatusEnabled, Quota: 10000, Group: "default"}
	require.NoError(t, db.Create(&u).Error)
	token := model.Token{UserId: u.Id, KeyHash: common.HashZTAPIKey(common.GetUUID()), RemainQuota: 10000, Status: common.TokenStatusEnabled, ExpiredTime: -1}
	require.NoError(t, db.Create(&token).Error)
	wire := "supplier-" + common.GetUUID()
	cred := common.HashZTAPIKey("fixture-" + wire)
	require.NoError(t, model.ObserveXcloudSamplePoll(db, "claude-sonnet-5-5", 4, cred, time.Now()))
	row, err := model.BeginZTAPIRequestSettlement(model.ZTAPIRequestSettlement{OperationID: common.GetUUID(), RequestID: common.GetUUID(), UserID: u.Id, TokenID: token.Id, PublicModel: "zt-claude-sonnet-5.5", PriceSnapshotJSON: collectedSonnetFrozen, ReservedQuota: 2925})
	require.NoError(t, err)
	_, err = model.BeginZTAPIRequestAttempt(row.OperationID, 4, cred, "/v1/messages")
	require.NoError(t, err)
	require.NoError(t, model.RecordZTAPIRequestAttemptResponse(row.OperationID, 1, 4, 200, wire))
	require.NoError(t, model.RecordXcloudSampleWireID(db, row.ID, 4, cred, wire))
	row, err = model.PendZTAPIRequestSettlement(row.OperationID, `{"ztapi_metering_evidence":{"version":1,"downstream_write_state":"disconnected","downstream_bytes_written":1067,"needs_supplier_statement":true,"usage_observations":0}}`, model.ZTAPIMissingUpstreamBillingUnconfirmed)
	require.NoError(t, err)
	bill := model.XcloudSampleDebit{BillID: common.HashZTAPIKey("xcloud/token-debit/v1\x00" + cred + "\x00" + wire), UpstreamRequestID: wire, CredentialSHA256: cred, SourceModel: "claude-sonnet-5-5", Group: "claude-max", CashMicroU: 614, EvidenceSHA256: common.HashZTAPIKey("verified-fixture-receipt")}
	stamp := time.Now()
	other := map[string]any{"usage_semantic": "anthropic", "cache_tokens": 0, "cache_creation_tokens": 0, "billing_mode": "tiered_expr", "billing_source": "wallet", "billing_unit": "token", "matched_tier": "long_context", "group_ratio": 1, "user_group_ratio": -1, "expr_b64": base64.StdEncoding.EncodeToString([]byte(`tier("long_context", p * 2 + c * 2 + cr * 0.1 + cc * 2.5 + cc1h * 4)`))}
	raw, err := common.Marshal(map[string]any{"type": 2, "request_id": wire, "model_name": bill.SourceModel, "group": bill.Group, "quota": 614, "created_at": stamp.Unix(), "prompt_tokens": 613, "completion_tokens": 1, "other": other})
	require.NoError(t, err)
	usage, ok := model.ParseXcloudCollectedUsage(raw, bill)
	require.True(t, ok)
	require.NoError(t, model.RecordXcloudSampleDebitWithUsage(db, bill, usage))
	resolved, err := model.FinalizeZTAPICollectedXcloudBilling(context.Background(), row.ID, bill.BillID, stamp.Add(10*time.Second), PriceZTAPIAttemptBilling)
	require.NoError(t, err)
	require.EqualValues(t, 391, resolved.ChargedQuota)
	require.Equal(t, model.ZTAPISettlementSettled, resolved.Status)
	var ledger model.BalanceLedger
	require.NoError(t, db.Take(&ledger, resolved.LastLedgerID).Error)
	require.EqualValues(t, 2534, ledger.Delta)
	require.EqualValues(t, 9609, ledger.BalanceAfter)
	require.NoError(t, db.First(&u, u.Id).Error)
	require.EqualValues(t, ledger.BalanceAfter, u.Quota)
	require.False(t, resolved.CacheSyncPending)
	var sample string
	require.NoError(t, db.Table("ztapi_xcloud_sample_requests").Where("settlement_id = ?", row.ID).Pluck("status", &sample).Error)
	require.Equal(t, "pass", sample)
}
