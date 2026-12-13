package service

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

func TestZTAPIBackendP0DeliveryIsCapturedBeforeGatewayError(t *testing.T) {
	for _, delivered := range []string{"", "partial"} {
		t.Run(fmt.Sprintf("delivery_%d", len(delivered)), func(t *testing.T) {
			db, ctx, info := setupPendingDimensionBilling(t)
			info.ZTAPIMetering = &types.ZTAPIMeteringEvidence{Version: 1}
			if delivered != "" {
				_, err := ctx.Writer.WriteString(delivered)
				require.NoError(t, err)
			}
			RecordZTAPIAttemptDelivery(ctx, info, 3*time.Second, false)
			if delivered == "" {
				ctx.JSON(http.StatusBadGateway, map[string]string{"error": "gateway could not complete request"})
			}
			require.NoError(t, FinishZTAPIBilling(ctx, info))
			var row model.ZTAPIRequestSettlement
			require.NoError(t, db.Where("request_id = ?", info.RequestId).Take(&row).Error)
			var saved struct {
				Metering types.ZTAPIMeteringEvidence `json:"ztapi_metering_evidence"`
			}
			require.NoError(t, common.UnmarshalJsonStr(row.UsageJSON, &saved))
			require.NotNil(t, saved.Metering.DownstreamBytesWritten)
			require.EqualValues(t, len(delivered), *saved.Metering.DownstreamBytesWritten)
			require.NotNil(t, saved.Metering.UpstreamAttemptMS)
			require.EqualValues(t, 3000, *saved.Metering.UpstreamAttemptMS)
		})
	}
}

func TestZTAPIBackendP0VerifiedXcloudActualCanExceedReservation(t *testing.T) {
	oldDB, oldLogDB := model.DB, model.LOG_DB
	t.Cleanup(func() { model.DB, model.LOG_DB = oldDB, oldLogDB })
	db, user, token := setupServiceTokenQuotaTest(t)
	model.LOG_DB = db
	require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Log{}, &model.ZTAPIRequestSettlement{}, &model.ZTAPIRequestAttempt{},
		&model.ZTAPISettlementFinalizationIntent{}, &model.ZTAPISettlementLogOutbox{}, &model.ZTAPISettlementLogReceipt{}))
	require.NoError(t, model.MigrateZTAPIAttemptBilling(db))
	require.NoError(t, model.MigrateZTAPISupplierRefund(db))
	require.NoError(t, model.MigrateZTAPIFinanceAlerts(db))

	const key = "fixture-key"
	const wire = "fixture-reviewed-wire"
	const source = "claude-opus-5-5"
	const public = "zt-claude-opus-5.5"
	base := ztapiXcloudAutoReconcileOrigin
	require.NoError(t, db.Create(&model.Channel{Id: 6, Name: "fixture", Key: key, Type: 1, Status: 1, BaseURL: &base}).Error)
	snapshot, err := common.Marshal(relaycommon.ZTAPIPublicationSnapshot{
		PublicName: public, SourceModel: source, Version: 1, Modality: "text", PriceSourceID: 1, PriceSourceVersion: 1,
		AllowedChannelIDs: []int{6}, BillingDimensions: []string{"input_tokens", "output_tokens"},
		SaleUSD: map[string]string{"input_tokens": "2", "output_tokens": "20"},
	})
	require.NoError(t, err)
	row, err := model.BeginZTAPIRequestSettlement(model.ZTAPIRequestSettlement{
		OperationID: "fixture-extra-debit", RequestID: "fixture-extra-usage", UserID: user.Id, TokenID: token.Id,
		PublicModel: public, TokenUnlimited: token.UnlimitedQuota, ReservedQuota: 20, PriceSnapshotJSON: string(snapshot),
	})
	require.NoError(t, err)
	attempt, err := model.BeginZTAPIRequestAttempt(row.OperationID, 6, fmt.Sprintf("%x", sha256.Sum256([]byte(key))), "/v1/chat/completions")
	require.NoError(t, err)
	require.NoError(t, model.RecordZTAPIRequestAttemptResponse(row.OperationID, attempt.Attempt, 6, http.StatusOK, wire))
	_, err = model.PendZTAPIRequestSettlement(row.OperationID, "{}", model.ZTAPIMissingUpstreamBillingUnconfirmed)
	require.NoError(t, err)

	group := "unrelated"
	client := &http.Client{Transport: healthWorkerTransport(func(r *http.Request) (*http.Response, error) {
		body := fmt.Sprintf(`{"success":true,"data":[{"id":5,"type":2,"quota":100,"prompt_tokens":10,"completion_tokens":20,"model_name":%q,"request_id":%q,"created_at":%d,"group":%q}]}`, source, wire, attempt.CreatedAt.Unix(), group)
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	now := time.Now().Add(3 * time.Minute)
	got, err := ReconcileZTAPIXcloudPendingOnce(context.Background(), db, client, now)
	require.NoError(t, err)
	require.Zero(t, got)
	group = "new-vip"
	got, err = ReconcileZTAPIXcloudPendingOnce(context.Background(), db, client, now)
	require.NoError(t, err)
	require.Equal(t, 1, got)
	require.NoError(t, db.Take(row, row.ID).Error)
	require.Equal(t, model.ZTAPISettlementSettled, row.Status)
	require.EqualValues(t, 210, row.ChargedQuota)
	require.False(t, row.CacheSyncPending)
	require.NoError(t, db.Take(user, user.Id).Error)
	require.EqualValues(t, -110, user.Quota)
	require.EqualValues(t, 210, user.UsedQuota)
	require.True(t, user.DebtSuspended)
	var latest model.BalanceLedger
	require.NoError(t, db.Where("user_id = ?", user.Id).Order("id DESC").First(&latest).Error)
	require.EqualValues(t, user.Quota, latest.BalanceAfter)
	got, err = ReconcileZTAPIXcloudPendingOnce(context.Background(), db, client, now)
	require.NoError(t, err)
	require.Zero(t, got, "one receipt must never apply twice")
}
