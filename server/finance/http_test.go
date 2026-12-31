package finance

import (
	"context"
	"errors"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/support"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type testSource struct {
	s    Snapshot
	role int
}

func (s *testSource) Load(context.Context, time.Time) (Snapshot, error) { return s.s, nil }
func (s *testSource) Identity(context.Context, int) (User, error) {
	return User{ID: 1, Role: s.role, Status: 1}, nil
}
func api(t *testing.T, role int) (http.Handler, string) {
	t.Helper()
	require.NoError(t, service.ConfigureZTAPISessionSigningKey(strings.Repeat("test-only-finance-key", 3)))
	token, e := service.IssueZTAPIAccessToken(1, moment("2026-10-26T00:00:00Z"))
	require.NoError(t, e)
	h := NewHandler(&testSource{fixture(), role}, newStore(t), "https://admin.example.test", func() time.Time { return moment("2026-10-26T00:01:00Z") })
	return h, token
}
func request(h http.Handler, token, method, path, body, origin string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("New-Api-User", "1")
	}
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}
func TestFinancePermissionAndNoAuthenticationFailClosed(t *testing.T) {
	for _, role := range []int{1, common.RoleSupportUser, 999} {
		h, token := api(t, role)
		require.Equal(t, 403, request(h, token, "GET", "/api/admin/finance-reporting/report?month=2026-09", "", "").Code)
	}
	h, _ := api(t, common.RoleRootUser)
	require.Equal(t, 401, request(h, "", "GET", "/api/admin/finance-reporting/report?month=2026-09", "", "").Code)
}
func TestFinanceReadReportAndSameOriginMutation(t *testing.T) {
	h, token := api(t, common.RoleFinanceUser)
	w := request(h, token, "GET", "/api/admin/finance-reporting/report?month=2026-09", "", "")
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), `"gross_profit":null`)
	body := `{"kind":"funding","ref":"ledger:1","funding":{"kind":"cash","amount":"100","currency":"USDT","rate":"1","received_at":1789516800,"evidence":"bank123"},"previous_id":0,"idempotency_key":"http-test-key"}`
	require.Equal(t, 403, request(h, token, "POST", "/api/admin/finance-reporting/facts", body, "https://evil.example").Code)
	require.Equal(t, 201, request(h, token, "POST", "/api/admin/finance-reporting/facts", body, "https://admin.example.test").Code)
	w = request(h, token, "GET", "/api/admin/finance-reporting/report?month=2026-09", "", "")
	require.Contains(t, w.Body.String(), `"revenue":"20.000000"`)
	require.Equal(t, 400, request(h, token, "POST", "/api/admin/finance-reporting/facts", strings.Replace(body, "ledger:1", "ledger:99999", 1), "https://admin.example.test").Code)
}
func TestCSVFormulaNeutralization(t *testing.T) {
	require.Equal(t, "'=cmd", csvSafe("=cmd"))
	require.Equal(t, "'\t=cmd", csvSafe("\t=cmd"))
	require.Equal(t, "safe", csvSafe("safe"))
}

func TestFinanceSupportReaderIsMonthBoundedAndLeavesPrivateFactsUntouched(t *testing.T) {
	base, token := api(t, common.RoleRootUser)
	h := base.(*handler)
	reader := func(ctx context.Context, start, end time.Time) ([]support.FinancialUsage, error) {
		require.Equal(t, "2026-09-01T00:00:00+08:00", start.Format(time.RFC3339))
		require.Equal(t, "2026-10-01T00:00:00+08:00", end.Format(time.RFC3339))
		require.NotNil(t, ctx)
		return []support.FinancialUsage{supportUsageFixture()}, nil
	}
	withSupport := NewHandlerWithSupportReader(h.source, h.store, h.origin, h.now, reader)
	w := request(withSupport, token, "GET", prefix+"report?month=2026-09", "", "")
	require.Equal(t, 200, w.Code)
	var response struct {
		Data Report `json:"data"`
	}
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
	require.Len(t, response.Data.CustomerServiceCosts, 1)
	require.Equal(t, "available", reportMap(t, response.Data)["support_source_status"])
	f, err := h.store.List(context.Background())
	require.NoError(t, err)
	require.Empty(t, f)
	// The support projection is not a fact history or a writable settlement.
	w = request(withSupport, token, "GET", prefix+"history", "", "")
	require.Equal(t, 200, w.Code)
	require.NotContains(t, w.Body.String(), "support-call-1")
}

