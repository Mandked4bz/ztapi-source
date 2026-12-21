package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestPollWithRealModelRegistry(t *testing.T) {
	db, e := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, e)
	conn, e := db.DB()
	require.NoError(t, e)
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = conn.Close() })
	// Deliberately no generic request-attempt table: only the monitor registry owns this wire ID.
	require.NoError(t, db.AutoMigrate(&model.ZTAPIRequestSettlement{}))
	require.NoError(t, db.AutoMigrate(&model.XcloudCollectedUsageReceipt{}))
	for _, ddl := range []string{
		"CREATE TABLE ztapi_xcloud_sample_routes(source_model TEXT,channel_id INTEGER,observed_at INTEGER,credential_sha256 TEXT,paused_settlement_id INTEGER,paused_at INTEGER,PRIMARY KEY(source_model,channel_id))",
		"CREATE TABLE ztapi_xcloud_sample_requests(settlement_id INTEGER PRIMARY KEY,source_model TEXT,channel_id INTEGER,status TEXT,created_at DATETIME,bill_count INTEGER,cash_micro_u INTEGER,net_quota INTEGER,booked_net_quota INTEGER,wire_id TEXT,credential_sha256 TEXT)",
		"CREATE TABLE ztapi_xcloud_sample_bills(bill_id TEXT PRIMARY KEY,upstream_request_id TEXT,source_model TEXT,supplier_group TEXT,evidence_sha256 TEXT,cash_micro_u INTEGER,settlement_id INTEGER,credential_sha256 TEXT)",
	} {
		require.NoError(t, db.Exec(ddl).Error)
	}
	ctx := context.Background()
	ops := monitorOps(ctx, db)
	dir := t.TempDir()
	body := envelope(charge)
	c := readClient(transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/api/status" {
			return response(200, `{"data":{"quota_per_unit":500000}}`), nil
		}
		return response(200, body), nil
	}))
	poll := func(at int64) (report, error) {
		return pollVisible(ctx, c, testKey, basis(), dir, time.Unix(at, 0), ops)
	}
	r, e := poll(22)
	require.NoError(t, e)
	require.Equal(t, 3, r.Healthy)
	require.Zero(t, r.Recorded)
	require.NoError(t, db.Create(&model.ZTAPIRequestSettlement{ID: 8, RequestID: "local-1", OperationID: "op-local-1", PublicModel: "zt-" + terra, Status: model.ZTAPISettlementPending, Dispatched: true}).Error)
	require.NoError(t, db.Exec("INSERT INTO ztapi_xcloud_sample_requests VALUES(8,?,7,'pending',CURRENT_TIMESTAMP,0,0,0,0,?,?)", terra, "wire-1", sum("foreign key")).Error)
	r, e = poll(23)
	require.NoError(t, e)
	require.Zero(t, r.Recorded)
	require.NoError(t, db.Table("ztapi_xcloud_sample_requests").Where("settlement_id = ?", 8).Update("credential_sha256", sum(testKey)).Error)
	body = envelope(zeroError)
	r, e = poll(24)
	require.NoError(t, e)
	require.Equal(t, 3, r.Healthy)
	require.Zero(t, r.Recorded)
	var state string
	require.NoError(t, db.Table("ztapi_xcloud_sample_requests").Select("status").Scan(&state).Error)
	require.Equal(t, "pending", state)
	body = envelope(charge + "," + zeroError)
	r, e = poll(25)
	require.NoError(t, e)
	require.Equal(t, 1, r.Recorded)
	require.Equal(t, 3, r.Healthy)
	// A later visible row with the same immutable debit identity can add
	// verified quantities even though the older poll had no complete usage.
	body = envelope(fmt.Sprintf(`{"id":99,"type":2,"request_id":"wire-1","model_name":"gpt-6.1-terra","group":"gpt-plus","created_at":20,"quota":41,"prompt_tokens":40,"completion_tokens":1,"other":{"usage_semantic":"openai","cache_tokens":0,"cache_creation_tokens":0,"billing_mode":"tiered_expr","billing_source":"wallet","billing_unit":"token","matched_tier":"base","group_ratio":1,"user_group_ratio":-1,"expr_b64":%q}}`, base64.StdEncoding.EncodeToString([]byte(`tier("base", p * 2 + c * 2)`))))
	r, e = poll(26)
	require.NoError(t, e)
	require.Equal(t, 3, r.Healthy)
	var receipt model.XcloudCollectedUsageReceipt
	require.NoError(t, db.Where("settlement_id = ?", 8).Take(&receipt).Error)
	require.Len(t, receipt.UsageSHA256, 64)
	require.Contains(t, receipt.UsageJSON, `"input_tokens":40`)
	// Registry ambiguity is not a debit and must not quarantine unrelated routes.
	require.NoError(t, db.Exec("INSERT INTO ztapi_xcloud_sample_requests SELECT 9,source_model,channel_id,status,created_at,0,0,0,0,wire_id,credential_sha256 FROM ztapi_xcloud_sample_requests WHERE settlement_id=8").Error)
	testDir := dir
	dir = t.TempDir()
	r, e = poll(26)
	require.Error(t, e)
	require.Equal(t, []string{terra}, r.Blocked)
	require.Equal(t, 2, r.Healthy)
	dir = testDir
	require.NoError(t, db.Exec("DELETE FROM ztapi_xcloud_sample_requests WHERE settlement_id=9").Error)
	var count int64
	require.NoError(t, db.Table("ztapi_xcloud_sample_bills").Count(&count).Error)
	require.EqualValues(t, 1, count)
	body = envelope(strings.Replace(charge, `"quota":41`, `"quota":42`, 1))
	r, e = poll(27)
	require.Error(t, e)
	require.Equal(t, []string{terra}, r.Blocked)
	require.Equal(t, 2, r.Healthy)
	var ts, cash int64
	require.NoError(t, db.Table("ztapi_xcloud_sample_routes").Where("source_model = ?", terra).Select("observed_at").Scan(&ts).Error)
	require.EqualValues(t, 26, ts)
	require.NoError(t, db.Table("ztapi_xcloud_sample_requests").Select("cash_micro_u").Scan(&cash).Error)
	require.EqualValues(t, 41, cash)
}

