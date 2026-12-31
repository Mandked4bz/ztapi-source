package finance

import (
	"context"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"sync"
	"testing"
	"time"
)

func readerSnapshotFixture(t *testing.T) *gorm.DB {
	t.Helper()
	store := newStore(t)
	db := store.db
	for _, sql := range []string{
		"CREATE TABLE users(id INTEGER,username TEXT,role INTEGER,status INTEGER,deleted_at DATETIME)",
		"CREATE TABLE balance_ledgers(id INTEGER,user_id INTEGER,delta BIGINT,balance_before BIGINT,balance_after BIGINT,source_type TEXT,request_id TEXT,idempotency_key TEXT,created_at DATETIME)",
		"CREATE TABLE ztapi_request_settlements(id INTEGER,user_id INTEGER,request_id TEXT,operation_id TEXT,status TEXT,public_model TEXT,price_snapshot_json TEXT,charge_dimensions_json TEXT,missing_dimensions_json TEXT,reserved_quota BIGINT,charged_quota BIGINT,final_attempt INTEGER,created_at DATETIME)",
		"CREATE TABLE ztapi_settlement_log_outboxes(operation_id TEXT,created_at BIGINT)",
		"CREATE TABLE ztapi_request_attempts(settlement_id INTEGER,attempt INTEGER,channel_id INTEGER,created_at DATETIME)",
		"CREATE TABLE top_ups(id INTEGER,user_id INTEGER,trade_no TEXT,status TEXT,complete_time BIGINT)",
		"CREATE TABLE usdt_top_up_orders(top_up_id INTEGER,status TEXT,credit_units BIGINT,pay_amount_micros BIGINT)",
		"CREATE TABLE channels(id INTEGER,name TEXT,base_url TEXT)",
		"CREATE TABLE ztapi_model_verifications(id INTEGER,channel_id INTEGER,model_config_id INTEGER,verified_at BIGINT)",
		"CREATE TABLE ztapi_supplier_refund_charges(id INTEGER,request_id TEXT,user_id INTEGER,original_ledger_id INTEGER,charged_quota BIGINT,billing_proof_id INTEGER,channel_id INTEGER,billing_operation_id TEXT,created_at DATETIME)",
		"CREATE TABLE ztapi_supplier_refunds(ledger_id INTEGER,charge_id INTEGER,refunded_quota BIGINT,status TEXT)",
		"INSERT INTO users VALUES(1,'customer',100,1,NULL)",
		"INSERT INTO ztapi_request_settlements VALUES(1,1,'r1','op1','settled','zt-test','{}','[]','[]',10,10,1,'2026-09-16 00:00:00')",
		"INSERT INTO ztapi_settlement_log_outboxes VALUES('op1',1789516800)",
		"INSERT INTO ztapi_model_verifications VALUES(656,2,7,1789516800)",
	} {
		require.NoError(t, db.Exec(sql).Error)
	}
	return db
}

func TestReaderUsesPostingTimeAndOnlySelectsFinancialColumns(t *testing.T) {
	db := readerSnapshotFixture(t)
	reader := &Reader{DB: db, QuotaPerUnit: 500000}
	s, e := reader.Load(context.Background(), moment("2026-10-26T00:00:00Z"))
	require.NoError(t, e)
	require.Len(t, s.Settlements, 1)
	require.NotNil(t, s.Referral)
	require.False(t, s.Referral.Supported)
	require.Equal(t, "referral_schema_missing", s.Referral.Reason)
	require.Len(t, s.Users, 1)
	require.Equal(t, 100, s.Users[0].Role, "snapshot classification must use actual source identity")
	require.Equal(t, int64(1789516800), s.Settlements[0].CompletedAt)
	require.Len(t, s.Verifications, 1)
	require.Equal(t, int64(656), s.Verifications[0].ID)
	require.Equal(t, 2, s.Verifications[0].ChannelID)
	u, e := reader.Identity(context.Background(), 1)
	require.NoError(t, e)
	require.Equal(t, 100, u.Role)
	t.Run("native usage financial projection", func(t *testing.T) {
		require.NoError(t, db.Exec("ALTER TABLE ztapi_request_settlements ADD COLUMN usage_json TEXT").Error)
		usage := imageSaleUsage(t)
		require.NoError(t, db.Table("ztapi_request_settlements").Where("id = ?", 1).Update("usage_json", usage).Error)
		fresh := &Reader{DB: db, QuotaPerUnit: 500000}
		current, err := fresh.Load(context.Background(), moment("2026-10-26T00:00:00Z"))
		require.NoError(t, err)
		require.Len(t, current.Settlements, 1)
		encoded, err := common.Marshal(current.Settlements[0])
		require.NoError(t, err)
		var projection map[string]any
		require.NoError(t, common.Unmarshal(encoded, &projection))
		require.Equal(t, usage, projection["UsageJSON"])
	})
}

