//go:build s89offline

package model

import (
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func TestS89P05MySQL(t *testing.T) {
	port, e := strconv.Atoi(os.Getenv("S89_LOCAL_PORT"))
	require.NoError(t, e)
	require.True(t, port > 1024 && port < 65536)
	pw := os.Getenv("S89_LOCAL_SECRET")
	require.True(t, len(pw) == 32)
	db, e := gorm.Open(mysql.Open(fmt.Sprintf("s89:%s@tcp(127.0.0.1:%d)/s89_test?parseTime=true&loc=UTC&timeout=4s", pw, port)), &gorm.Config{})
	require.NoError(t, e)
	pool, e := db.DB()
	require.NoError(t, e)
	defer pool.Close()
	pool.SetMaxOpenConns(16)
	pool.SetMaxIdleConns(16)
	var ver string
	require.NoError(t, db.Raw("SELECT VERSION()").Scan(&ver).Error)
	require.Contains(t, ver, "8.4.")
	var tables int64
	require.NoError(t, db.Raw("SELECT COUNT(*) FROM information_schema.tables WHERE table_schema=DATABASE()").Scan(&tables).Error)
	require.Zero(t, tables)
	old, oldLog, sq, my, pg := DB, LOG_DB, common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL
	defer func() {
		DB, LOG_DB, common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL = old, oldLog, sq, my, pg
		initCol()
	}()
	DB, LOG_DB = db, db
	common.UsingSQLite, common.UsingMySQL, common.UsingPostgreSQL = false, true, false
	initCol()
	require.NoError(t, migrateDB())
	require.NoError(t, migrateLOGDB())
	require.NoError(t, db.AutoMigrate(&ZTAPIRequestAttempt{}, &NanoGate{}, &NanoReceipt{}))
	var names []string
	require.NoError(t, db.Raw("SELECT index_name FROM information_schema.statistics WHERE table_schema=DATABASE() AND table_name='ztapi_request_attempts' AND column_name='upstream_request_id' AND seq_in_index=1 AND non_unique=1").Scan(&names).Error)
	require.NotEmpty(t, names)
	var dates int
	require.NoError(t, db.Raw("SELECT count(*) FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name='nano_receipts' AND data_type='datetime' AND datetime_precision=3").Scan(&dates).Error)
	require.Equal(t, 2, dates)
	const pub = "zt-nano-banana-2"
	require.False(t, NanoAvailable(db, pub))
	require.NoError(t, db.Create(&NanoGate{Public: pub}).Error)
	require.NoError(t, db.Create(&Channel{Id: 16, Name: "isolated", Type: 1}).Error)
	u := createBalanceLedgerTestUser(t, db, "s89sql", 500000)
	require.NoError(t, db.Create(&BalanceLedger{UserID: u.Id, Delta: 500000, BalanceAfter: 500000, SourceType: BalanceLedgerSourceAdmin, IdempotencyKey: "fixture-only", CreatedAt: time.Now().UTC()}).Error)
	tok := Token{UserId: u.Id, Status: 1, KeyHash: "synthetic", ExpiredTime: -1, RemainQuota: 500000}
	require.NoError(t, db.Create(&tok).Error)
	race := func(fn func() error) {
		ready := make(chan struct{}, 12)
		goNow := make(chan struct{})
		out := make(chan error, 12)
		for i := 0; i < 12; i++ {
			go func() { ready <- struct{}{}; <-goNow; out <- fn() }()
		}
		for i := 0; i < 12; i++ {
			<-ready
		}
		close(goNow)
		for i := 0; i < 12; i++ {
			require.NoError(t, <-out)
		}
	}
	ids := make(chan int, 12)
	race(func() error {
		return db.Transaction(func(tx *gorm.DB) error {
			var id int
			if e := tx.Raw("SELECT CONNECTION_ID(), SLEEP(0.25)").Row().Scan(&id, new(int)); e != nil {
				return e
			}
			ids <- id
			return nil
		})
	})
	unique := map[int]bool{}
	for i := 0; i < 12; i++ {
		unique[<-ids] = true
	}
	require.Len(t, unique, 12)
	for _, op := range []string{"ok", "refund"} {
		r, e := BeginZTAPIRequestSettlement(ZTAPIRequestSettlement{OperationID: op, RequestID: "req-" + op, UserID: u.Id, TokenID: tok.Id, PublicModel: pub, ReservedQuota: 40000, PriceSnapshotJSON: `{"PricePolicy":"qianxing_nano_square_v1","PublicName":"zt-nano-banana-2","SaleUSD":{"image_count":"0.08"},"AllowedChannelIDs":[16],"SourceModel":"nano-banana-2"}`})
		require.NoError(t, e)
		_, e = BeginZTAPIRequestAttempt(op, 16, "fixture", "images")
		require.NoError(t, e)
		id := "wire-" + op
		require.NoError(t, RecordZTAPIRequestAttemptResponse(op, 1, 16, 200, id))
		if op == "ok" {
			stage, e := StageNano(op, id, false)
			require.NoError(t, e)
			race(func() error { return FinishNano(stage, id) })
		} else {
			race(func() error { _, e := StageNano(op, id, true); return e })
			now := time.Now().Unix()
			race(func() error { return RecordNanoLoss(op, id, "nano-banana-2", "fixture", 101, 100000, now) })
		}
		assertZTAPISettlementBalances(t, db, *r, 460000, 460000)
	}
	var net int64
	require.NoError(t, db.Model(&BalanceLedger{}).Where("user_id=?", u.Id).Select("SUM(delta)").Scan(&net).Error)
	require.EqualValues(t, 460000, net)
	var n int64
	require.NoError(t, db.Model(&NanoReceipt{}).Where("state=? AND supplier_quota=100000", NanoLoss).Count(&n).Error)
	require.EqualValues(t, 1, n)
	require.False(t, NanoAvailable(db, pub))
	race(func() error { return db.Transaction(func(tx *gorm.DB) error { return nanoSample(tx, pub, false) }) })
	var g NanoGate
	require.NoError(t, db.Where("public=?", pub).Take(&g).Error)
	require.Len(t, g.Samples, 14)
	require.True(t, g.Paused)
	t.Logf("S89SQL version=%s connections=%d indexes=%v dates=%d wallet/ledger=%d token=460000 samples=%d", ver, len(unique), names, dates, net, len(g.Samples))
}