func TestLargeLookupSkipsOnlyWhollyUnregisteredChunks(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	conn, err := db.DB()
	require.NoError(t, err)
	defer conn.Close()
	require.NoError(t, db.Exec("CREATE TABLE ztapi_xcloud_sample_requests (settlement_id INTEGER, credential_sha256 TEXT, wire_id TEXT COLLATE NOCASE)").Error)
	require.NoError(t, db.Exec("INSERT INTO ztapi_xcloud_sample_requests VALUES (7,'monitored','ID-671'),(8,'another','id-100')").Error)
	index := map[string][]wireRow{}
	for i := range 672 {
		index[fmt.Sprintf("id-%03d", i)] = []wireRow{{}, {ambiguous: true}}
	}
	lookups := 0
	probe := monitorOps(context.Background(), db).anyRegistered
	require.NoError(t, skipUnregisteredChunks(index, "monitored", func(c string, ids []string) (bool, error) {
		lookups++
		require.LessOrEqual(t, len(ids), 64)
		return probe(c, ids)
	}))
	require.Equal(t, 11, lookups)
	require.Contains(t, index, "id-671")
	require.Len(t, index["id-671"], 2)
	require.NotContains(t, index, "id-100")
	require.NoError(t, db.Exec("DROP TABLE ztapi_xcloud_sample_requests").Error)
	require.Error(t, skipUnregisteredChunks(index, "monitored", probe))
}
func TestAllSixOnly(t *testing.T) {
	for name, group := range map[string]string{"gpt-6.1-terra": "gpt-plus", "gpt-6.2-astra": "gpt-plus", "gpt-6.2-sol": "gpt-plus", "claude-haiku-5-5": "claude-max", "claude-sonnet-5-5": "claude-max", "claude-fable-5-2": "claude-max"} {
		b := basis()
		b.Group = group
		row := strings.NewReplacer("gpt-6.1-terra", name, "gpt-plus", group).Replace(charge)
		out, _ := collectFixture(t, b, envelope(row), false)
		require.Len(t, out, 1)
		require.Equal(t, name, out[0].source)
		ch := 7
		if group == "claude-max" {
			ch = 4
		}
		require.Equal(t, ch, out[0].channel)
	}
	out, err := collectFixture(t, basis(), envelope(strings.Replace(charge, "gpt-6.1-terra", "gpt-6.1-terra-other", 1)), false)
	require.Empty(t, out)
	require.ErrorIs(t, err, errCoverage)
}