func TestReaderNativeUsageGenericMigratorDoesNotPanic(t *testing.T) {
	for _, present := range []bool{false, true} {
		name := "legacy_without_usage"
		if present {
			name = "native_usage_present"
		}
		t.Run(name, func(t *testing.T) {
			db := readerSnapshotFixture(t)
			usage := ""
			if present {
				require.NoError(t, db.Exec("ALTER TABLE ztapi_request_settlements ADD COLUMN usage_json TEXT").Error)
				usage = imageSaleUsage(t)
				require.NoError(t, db.Table("ztapi_request_settlements").Where("id = ?", 1).Update("usage_json", usage).Error)
			}
			db = referralGenericSchemaDB(t, db, "")
			if present {
				require.NoError(t, db.Exec("PRAGMA query_only = OFF").Error)
				require.NoError(t, db.Exec("INSERT INTO INFORMATION_SCHEMA.columns VALUES(?,?,?)", "finance_generic_stub", "ztapi_request_settlements", "usage_json").Error)
				require.NoError(t, db.Exec("PRAGMA query_only = ON").Error)
			}
			var snapshot Snapshot
			var err error
			require.NotPanics(t, func() {
				snapshot, err = (&Reader{DB: db, QuotaPerUnit: 500000}).Load(context.Background(), moment("2026-11-09T00:00:00Z"))
			})
			require.NoError(t, err)
			require.Len(t, snapshot.Settlements, 1)
			require.Equal(t, usage, snapshot.Settlements[0].UsageJSON)
		})
	}
}

func TestCursorPaginationWithoutFixedProductCap(t *testing.T) {
	db := readerSnapshotFixture(t)
	ids := []int{1, 2, 5, 8, 9, 12, 15, 19, 20, 25}
	for i, id := range ids {
		require.NoError(t, db.Exec(
			"INSERT INTO balance_ledgers VALUES(?,1,10,?,?, 'admin_adjustment','','k', '2026-09-16 00:00:00')",
			id, int64(i*10), int64((i+1)*10),
		).Error)
	}
	for _, attempt := range [][2]int{{1, 1}, {1, 2}, {1, 3}, {2, 1}, {2, 2}} {
		require.NoError(t, db.Exec(
			"INSERT INTO ztapi_request_attempts VALUES(?,?,2,'2026-09-16 00:00:00')",
			attempt[0], attempt[1],
		).Error)
	}
	for _, pageSize := range []int{1, 2, 3, 5, 10} {
		var rows []Ledger
		require.NoError(t, cursorSliceID(context.Background(), db, pageSize, "balance_ledgers",
			"id,user_id,delta,balance_before,balance_after,source_type,request_id,idempotency_key,created_at",
			"id", "id ASC", func(row Ledger) int64 { return int64(row.ID) }, &rows, ""))
		require.Len(t, rows, len(ids))
		for i, row := range rows {
			require.Equal(t, ids[i], row.ID)
		}
		reader := &Reader{DB: db, QuotaPerUnit: 500000, BatchSize: pageSize}
		snap, err := reader.Load(context.Background(), moment("2026-10-26T00:00:00Z"))
		require.NoError(t, err)
		require.Len(t, snap.Ledgers, len(ids))
		require.Len(t, snap.Attempts, 5)
	}
}

