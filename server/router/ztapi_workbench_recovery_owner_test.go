package router

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestWorkbenchRecoveryOwner(t *testing.T) {
	testWorkbenchRecoveryOwner(t, func(t *testing.T, route m2MediaRoute) m2MediaFixture { return newM2MediaFixture(t, route) })
}

// Exercise the actual reservation transaction and HTTP subscribe handler. The
// same fixture runs against SQLite and isolated MySQL 8.4 / Redis 7.4.
func testWorkbenchRecoveryOwner(t *testing.T, fixture func(*testing.T, m2MediaRoute) m2MediaFixture) {
	t.Helper()
	const cap = model.ZTAPIWorkbenchMaxRetryCap
	for _, name := range []string{"history-and-task-cap", "reserved-replacement", "pending-replacement", "older-replacement", "exposure-cap", "concurrent-recovery"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("ZTAPI_WORKBENCH_SINGLE_UPLOAD", "true")
			route := m2MediaRoute{"zt-claude-opus-5.5", "claude-opus-5-5", "claude-opus-5-5", model.ZTAPIProviderAnthropic, "messages", "messages", "https://fast.qianxing.pro", "/v1/messages", 14, 6656}
			f := fixture(t, route)
			key := catalogSyncMint(t, f)
			var token model.Token
			require.NoError(t, f.db.Where("user_id = ?", f.userID).Take(&token).Error)
			const limit = int64(100_000_000)
			// Seed only the isolated fixture's balances; all subsequent debits and
			// releases use the real settlement/ledger transaction.
			require.NoError(t, f.db.Model(&model.User{}).Where("id = ?", f.userID).Update("quota", limit).Error)
			require.NoError(t, f.db.Model(&model.Token{}).Where("id = ?", token.Id).Update("remain_quota", limit).Error)
			proof := strings.Repeat("a", 64)
			type source struct {
				row  model.ZTAPIRequestSettlement
				step string
			}
			reserve := func(task, step, retry string, quota, retryCap int64) ([]model.ZTAPIRequestSettlement, error) {
				hold := uuid.NewString()
				row := model.ZTAPIRequestSettlement{OperationID: hold, RequestID: hold, UserID: f.userID, TokenID: token.Id,
					PublicModel: route.public, PriceSnapshotJSON: `{"version":1,"input":1}`, ReservedQuota: quota}
				return model.BeginZTAPIWorkbenchFused(model.ZTAPIWorkbenchParentScope{}, task, limit,
					[]model.ZTAPIWorkbenchLeg{{Stage: "main", Settlement: row, Native: &model.ZTAPIWorkbenchNativeBounds{
						BodySHA256: common.HashZTAPIKey("recovery-fixture"), OutboundBytes: 128, MaxOutput: 128, Messages: true}}},
					model.ZTAPIWorkbenchFusedAttempt{Hold: hold, TaskID: task, StepID: step, ResumeHash: common.HashZTAPIKey(proof), RetryOf: retry, RetryCap: retryCap})
			}
			pending := func(task string, quota int64) source {
				t.Helper()
				step := uuid.NewString()
				rows, err := reserve(task, step, "", quota, 0)
				require.NoError(t, err)
				require.Len(t, rows, 1)
				_, err = model.BeginZTAPIRequestAttempt(rows[0].OperationID, route.channel, "fixture-only", "messages")
				require.NoError(t, err)
				row, err := model.PendZTAPIRequestSettlement(rows[0].OperationID, "{}", model.ZTAPIMissingUpstreamBillingUnconfirmed)
				require.NoError(t, err)
				require.NoError(t, model.MarkZTAPIWorkbenchFusedFault(context.Background(), *row))
				return source{*row, step}
			}
			subscribe := func(s source, want bool) {
				t.Helper()
				var before, after model.User
				require.NoError(t, f.db.First(&before, f.userID).Error)
				var ledgersBefore, ledgersAfter int64
				require.NoError(t, f.db.Model(&model.BalanceLedger{}).Count(&ledgersBefore).Error)
				rec := catalogSyncPost(t, f, key, "/messages/subscribe", fmt.Sprintf(`{"task":%q,"hold":%q,"after_seq":0}`, s.row.WorkbenchTaskID, s.row.OperationID),
					map[string]string{"X-ZTAPI-Workbench-Fused": "single-v1", "X-ZTAPI-Workbench-Proof": proof})
				require.Equal(t, 410, rec.Code, rec.Body.String())
				require.Equal(t, "pending", rec.Header().Get("X-ZTAPI-Workbench-Settlement"))
				if want {
					require.Equal(t, "pending-ended", rec.Header().Get("X-ZTAPI-Workbench-Recovery"))
					require.Equal(t, fmt.Sprint(s.row.ReservedQuota), rec.Header().Get("X-ZTAPI-Workbench-Reserved-Quota"))
				} else {
					require.Empty(t, rec.Header().Get("X-ZTAPI-Workbench-Recovery"))
					require.Empty(t, rec.Header().Get("X-ZTAPI-Workbench-Reserved-Quota"))
				}
				require.NoError(t, f.db.First(&after, f.userID).Error)
				require.Equal(t, before.Quota, after.Quota)
				require.NoError(t, f.db.Model(&model.BalanceLedger{}).Count(&ledgersAfter).Error)
				require.Equal(t, ledgersBefore, ledgersAfter)
			}
			retry := func(s source, retryCap int64) ([]model.ZTAPIRequestSettlement, error) {
				return reserve(s.row.WorkbenchTaskID, s.step, s.row.OperationID, s.row.ReservedQuota, retryCap)
			}
			settle := func(row model.ZTAPIRequestSettlement) {
				t.Helper()
				got, err := model.FinalizeZTAPIRequestSettlement(row.OperationID, 1, `{"input":1}`, `[{"dimension":"input_tokens","units":"1","unit_quota":"1","charged_quota":1}]`)
				require.NoError(t, err)
				require.Equal(t, model.ZTAPISettlementSettled, got.Status)
			}
			admit := func(s source) model.ZTAPIRequestSettlement {
				t.Helper()
				rows, err := retry(s, cap)
				require.NoError(t, err)
				require.Len(t, rows, 1)
				return rows[0]
			}
			deny := func(s source, retryCap int64, expected error) {
				t.Helper()
				var before, after model.User
				require.NoError(t, f.db.First(&before, f.userID).Error)
				rows, err := retry(s, retryCap)
				require.ErrorIs(t, err, expected)
				require.Empty(t, rows)
				require.NoError(t, f.db.First(&after, f.userID).Error)
				require.Equal(t, before.Quota, after.Quota, "rejected attempt must not debit")
			}
			taskA := uuid.NewString()
			quota := int64(100_000)
			if name == "exposure-cap" {
				quota = 4_000_000
			}
			first := pending(taskA, quota)
			subscribe(first, true)
			var owners int64
			require.NoError(t, f.db.Model(&model.ZTAPIWorkbenchRecoveryOwner{}).Count(&owners).Error)
			require.Zero(t, owners, "advisory check must not create an owner")
			r1 := admit(first)
			subscribe(first, false)
			if name == "reserved-replacement" || name == "pending-replacement" || name == "older-replacement" {
				if name == "pending-replacement" {
					_, err := model.PendZTAPIRequestSettlement(r1.OperationID, "{}", model.ZTAPIMissingUpstreamBillingUnconfirmed)
					require.NoError(t, err)
				}
				if name == "older-replacement" {
					// Simulate a legacy owner pointer that no longer identifies an
					// earlier outstanding replacement; history must still block.
					require.NoError(t, f.db.Model(&model.ZTAPIWorkbenchRecoveryOwner{}).Where("user_id = ?", f.userID).Updates(map[string]any{"original": "", "replacement": ""}).Error)
				}
				other := pending(uuid.NewString(), quota)
				subscribe(other, false)
				deny(other, cap, model.ErrZTAPIWorkbenchRecoveryDenied)
				return
			}
			settle(r1)
			deny(first, cap, model.ErrZTAPIWorkbenchRecoveryDenied)
			if name == "exposure-cap" {
				// Exact quota units: 4m + 4m + 2m = 20 U.
				settle(admit(pending(uuid.NewString(), 4_000_000)))
				exact := pending(uuid.NewString(), 2_000_000)
				subscribe(exact, true)
				settle(admit(exact))
				over := pending(uuid.NewString(), 1)
				subscribe(over, false)
				deny(over, cap, model.ErrZTAPIWorkbenchRecoveryCap)
				return
			}
			if name == "concurrent-recovery" {
				a, b := pending(uuid.NewString(), quota), pending(uuid.NewString(), quota)
				results := make(chan error, 2)
				start := make(chan struct{})
				for _, s := range []source{a, b} {
					go func(s source) { <-start; _, err := retry(s, cap); results <- err }(s)
				}
				close(start)
				e1, e2 := <-results, <-results
				if e1 != nil {
					e1, e2 = e2, e1
				}
				require.NoError(t, e1)
				require.ErrorIs(t, e2, model.ErrZTAPIWorkbenchRecoveryDenied)
				return
			}
			second := pending(taskA, quota)
			subscribe(second, true)
			deny(second, 1, model.ErrZTAPIWorkbenchRecoveryCap)
			settle(admit(second))
			third := pending(taskA, quota)
			subscribe(third, false)
			deny(third, cap, model.ErrZTAPIWorkbenchRecoveryCap)
			for range 2 {
				s := pending(uuid.NewString(), quota)
				subscribe(s, true)
				settle(admit(s))
			}
			fifth := pending(uuid.NewString(), quota)
			subscribe(fifth, false)
			deny(fifth, cap, model.ErrZTAPIWorkbenchRecoveryCap)
			var user model.User
			var ledger model.BalanceLedger
			require.NoError(t, f.db.First(&user, f.userID).Error)
			require.NoError(t, f.db.Where("user_id = ?", f.userID).Order("id DESC").First(&ledger).Error)
			require.EqualValues(t, user.Quota, ledger.BalanceAfter)
		})
	}
}
