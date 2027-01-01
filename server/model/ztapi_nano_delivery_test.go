package model

import (
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestS89NanoTransaction(t *testing.T) {
	for _, mode := range []string{"delivered", "failed", "crash", "rollback"} {
		t.Run(mode, func(t *testing.T) {
			setupBalanceLedgerTestDB(t)
			file := filepath.Join(t.TempDir(), "nano.db")
			db, err := gorm.Open(sqlite.Open(file), &gorm.Config{})
			require.NoError(t, err)
			sql, _ := db.DB()
			sql.SetMaxOpenConns(1)
			t.Cleanup(func() { sql.Close() })
			DB = db
			require.NoError(t, db.AutoMigrate(&User{}, &Token{}, &BalanceLedger{}, &ZTAPIRequestSettlement{}, &ZTAPIRequestAttempt{}, &ZTAPISettlementFinalizationIntent{}, &Channel{}, &NanoReceipt{}, &NanoGate{}))
			require.NoError(t, registerBalanceLedgerImmutability(db))
			require.NoError(t, MigrateZTAPISupplierRefund(db))
			require.NoError(t, MigrateZTAPIAttemptBilling(db))
			require.NoError(t, MigrateZTAPISettlementLogOutbox(db))
			u := createBalanceLedgerTestUser(t, db, "nano-fixture", 50000)
			tok := Token{UserId: u.Id, Status: 1, KeyHash: "synthetic", ExpiredTime: -1, RemainQuota: 50000}
			require.NoError(t, db.Create(&tok).Error)
			const pub = "zt-nano-banana-2"
			if mode != "rollback" {
				require.NoError(t, db.Create(&NanoGate{Public: pub}).Error)
			}
			require.NoError(t, db.Create(&Channel{Id: 16}).Error)
			row, err := BeginZTAPIRequestSettlement(ZTAPIRequestSettlement{OperationID: "op", RequestID: "rq", UserID: u.Id, TokenID: tok.Id, PublicModel: pub, ReservedQuota: 40000, PriceSnapshotJSON: `{"PricePolicy":"qianxing_nano_square_v1","PublicName":"zt-nano-banana-2","SaleUSD":{"image_count":"0.08"},"AllowedChannelIDs":[16],"SourceModel":"nano-banana-2"}`})
			require.NoError(t, err)
			_, err = BeginZTAPIRequestAttempt("op", 16, "fixture", "images")
			require.NoError(t, err)
			require.NoError(t, RecordZTAPIRequestAttemptResponse("op", 1, 16, 200, "wire-nano"))
			assertZTAPISettlementBalances(t, db, *row, 10000, 10000)
			_, err = StageNano("op", "other-id", true)
			require.Error(t, err)
			race := func(fn func() error) {
				ch := make(chan error, 12)
				for i := 0; i < 12; i++ {
					go func() { ch <- fn() }()
				}
				for i := 0; i < 12; i++ {
					require.NoError(t, <-ch)
				}
			}
			at := time.Now().Unix()
			want := 10000
			switch mode {
			case "delivered", "crash":
				pending, e := StageNano("op", "wire-nano", false)
				require.NoError(t, e)
				require.Equal(t, ZTAPISettlementPending, pending.Status)
				_, e = StageNano("op", "wire-nano", true)
				require.Error(t, e)
				if mode == "delivered" {
					race(func() error { return FinishNano(pending, "wire-nano") })
				}
			case "failed":
				want = 50000
				race(func() error { _, e := StageNano("op", "wire-nano", true); return e })
				require.False(t, NanoAvailable(db, pub))
				var rc NanoReceipt
				require.NoError(t, db.First(&rc).Error)
				require.Equal(t, NanoUnknown, rc.State)
				late := func(q int64) error { return RecordNanoLoss("op", "wire-nano", "nano-banana-2", "fixture", 101, q, at) }
				require.Error(t, late(100001))
				race(func() error { return late(100000) })
				require.Error(t, RecordNanoLoss("op", "wire-nano", "nano-banana-2", "fixture", 102, 100000, at))
				_, e := StageNano("op", "wire-nano", true)
				require.NoError(t, e)
			case "rollback":
				_, e := StageNano("op", "wire-nano", true)
				require.Error(t, e)
			}
			assertZTAPISettlementBalances(t, db, *row, want, want)
			var sum int
			require.NoError(t, db.Model(&BalanceLedger{}).Select("SUM(delta)").Where("request_id = ?", "rq").Scan(&sum).Error)
			require.Equal(t, want-50000, sum)
			require.NoError(t, sql.Close())
			reopened, e := gorm.Open(sqlite.Open(file), &gorm.Config{})
			require.NoError(t, e)
			sql2, _ := reopened.DB()
			defer sql2.Close()
			var got ZTAPIRequestSettlement
			require.NoError(t, reopened.First(&got, row.ID).Error)
			require.Equal(t, map[string]string{"failed": "released", "delivered": "settled", "crash": "pending", "rollback": "reserved"}[mode], got.Status)
			var recs []NanoReceipt
			require.NoError(t, reopened.Find(&recs).Error)
			if mode == "rollback" {
				require.Empty(t, recs)
				return
			}
			require.Len(t, recs, 1)
			if mode == "failed" {
				require.Equal(t, NanoLoss, recs[0].State)
				require.EqualValues(t, 100000, recs[0].SupplierQuota)
				require.Zero(t, got.ChargedQuota)
				require.False(t, NanoAvailable(reopened, pub))
			}
			if mode == "delivered" {
				require.EqualValues(t, 40000, got.ChargedQuota)
			}
		})
	}
}
func TestS89NanoBreaker(t *testing.T) {
	db := setupBalanceLedgerTestDB(t)
	require.NoError(t, db.AutoMigrate(&NanoGate{}))
	const pub = "zt-nano-banana-pro"
	require.NoError(t, db.Create(&NanoGate{Public: pub, Samples: strings.Repeat("0", 20)}).Error)
	for i := 1; i <= 24; i++ {
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return nanoSample(tx, pub, i <= 3) }))
		require.Equal(t, i < 3, NanoAvailable(db, pub))
	}
}