func TestReaderAsyncSingleflightCoalescesAndRespectsCancellation(t *testing.T) {
	db := readerSnapshotFixture(t)
	for id := 1; id <= 12; id++ {
		require.NoError(t, db.Exec(
			"INSERT INTO balance_ledgers VALUES(?,1,10,?,?, 'admin_adjustment','','k', '2026-09-16 00:00:00')",
			id, int64((id-1)*10), int64(id*10),
		).Error)
	}
	reader := &Reader{DB: db, QuotaPerUnit: 500000, BatchSize: 3, LoadTimeout: 5 * time.Second}
	cutoff := moment("2026-10-26T00:00:00Z")
	var wg sync.WaitGroup
	errs := make([]error, 6)
	counts := make([]int, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			snap, err := reader.Load(context.Background(), cutoff)
			errs[idx] = err
			counts[idx] = len(snap.Ledgers)
		}(i)
	}
	wg.Wait()
	for i := range errs {
		require.NoError(t, errs[i])
		require.Equal(t, 12, counts[i])
	}

	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := reader.Load(canceledCtx, moment("2026-10-27T00:00:00Z"))
	require.ErrorIs(t, err, context.Canceled)
}

func TestReaderVerifyReferenceMatchesSnapshotSemantics(t *testing.T) {
	db := readerSnapshotFixture(t)
	require.NoError(t, db.Exec("INSERT INTO users VALUES(2,'root',1000,1,NULL)").Error)
	require.NoError(t, db.Exec("INSERT INTO channels VALUES(14,'Qianxing','https://fast.qianxing.pro')").Error)
	require.NoError(t, db.Exec("INSERT INTO balance_ledgers VALUES(73548,1,25000000,0,25000000,'admin_adjustment','req-principal','k-p','2026-12-31 22:07:17')").Error)
	require.NoError(t, db.Exec("INSERT INTO balance_ledgers VALUES(73549,1,1250000,25000000,26250000,'admin_adjustment','req-bonus','k-b','2026-12-31 22:07:18')").Error)
	require.NoError(t, db.Exec("INSERT INTO ztapi_request_attempts VALUES(1,1,14,'2026-09-16 00:00:00')").Error)

	reader := &Reader{DB: db, QuotaPerUnit: 500000, BatchSize: 2}
	before := moment("2027-01-01T00:00:00Z")
	now := moment("2027-01-01T00:00:05Z")
	snap, err := reader.Load(context.Background(), before)
	require.NoError(t, err)

	cases := []Submission{
		{Kind: "funding", Ref: "ledger:73548", Funding: &Funding{Kind: "cash", Amount: "50.000000", Currency: "USDT", Rate: "1", ReceivedAt: 1798723431, Evidence: "tron-tx"}},
		{Kind: "funding", Ref: "ledger:73549", Funding: &Funding{Kind: "gift", Amount: "0", Evidence: "tron-bonus"}},
		{Kind: "funding", Ref: "ledger:73549", Funding: &Funding{Kind: "correction", Amount: "0", Evidence: "wrong-sign"}},
		{Kind: "funding", Ref: "ledger:999999", Funding: &Funding{Kind: "gift", Amount: "0", Evidence: "missing"}},
		{Kind: "cost", Ref: "2026-12:14", Cost: &Cost{Month: "2026-12", ChannelID: 14, Supplier: "Qianxing", Gross: "10", Refund: "0", Currency: "USDT", Rate: "1", Evidence: "inv"}},
		{Kind: "cost", Ref: "2026-12:99", Cost: &Cost{Month: "2026-12", ChannelID: 99, Supplier: "Unknown", Gross: "10", Refund: "0", Currency: "USDT", Rate: "1", Evidence: "inv"}},
		{Kind: "test_cost", Ref: "test:r1:1:14", TestCost: &TestCost{RequestID: "r1", Attempt: 1, ChannelID: 14, Status: "estimate", EvidenceType: "quote", Coverage: "unknown", Amount: "1", Refund: "0", Currency: "USDT", Rate: "1", Evidence: "q123"}},
		{Kind: "test_cost", Ref: fmt.Sprintf("test:verification:%d:1:2", 656), TestCost: &TestCost{VerificationID: 656, RequestID: "verification:656", Attempt: 1, ChannelID: 2, Status: "estimate", EvidenceType: "quote", Coverage: "unknown", Amount: "1", Refund: "0", Currency: "USDT", Rate: "1", Evidence: "q123"}},
	}
	for i, tc := range cases {
		expected := validSourceReferenceAt(snap, tc, now)
		actual, err := reader.VerifyReference(context.Background(), tc, before, now)
		require.NoError(t, err, "case %d", i)
		require.Equal(t, expected, actual, "case %d (%s %s)", i, tc.Kind, tc.Ref)
	}
}
