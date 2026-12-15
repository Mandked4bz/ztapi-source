package model

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSupportXcloudBillingUsesSingleCollectedDebitAndNeverOverchargesHold(t *testing.T) {
	db, input := setupZTAPISettlement(t)
	require.NoError(t, db.AutoMigrate(&Channel{}, &ZTAPIRequestAttempt{}, &ZTAPIPendingResolution{}))
	require.NoError(t, MigrateZTAPIXcloudSampleMargin(db))
	require.NoError(t, MigrateZTAPISupplierRefund(db))
	require.NoError(t, MigrateZTAPISettlementLogOutbox(db))
	require.NoError(t, db.Create(&Channel{Id: 4}).Error)
	source, credential := "claude-sonnet-5-5", strings.Repeat("c", 64)
	input.PublicModel = "zt-claude-sonnet-5.5"
	input.PriceSnapshotJSON = `{"SourceModel":"claude-sonnet-5-5","AllowedChannelIDs":[4]}`
	route := xcloudSampleRoute{SourceModel: source, ChannelID: 4, CredentialSHA256: credential, ObservedAt: time.Now().Unix()}
	require.NoError(t, db.Create(&route).Error)
	row, err := BeginZTAPIRequestSettlement(input)
	require.NoError(t, err)
	a, err := BeginZTAPIRequestAttempt(row.OperationID, 4, credential, "/v1/messages")
	require.NoError(t, err)
	require.NoError(t, RecordZTAPIRequestAttemptResponse(row.OperationID, 1, 4, 200, "sample-wire"))
	require.NoError(t, db.Take(a, a.ID).Error)
	row, err = PendZTAPIRequestSettlement(row.OperationID, "{}", ZTAPIMissingUpstreamBillingUnconfirmed)
	require.NoError(t, err)
	require.NoError(t, RecordXcloudSampleWireID(db, row.ID, 4, credential, a.UpstreamRequestID))
	evidence := ZTAPISettlementEvidence{FinalAttempt: 1, ConsumeLog: Log{
		UserId: row.UserID, TokenId: row.TokenID, RequestId: row.RequestID, ModelName: row.PublicModel, Quota: 100,
		Type: LogTypeConsume, ChannelId: 4, CreatedAt: row.CreatedAt.Unix(), PromptTokens: 100, UpstreamRequestId: a.UpstreamRequestID,
	}}
	now := time.Now().Add(4 * time.Second)
	resolve := func(cash, charge int64) (*ZTAPIRequestSettlement, error) {
		return FinalizeZTAPISupportSampledBilling(*row, *a, "fixture-bill", cash, charge,
			settlementReplayUsage, settlementReplayDimensions, evidence, now)
	}
	_, err = resolve(80, 100)
	require.ErrorIs(t, err, ErrZTAPISettlementConflict, "a readback alone never fabricates a collector debit")
	debit := XcloudSampleDebit{BillID: "fixture-bill", CredentialSHA256: credential, UpstreamRequestID: a.UpstreamRequestID,
		SourceModel: source, Group: "claude-max", CashMicroU: 80, EvidenceSHA256: strings.Repeat("b", 64)}
	require.NoError(t, RecordXcloudSampleDebit(db, debit))
	_, err = resolve(81, 100)
	require.ErrorIs(t, err, ErrZTAPISettlementConflict)
	_, err = resolve(80, 201)
	require.ErrorIs(t, err, ErrZTAPISettlementConflict)
	assertZTAPISettlementBalances(t, db, *row, 800, 800)
	settled, err := resolve(80, 100)
	require.NoError(t, err)
	require.Equal(t, ZTAPISettlementSettled, settled.Status)
	assertZTAPISettlementBalances(t, db, *settled, 900, 900)
	_, err = resolve(80, 100)
	require.ErrorIs(t, err, ErrZTAPISettlementConflict)
	assertZTAPISettlementBalances(t, db, *settled, 900, 900)
	require.NoError(t, db.Take(&route, "channel_id = ? AND source_model = ?", 4, source).Error)
	require.Zero(t, route.PausedSettlementID)
}