func TestFinanceSupportOutageDoesNotReturn503OrLeakSourceErrors(t *testing.T) {
	base, token := api(t, common.RoleRootUser)
	h := base.(*handler)
	reader := func(context.Context, time.Time, time.Time) ([]support.FinancialUsage, error) {
		return []support.FinancialUsage{supportUsageFixture()}, errors.New("secret path or database credentials")
	}
	withSupport := NewHandlerWithSupportReader(h.source, h.store, h.origin, h.now, reader)
	for _, endpoint := range []string{"report", "export"} {
		w := request(withSupport, token, "GET", prefix+endpoint+"?month=2026-09", "", "")
		require.Equal(t, 200, w.Code)
		require.Contains(t, w.Body.String(), "support_source_unavailable")
		require.NotContains(t, w.Body.String(), "secret path")
		require.NotContains(t, w.Body.String(), "support-call-1", "discard partial reader data on errors")
		if endpoint == "report" {
			require.Contains(t, w.Body.String(), `"support_source_status":"unavailable"`)
			require.Contains(t, w.Body.String(), `"actual_cost":null`)
			require.Contains(t, w.Body.String(), `"gross_profit":null`)
		}
	}
}

func TestFinanceSupportReaderCurrentMonthStopsAtSnapshotCutoff(t *testing.T) {
	base, token := api(t, common.RoleRootUser)
	h := base.(*handler)
	reader := func(_ context.Context, start, end time.Time) ([]support.FinancialUsage, error) {
		require.Equal(t, "2026-10-01T00:00:00+08:00", start.Format(time.RFC3339))
		require.Equal(t, "2026-10-26T00:01:00Z", end.UTC().Format(time.RFC3339))
		return nil, nil
	}
	w := request(NewHandlerWithSupportReader(h.source, h.store, h.origin, h.now, reader), token, "GET", prefix+"report?month=2026-10", "", "")
	require.Equal(t, 200, w.Code)
}

