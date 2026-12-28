package router

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type trialClockFunding struct {
	LedgerID              int `gorm:"primaryKey;autoIncrement:false"`
	FundingClass          string
	RequestedFundingClass string
}

func (trialClockFunding) TableName() string { return "admin_adjustment_fundings" }

func TestWorkbenchTrialPaidResult(t *testing.T) {
	for _, scenario := range []string{"normal", "body-id", "reasoning-only", "retry", "bad-proof", "single-v1"} {
		t.Run(scenario, func(t *testing.T) {
			trialPaidResult(t, func(t *testing.T, v m2MediaRoute) m2MediaFixture { return newM2MediaFixture(t, v) }, 9, scenario)
		})
	}
}

func trialPaidResult(t *testing.T, fixture func(*testing.T, m2MediaRoute) m2MediaFixture, seats int, scenario string, probe ...func(m2MediaFixture, string, string, model.ZTAPIRequestSettlement)) {
	t.Setenv("ZTAPI_CLIENT_TRIAL_ENABLED", "false")
	t.Setenv("ZTAPI_WORKBENCH_SINGLE_UPLOAD", fmt.Sprint(scenario == "single-v1"))
	t.Setenv("ZTAPI_WORKBENCH_QIANXING_ASTRA_REASONING_SUMMARY", "false")
	old := http.DefaultTransport
	http.DefaultTransport = rc39TestTransport(func(*http.Request) (*http.Response, error) {
		t.Error("unexpected outbound request")
		return nil, fmt.Errorf("network disabled")
	})
	t.Cleanup(func() { http.DefaultTransport = old })
	v := m2MediaRoute{"zt-gpt-6.2-astra", "gpt-6.2-astra", "gpt-6.2-astra", model.ZTAPIProviderOpenAI,
		"responses", "responses", "https://fast.qianxing.pro", "/v1/responses", 13, 0}
	f := fixture(t, v)
	db := f.db
	require.NoError(t, db.AutoMigrate(&trialClockFunding{}))
	db.Logger = logger.Default.LogMode(logger.Silent)
	require.NoError(t, model.MigrateZTAPIClientTrials(db))
	t.Setenv("ZTAPI_CLIENT_TRIAL_ENABLED", "true")
	const initial int64 = 50000000
	const models = "zt-gpt-6.2-sol,zt-gpt-6.2-astra,zt-gpt-6.3-astra"
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", f.userID).Updates(map[string]any{"quota": initial, "aff_code": nil}).Error)
	require.NoError(t, db.Create(&model.ZTAPIClientTrial{UserID: f.userID, Slot: seats, Batch: "desktop-trial-20261216", BatchSHA256: strings.Repeat("a", 64),
		AllowedModels: models, WorkbenchClientOnly: true, GrantQuota: initial}).Error)
	prefix := fmt.Sprintf("client-trial:desktop-trial-20261216:%d:", seats)
	for _, entry := range []model.BalanceLedger{
		{IdempotencyKey: prefix + "grant", Delta: 5_000_000, BalanceAfter: 5_000_000, Reason: "desktop client trial grant"},
		{IdempotencyKey: prefix + "grant-topup-20261228", Delta: 45_000_000, BalanceBefore: 5_000_000, BalanceAfter: initial,
			Reason: "S-81.3 desktop trial supplemental free grant", RequestID: fmt.Sprintf("s813:%d:", seats) + strings.Repeat("b", 64)},
	} {
		entry.UserID, entry.OperatorID, entry.SourceType = f.userID, 500, model.BalanceLedgerSourceAdmin
		require.NoError(t, db.Create(&entry).Error)
		require.NoError(t, db.Create(&trialClockFunding{entry.ID, "free_grant", "free_grant"}).Error)
	}
	var calls atomic.Int32
	bothDispatched := make(chan struct{})
	client := service.GetHttpClient()
	client.Transport = rc39TestTransport(func(req *http.Request) (*http.Response, error) {
		if req.Method != "POST" || req.URL.String() != v.origin+v.path {
			t.Error("unexpected synthetic route")
			return nil, fmt.Errorf("offline route denied")
		}
		_ = req.Body.Close()
		n := calls.Add(1)
		code, ctype, body := 400, "application/json", `{"error":{"type":"invalid_request_error","message":"synthetic rejection","code":"invalid_request_error"}}`
		if n == 2 || n == 3 && (scenario == "concurrent" || len(probe) != 0 || scenario == "retry") {
			if scenario == "concurrent" {
				if n == 3 {
					close(bothDispatched)
				}
				select {
				case <-bothDispatched:
				case <-time.After(4 * time.Second):
					return nil, fmt.Errorf("both dispatches required")
				}
			}
			code, ctype = 200, "text/event-stream"
			body = m2MediaSSE(v, fmt.Sprintf("resp_0123456789abcdef%016d", n))
			body = strings.Replace(body, `"total_tokens":15`, `"total_tokens":15,"input_tokens_details":{"cached_tokens":0,"cache_write_tokens":0,"cache_write_tokens_details":{"ttl_30m_tokens":0,"ttl_12h_tokens":0}}`, 1)
			if scenario == "reasoning-only" {
				body = strings.ReplaceAll(body, "response.output_text.delta", "response.reasoning_text.delta")
			}
		} else if n != 1 {
			t.Error("unexpected generation attempt")
		}
		h := http.Header{"Content-Type": {ctype}}
		if scenario != "body-id" && scenario != "worker-private" {
			h.Set(common.RequestIdKey, fmt.Sprintf("%027dsynthetic%03d", n, n))
		}
		return &http.Response{Request: req, StatusCode: code, Header: h, Body: io.NopCloser(strings.NewReader(body))}, nil
	})

	var start, expiry time.Time
	bjt := time.FixedZone("BJT", 8*3600)
	read := func(stage string, wantQuota int64, active bool, wantCount int64) {
		t.Helper()
		var p model.ZTAPIClientTrial
		var owner model.User
		var ledger []model.BalanceLedger
		require.NoError(t, db.Where("user_id = ?", f.userID).Take(&p).Error)
		require.NoError(t, db.Select("id", "quota").First(&owner, f.userID).Error)
		require.NoError(t, db.Where("user_id = ?", f.userID).Order("id").Find(&ledger).Error)
		require.Len(t, ledger, int(wantCount)+2)
		running := int64(0)
		for _, l := range ledger {
			require.Equal(t, running, l.BalanceBefore)
			running += l.Delta
			require.Equal(t, running, l.BalanceAfter)
		}
		require.EqualValues(t, wantQuota, owner.Quota)
		require.Equal(t, wantQuota, running)
		require.Nil(t, p.RecoveredAt)
		require.Nil(t, p.PromotedAt)
		since, until := "nil", "nil"
		if !active {
			require.Nil(t, p.ActivatedAt)
			require.Nil(t, p.ExpiresAt)
		} else {
			require.NotNil(t, p.ActivatedAt)
			require.NotNil(t, p.ExpiresAt)
			if start.IsZero() {
				start, expiry = *p.ActivatedAt, *p.ExpiresAt
			}
			require.True(t, p.ActivatedAt.Equal(start))
			require.True(t, p.ExpiresAt.Equal(expiry))
			require.Equal(t, 336*time.Hour, expiry.Sub(start))
			since, until = start.In(bjt).Format(time.RFC3339Nano), expiry.In(bjt).Format(time.RFC3339Nano)
		}
		t.Logf("CLOCK stage=%s activated=%s expires=%s wallet=%d ledger=%d upstream_mock=%d", stage, since, until, running, len(ledger), calls.Load())
	}
	read("fixture", initial, false, 0)
	catalog := f.accountRequest("GET", "/api/workbench/models", "")
	require.Equal(t, 200, catalog.Code)
	require.Contains(t, catalog.Body.String(), v.public)
	read("staff_catalog", initial, false, 0)
	key := f.accountRequest("POST", "/api/workbench/keys", fmt.Sprintf(`{"name":%q,"status":1,"expired_time":%d,"remain_quota":%d,"model_limits_enabled":true,"model_limits":%q}`,
		"workbench-r37-"+uuid.NewString(), time.Now().Add(10*time.Minute).Unix(), f.limit, v.public))
	require.Equal(t, 200, key.Code)
	var minted struct {
		Success bool
		Data    struct {
			ID  int
			Key string
		}
	}
	require.NoError(t, common.Unmarshal(key.Body.Bytes(), &minted))
	require.True(t, minted.Success && common.IsValidZTAPIWorkbenchKey(minted.Data.Key))
	read("task_key", initial, false, 0)
	wire := fmt.Sprintf(`{"model":%q,"input":[{"role":"user","content":[{"type":"input_text","text":"Offline fixture"}]}],"max_output_tokens":1024,"stream":true,"store":false}`, v.public)
	post := func(path, task, hold, body string) *httptest.ResponseRecorder {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		req := httptest.NewRequest("POST", "/__workbench_budget"+path, strings.NewReader(body)).WithContext(ctx)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+minted.Data.Key)
		req.Header.Set("X-ZTAPI-Task", task)
		if hold != "" {
			req.Header.Set("X-ZTAPI-Hold", hold)
			req.Header.Set("X-ZTAPI-Workbench-Stream", "resumable-v1")
		}
		rec := httptest.NewRecorder()
		f.engine.ServeHTTP(rec, req)
		return rec
	}
	row := func(hold string) model.ZTAPIRequestSettlement {
		var r model.ZTAPIRequestSettlement
		require.NoError(t, db.Where("operation_id = ? AND user_id = ?", hold, f.userID).Take(&r).Error)
		return r
	}
	if scenario == "single-v1" {
		send := func() (*httptest.ResponseRecorder, model.ZTAPIRequestSettlement) {
			task, attempt := uuid.NewString(), uuid.NewString()
			hold := uuid.NewSHA1(uuid.NameSpaceOID, []byte(fmt.Sprintf("workbench-native-v1/%d/%s/%s/0", f.userID, task, attempt))).String()
			req := httptest.NewRequest("POST", "/__workbench_budget/responses", strings.NewReader(wire))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+minted.Data.Key)
			req.Header.Set("X-ZTAPI-Task", task)
			req.Header.Set("X-ZTAPI-Hold", hold)
			for k, v := range map[string]string{"Fused": "single-v1", "Proof": strings.Repeat("d", 64), "Attempt": attempt, "Step": uuid.NewString(), "Stage": "main", "Stream": "resumable-v1"} {
				req.Header.Set("X-ZTAPI-Workbench-"+k, v)
			}
			rec := httptest.NewRecorder()
			f.engine.ServeHTTP(rec, req)
			return rec, row(hold)
		}
		rec, first := send()
		require.Equal(t, 400, rec.Code)
		require.Zero(t, first.ChargedQuota)
		require.Equal(t, model.ZTAPISettlementPending, first.Status)
		n, err := model.ReleaseZTAPIRejectedDispatchedHolds(1)
		require.NoError(t, err)
		require.Equal(t, 1, n)
		read("single_rejected_released", initial, false, 2)
		rec, second := send()
		require.Equal(t, 200, rec.Code)
		require.Equal(t, 1, strings.Count(rec.Body.String(), "event: response.completed"))
		require.Equal(t, model.ZTAPISettlementSettled, second.Status)
		require.Positive(t, second.ChargedQuota)
		require.EqualValues(t, 2, calls.Load())
		read("single_success", initial-second.ChargedQuota, true, 4)
		return
	}
	reserve := func(task, raw string) *httptest.ResponseRecorder {
		return post("/reserve", task, "", fmt.Sprintf(`{"task":%q,"request":%q,"model":%q,"legs":[{"stage":"main","wire":%q}]}`, task, uuid.NewString(), v.public, raw))
	}
	rejected := reserve(uuid.NewString(), strings.Replace(wire, `"max_output_tokens":1024`, `"max_output_tokens":-1`, 1))
	require.GreaterOrEqual(t, rejected.Code, 400)
	read("invalid_reserve", initial, false, 0)
	if scenario == "bad-proof" {
		require.NoError(t, db.Model(&trialClockFunding{}).Where("ledger_id > 0").Update("funding_class", "offline_paid").Error)
		require.GreaterOrEqual(t, reserve(uuid.NewString(), wire).Code, 400)
		read("not_a_grant", initial, false, 0)
		require.Zero(t, calls.Load())
		return
	}
	begin := func(task string, offset int64) (model.ZTAPIRequestSettlement, string) {
		t.Helper()
		rec := reserve(task, wire)
		require.Equal(t, 200, rec.Code)
		var reply struct{ Holds []struct{ ID string } }
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &reply))
		require.Len(t, reply.Holds, 1)
		r := row(reply.Holds[0].ID)
		require.Equal(t, model.ZTAPISettlementReserved, r.Status)
		require.False(t, r.Dispatched)
		require.Positive(t, r.ReservedQuota)
		read(fmt.Sprintf("reserved_%d", offset/2+1), initial-r.ReservedQuota, false, offset+1)
		return r, rec.Header().Get("X-ZTAPI-Workbench-Resume-Token")
	}
	first := uuid.NewString()
	one, _ := begin(first, 0)
	require.True(t, start.IsZero())
	require.Zero(t, calls.Load())
	bad := post("/responses", first, one.OperationID, wire)
	one = row(one.OperationID)
	var a model.ZTAPIRequestAttempt
	require.NoError(t, db.Where("settlement_id = ?", one.ID).Take(&a).Error)
	t.Logf("CLOCK first_http=%d upstream_http=%d first_state=%s charged=%d reserved=%d", bad.Code, a.HTTPStatus, one.Status, one.ChargedQuota, one.ReservedQuota)
	require.Equal(t, 400, a.HTTPStatus)
	require.Equal(t, 13, a.ChannelID)
	require.Equal(t, 400, bad.Code)
	require.Equal(t, model.ZTAPISettlementPending, one.Status)
	require.Equal(t, model.ZTAPIMissingUpstreamBillingUnconfirmed, one.MissingDimensionsJSON)
	require.Zero(t, one.ChargedQuota)
	read("upstream_400_parked", initial-one.ReservedQuota, false, 1)
	released, sweepErr := model.ReleaseZTAPIRejectedDispatchedHolds(100)
	require.NoError(t, sweepErr)
	require.Equal(t, 1, released)
	one = row(one.OperationID)
	t.Logf("CLOCK rejected_sweep=%d first_state=%s charged=%d", released, one.Status, one.ChargedQuota)
	require.Equal(t, model.ZTAPISettlementReleased, one.Status)
	require.Zero(t, one.ChargedQuota)
	read("rejected_released", initial, false, 2)
	require.EqualValues(t, 1, calls.Load())

	time.Sleep(10 * time.Millisecond)
	second := uuid.NewString()
	two, resume := begin(second, 2)
	if len(probe) > 0 {
		probe[0](f, minted.Data.Key, wire, two)
		return
	}
	var writes atomic.Int32
	inject := scenario == "retry"
	require.NoError(t, db.Callback().Update().Before("gorm:update").Register("trial:test-clock", func(tx *gorm.DB) {
		if tx.Statement.Table == "ztapi_client_trials" {
			writes.Add(1)
			if inject {
				tx.AddError(fmt.Errorf("offline crash at activation"))
			}
		}
	}))
	pre := time.Now().UTC().Truncate(time.Millisecond)
	if scenario == "concurrent" {
		third := uuid.NewString()
		res := reserve(third, wire)
		require.Equal(t, 200, res.Code)
		var rr struct{ Holds []struct{ ID string } }
		require.NoError(t, common.Unmarshal(res.Body.Bytes(), &rr))
		require.Len(t, rr.Holds, 1)
		three := row(rr.Holds[0].ID)
		read("two_live_holds", initial-two.ReservedQuota-three.ReservedQuota, false, 4)
		out := make(chan *httptest.ResponseRecorder, 2)
		for _, r := range []model.ZTAPIRequestSettlement{two, three} {
			go func(job model.ZTAPIRequestSettlement) {
				out <- post("/responses", job.WorkbenchTaskID, job.OperationID, wire)
			}(r)
		}
		for i := 0; i < 2; i++ {
			got := <-out
			require.Equal(t, 200, got.Code)
			require.Equal(t, 1, strings.Count(got.Body.String(), "event: response.completed"))
		}
		two, three = row(two.OperationID), row(three.OperationID)
		require.Equal(t, model.ZTAPISettlementSettled, two.Status)
		require.Equal(t, model.ZTAPISettlementSettled, three.Status)
		require.Positive(t, two.ChargedQuota)
		require.Equal(t, two.ChargedQuota, three.ChargedQuota)
		wallet := initial - two.ChargedQuota - three.ChargedQuota
		read("concurrent_success", wallet, true, 6)
		for _, r := range []model.ZTAPIRequestSettlement{three, two} {
			_, err := model.FinalizeZTAPIRequestSettlement(r.OperationID, r.ChargedQuota, r.UsageJSON, r.ChargeDimensionsJSON)
			require.NoError(t, err)
		}
		require.EqualValues(t, 1, writes.Load())
		require.EqualValues(t, 3, calls.Load())
		read("reverse_replay", wallet, true, 6)
		t.Logf("CLOCK overlap=2 successful_charges=2 activation_writes=%d", writes.Load())
		return
	}
	good := post("/responses", second, two.OperationID, wire)
	two = row(two.OperationID)
	if inject {
		require.Equal(t, 1, strings.Count(good.Body.String(), "event: response.completed"))
		require.EqualValues(t, 1, writes.Load())
		require.Equal(t, model.ZTAPISettlementSettled, two.Status)
		require.Positive(t, two.ChargedQuota)
		remaining := initial - two.ChargedQuota
		read("clock_write_failed_charge_retained", remaining, false, 4)
		require.NoError(t, db.Callback().Update().Remove("trial:test-clock"))
		require.NoError(t, model.RetryZTAPISettlementFinalizations(25))
		_, err := model.FinalizeZTAPIRequestSettlement(two.OperationID, two.ChargedQuota, two.UsageJSON, two.ChargeDimensionsJSON)
		require.NoError(t, err)
		read("no_clock_retry", remaining, false, 4)
		third := uuid.NewString()
		next := reserve(third, wire)
		require.Equal(t, 200, next.Code)
		var reply struct{ Holds []struct{ ID string } }
		require.NoError(t, common.Unmarshal(next.Body.Bytes(), &reply))
		require.Len(t, reply.Holds, 1)
		hold := reply.Holds[0].ID
		final := post("/responses", third, hold, wire)
		require.Equal(t, 200, final.Code)
		require.Equal(t, 1, strings.Count(final.Body.String(), "event: response.completed"))
		require.Equal(t, model.ZTAPISettlementSettled, row(hold).Status)
		read("new_delivery_only", remaining-two.ChargedQuota, true, 6)
		return
	}
	require.Equal(t, 200, good.Code)
	require.True(t, strings.Contains(good.Body.String(), "m2-image-result"))
	require.Equal(t, 1, strings.Count(good.Body.String(), "event: response.completed"))
	require.Equal(t, model.ZTAPISettlementSettled, two.Status)
	require.Positive(t, two.ChargedQuota)
	require.EqualValues(t, 2, calls.Load())
	remaining := initial - two.ChargedQuota
	t.Logf("CLOCK second_http=%d second_state=%s reply=true completed=1 charged=%d delivered_readback=%s", good.Code, two.Status, two.ChargedQuota, time.Now().In(bjt).Format(time.RFC3339Nano))
	var saved model.ZTAPISettlementFinalizationIntent
	require.NoError(t, db.Where("operation_id = ?", two.OperationID).Take(&saved).Error)
	require.False(t, strings.Contains(saved.EvidenceJSON, "TrialResultGrantID"))
	var diag struct {
		Meter struct {
			Terminal  string `json:"upstream_terminal"`
			Write     string `json:"downstream_write_state"`
			Source    string `json:"usage_source"`
			Integrity bool   `json:"usage_integrity_complete"`
		} `json:"ztapi_metering_evidence"`
	}
	require.NoError(t, common.UnmarshalJsonStr(two.UsageJSON, &diag))
	t.Logf("CLOCK intent_has_clock=false terminal=%s write=%s source=%s complete=%t", diag.Meter.Terminal, diag.Meter.Write, diag.Meter.Source, diag.Meter.Integrity)
	if scenario == "reasoning-only" {
		read("no_deliverable", remaining, false, 4)
		return
	}
	read("success", remaining, true, 4)
	require.False(t, start.Before(pre))
	require.False(t, start.After(time.Now()))
	require.NoError(t, model.RetryZTAPISettlementFinalizations(25))
	var last string
	for i := 0; i < 2; i++ {
		sub := post("/responses/subscribe", second, "", fmt.Sprintf(`{"task":%q,"hold":%q,"after_seq":1,"resume_token":%q}`, second, two.OperationID, resume))
		require.Equal(t, 200, sub.Code)
		require.Equal(t, 1, strings.Count(sub.Body.String(), "event: response.completed"))
		if i > 0 {
			require.True(t, sub.Body.String() == last)
		}
		last = sub.Body.String()
	}
	duplicate := post("/responses", second, two.OperationID, wire)
	require.GreaterOrEqual(t, duplicate.Code, 400)
	_, err := model.FinalizeZTAPIRequestSettlement(two.OperationID, two.ChargedQuota, two.UsageJSON, two.ChargeDimensionsJSON)
	require.NoError(t, err)
	_, err = model.ReleaseZTAPIDispatchedRejectedSettlement(two.OperationID)
	require.ErrorIs(t, err, model.ErrZTAPISettlementConflict)
	_, err = model.FinalizeZTAPIRequestSettlement(one.OperationID, two.ChargedQuota, two.UsageJSON, two.ChargeDimensionsJSON)
	require.ErrorIs(t, err, model.ErrZTAPISettlementPending)
	_, err = model.ReleaseZTAPIDispatchedRejectedSettlement(one.OperationID)
	require.NoError(t, err)
	_, err = model.FinalizeZTAPIRequestSettlement(two.OperationID, two.ChargedQuota+1, two.UsageJSON, two.ChargeDimensionsJSON)
	require.ErrorIs(t, err, model.ErrZTAPISettlementConflict)
	require.EqualValues(t, 2, calls.Load())
	require.Equal(t, model.ZTAPISettlementReleased, row(one.OperationID).Status)
	require.Equal(t, model.ZTAPISettlementSettled, row(two.OperationID).Status)
	require.Equal(t, two.ChargedQuota, row(two.OperationID).ChargedQuota)
	var count int64
	require.NoError(t, db.Model(&model.ZTAPIRequestSettlement{}).Where("user_id = ?", f.userID).Count(&count).Error)
	require.EqualValues(t, 2, count)
	require.NoError(t, db.Model(&model.ZTAPIRequestAttempt{}).Count(&count).Error)
	require.EqualValues(t, 2, count)
	var token model.Token
	require.NoError(t, db.First(&token, minted.Data.ID).Error)
	require.EqualValues(t, f.limit-two.ChargedQuota, token.RemainQuota)
	read("late_and_duplicate", remaining, true, 4)
	t.Logf("CLOCK duplicate_http=%d replays=2 identical=true settlements=2 pending=0 extra_debits=0", duplicate.Code)
}
