package model

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func newAudit20261208bSQLiteDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:ztapi-audit-20261208b-%d?mode=memory&cache=shared", time.Now().UnixNano())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	require.NoError(t, registerBalanceLedgerImmutability(db))
	require.NoError(t, db.AutoMigrate(
		&User{},
		&Token{},
		&Channel{},
		&Log{},
		&TopUp{},
		&USDTTopUpOrder{},
		&USDTTopUpAmountLock{},
		&CNYTopUpOrder{},
		&BalanceLedger{},
		&ZTAPIRequestSettlement{},
		&ZTAPIRequestAttempt{},
		&ZTAPISettlementFinalizationIntent{},
		&ZTAPISettlementLogOutbox{},
		&ZTAPIChannelQuotaShard{},
	))
	return db
}

func TestSoftDeleteBlocksInFlightTopUpAndSettleUSDTTopUpCreditsSoftDeletedOwner(t *testing.T) {
	oldDB := DB
	oldSync := balanceLedgerCacheSync
	oldUnit := common.QuotaPerUnit
	t.Cleanup(func() {
		DB = oldDB
		balanceLedgerCacheSync = oldSync
		common.QuotaPerUnit = oldUnit
	})
	DB = newAudit20261208bSQLiteDB(t)
	balanceLedgerCacheSync = func(int) error { return nil }
	common.QuotaPerUnit = 500000

	u := User{Username: "usdt_softdel", Password: "pw", Status: common.UserStatusEnabled, Quota: 0, AffCode: "usdt1"}
	require.NoError(t, DB.Create(&u).Error)

	now := time.Unix(1796700000, 0).UTC()
	topUp := TopUp{
		UserId:          u.Id,
		Amount:          10,
		Money:           10.01,
		TradeNo:         "USDT-TEST-SOFTDEL-001",
		CreateTime:      now.Unix() - 60,
		PaymentProvider: PaymentProviderUSDTTRC20,
		Status:          common.TopUpStatusPending,
	}
	require.NoError(t, DB.Create(&topUp).Error)
	order := USDTTopUpOrder{
		TopUpID:          topUp.Id,
		UserID:           u.Id,
		TradeNo:          topUp.TradeNo,
		Network:          USDTTopUpNetworkTronMainnet,
		Asset:            USDTTopUpAssetUSDT,
		ContractAddress:  USDTTopUpContractAddress,
		ReceivingAddress: "TTestReceivingAddr111111111111111111",
		CreditUnits:      10,
		PayAmountMicros:  10_010_000,
		SuffixCents:      1,
		Status:           USDTTopUpStatusPending,
		ExpiresAt:        now.Unix() + 1800,
		CooldownUntil:    now.Unix() + 2400,
		CreatedAt:        now.Unix() - 60,
	}
	require.NoError(t, DB.Create(&order).Error)

	// 1. Soft-delete must be blocked while the USDT top-up order is still pending.
	require.ErrorIs(t, u.Delete(), ErrZTAPIAccountHasActiveTopUps)

	// 2. Even if an account was already soft-deleted prior to arrival of an on-chain transfer,
	// SettleUSDTTopUp must credit the account via Unscoped() rather than failing with ErrRecordNotFound.
	require.NoError(t, DB.Delete(&u).Error)
	var checkVisible User
	require.ErrorIs(t, DB.First(&checkVisible, u.Id).Error, gorm.ErrRecordNotFound)

	res, err := SettleUSDTTopUp(TRC20Transfer{
		TxID:             "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		ContractAddress:  USDTTopUpContractAddress,
		To:               order.ReceivingAddress,
		From:             "TSenderAddr1111111111111111111111111",
		AmountMicros:     order.PayAmountMicros,
		BlockTimestampMS: now.UnixMilli(),
	}, now)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.True(t, res.Applied)

	var settledUser User
	require.NoError(t, DB.Unscoped().First(&settledUser, u.Id).Error)
	// 10 U * 500000 = 5,000,000 + 5% bonus (250,000) = 5,250,000
	require.Equal(t, 5250000, settledUser.Quota)
}

func TestDispatched501NotImplementedReleasesAutomatically(t *testing.T) {
	oldDB := DB
	oldSync := balanceLedgerCacheSync
	t.Cleanup(func() {
		DB = oldDB
		balanceLedgerCacheSync = oldSync
	})
	DB = newAudit20261208bSQLiteDB(t)
	balanceLedgerCacheSync = func(int) error { return nil }

	u := User{Username: "u501", Password: "pw", Status: common.UserStatusEnabled, Quota: 10000, AffCode: "a501"}
	require.NoError(t, DB.Create(&u).Error)
	tok := Token{UserId: u.Id, Name: "t501", KeyHash: "h501", Status: common.TokenStatusEnabled, ExpiredTime: -1, UnlimitedQuota: true}
	require.NoError(t, DB.Create(&tok).Error)

	row, err := BeginZTAPIRequestSettlement(ZTAPIRequestSettlement{
		OperationID:       "op-501-release",
		RequestID:         "req-501-release",
		UserID:            u.Id,
		TokenID:           tok.Id,
		TokenUnlimited:    true,
		PublicModel:       "zt-qwen-max",
		PriceSnapshotJSON: `{"public_name":"zt-qwen-max"}`,
		ReservedQuota:     500,
	})
	require.NoError(t, err)
	_, err = BeginZTAPIRequestAttempt(row.OperationID, 8, "credhash501", "/v1/responses")
	require.NoError(t, err)
	require.NoError(t, RecordZTAPIRequestAttemptResponse(row.OperationID, 1, 8, http.StatusNotImplemented, "up-501"))

	released, err := ReleaseZTAPIDispatchedRejectedSettlement(row.OperationID)
	require.NoError(t, err)
	require.Equal(t, ZTAPISettlementReleased, released.Status)

	var afterUser User
	require.NoError(t, DB.First(&afterUser, u.Id).Error)
	require.Equal(t, 10000, afterUser.Quota)
}