func TestHistoryCursorPaginationAndCrossMonthOccurrenceRecognition(t *testing.T) {
	db := readerSnapshotFixture(t)
	require.NoError(t, db.Exec("INSERT INTO users VALUES(10,'admin',?,1,NULL)", common.RoleRootUser).Error)
	require.NoError(t, db.Exec("INSERT INTO users VALUES(416,'abc8888',1,1,NULL)").Error)
	require.NoError(t, db.Exec("INSERT INTO channels VALUES(13,'Qianxing Codex','https://fast.qianxing.pro')").Error)
	// UID 416 top-up principal + 5% bonus occurred on 2026-12-31 BJT; usage settled on 2026-12-31 and 2027-01-01 BJT.
	t73548 := time.Date(2026, 12, 31, 22, 7, 17, 0, shanghai)
	t73549 := time.Date(2026, 12, 31, 22, 7, 18, 0, shanghai)
	tDecRes := time.Date(2026, 12, 31, 22, 10, 0, 0, shanghai)
	tDecSettle := time.Date(2026, 12, 31, 22, 10, 1, 0, shanghai)
	tJanRes := time.Date(2027, 1, 1, 1, 0, 0, 0, shanghai)
	tJanSettle := time.Date(2027, 1, 1, 1, 0, 1, 0, shanghai)

	require.NoError(t, db.Exec("INSERT INTO balance_ledgers VALUES(73548,416,25000000,0,25000000,'admin_adjustment','p','tron:principal',?)", t73548).Error)
	require.NoError(t, db.Exec("INSERT INTO balance_ledgers VALUES(73549,416,1250000,25000000,26250000,'admin_adjustment','b','tron:bonus',?)", t73549).Error)
	require.NoError(t, db.Exec("INSERT INTO balance_ledgers VALUES(73550,416,-525000,26250000,25725000,'usage_reservation','req-dec','res-dec',?)", tDecRes).Error)
	require.NoError(t, db.Exec("INSERT INTO ztapi_request_settlements VALUES(100,416,'req-dec','op-dec','settled','zt-gpt-6.3-astra','{}','[{\"dimension\":\"input_tokens\",\"quantity\":100}]','[]',525000,525000,1,?)", tDecSettle).Error)
	require.NoError(t, db.Exec("INSERT INTO ztapi_request_attempts VALUES(100,1,13,?)", tDecSettle).Error)
	require.NoError(t, db.Exec("INSERT INTO ztapi_settlement_log_outboxes VALUES('op-dec',?)", tDecSettle.Add(4*time.Second).Unix()).Error)

	require.NoError(t, db.Exec("INSERT INTO balance_ledgers VALUES(73660,416,-525000,25725000,25200000,'usage_reservation','req-jan','res-jan',?)", tJanRes).Error)
	require.NoError(t, db.Exec("INSERT INTO ztapi_request_settlements VALUES(101,416,'req-jan','op-jan','settled','zt-gpt-6.3-astra','{}','[{\"dimension\":\"input_tokens\",\"quantity\":100}]','[]',525000,525000,1,?)", tJanSettle).Error)
	require.NoError(t, db.Exec("INSERT INTO ztapi_request_attempts VALUES(101,1,13,?)", tJanSettle).Error)
	require.NoError(t, db.Exec("INSERT INTO ztapi_settlement_log_outboxes VALUES('op-jan',?)", tJanSettle.Add(4*time.Second).Unix()).Error)

	require.NoError(t, service.ConfigureZTAPISessionSigningKey(strings.Repeat("test-only-finance-key", 3)))
	now := time.Date(2027, 1, 1, 5, 0, 0, 0, shanghai)
	token, err := service.IssueZTAPIAccessToken(10, now.Add(-time.Minute))
	require.NoError(t, err)
	store := newStore(t)
	reader := &Reader{DB: db, QuotaPerUnit: 500000, BatchSize: 2}
	h := NewHandler(reader, store, "https://admin.example.test", func() time.Time { return now })

	authReq := func(method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("New-Api-User", "10")
		if body != "" {
			r.Header.Set("Content-Type", "application/json")
			r.Header.Set("Origin", "https://admin.example.test")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	// Classify December 2026 ledgers on 2027-01-01 05:00 BJT.
	cashBody := `{"kind":"funding","ref":"ledger:73548","funding":{"kind":"cash","amount":"50.000000","currency":"USDT","rate":"1","received_at":1798723431,"evidence":"tron-tx-fa3af6"},"previous_id":0,"idempotency_key":"fact-73548-cash"}`
	bonusBody := `{"kind":"funding","ref":"ledger:73549","funding":{"kind":"gift","amount":"0","evidence":"tron-tx-fa3af6-bonus"},"previous_id":0,"idempotency_key":"fact-73549-bonus"}`
	require.Equal(t, 201, authReq("POST", prefix+"facts", cashBody).Code)
	require.Equal(t, 201, authReq("POST", prefix+"facts", bonusBody).Code)

	// Paginated /history works via cursor and rejects invalid pagination.
	require.Equal(t, 400, authReq("GET", prefix+"history?limit=0", "").Code)
	require.Equal(t, 400, authReq("GET", prefix+"history?limit=1001", "").Code)
	require.Equal(t, 400, authReq("GET", prefix+"history?after_id=-1", "").Code)
	p1 := authReq("GET", prefix+"history?after_id=0&limit=1", "")
	require.Equal(t, 200, p1.Code)
	var page1 struct {
		Data       []Fact `json:"data"`
		Pagination struct {
			NextAfterID uint `json:"next_after_id"`
			HasMore     bool `json:"has_more"`
		} `json:"pagination"`
	}
	require.NoError(t, common.Unmarshal(p1.Body.Bytes(), &page1))
	require.Len(t, page1.Data, 1)
	require.True(t, page1.Pagination.HasMore)
	p2 := authReq("GET", prefix+strings.Replace("history?after_id=X&limit=1", "X", "1", 1), "")
	require.Equal(t, 200, p2.Code)
	require.NoError(t, common.Unmarshal(p2.Body.Bytes(), &page1))
	require.Len(t, page1.Data, 1)
	require.False(t, page1.Pagination.HasMore)

	// Cross-month occurrence-time recognition:
	// 2026-12 recognizes 50.000000 USDT receipt + 1.000000 USDT earned revenue (525,000 / 26,250,000 * 50 = 1.000000).
	decResp := authReq("GET", prefix+"report?month=2026-12", "")
	require.Equal(t, 200, decResp.Code)
	var dec struct {
		Data Report `json:"data"`
	}
	require.NoError(t, common.Unmarshal(decResp.Body.Bytes(), &dec))
	require.Equal(t, "50.000000", dec.Data.ReceiptsTotal)
	require.Equal(t, "1.000000", dec.Data.KnownRevenue)

	// 2027-01 recognizes 0.000000 USDT new receipts (no double count!) and 1.000000 USDT carry-over earned revenue.
	janResp := authReq("GET", prefix+"report?month=2027-01", "")
	require.Equal(t, 200, janResp.Code)
	var jan struct {
		Data Report `json:"data"`
	}
	require.NoError(t, common.Unmarshal(janResp.Body.Bytes(), &jan))
	require.Equal(t, "0.000000", jan.Data.ReceiptsTotal)
	require.Equal(t, "1.000000", jan.Data.KnownRevenue)
}
