package model

import (
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

func TestZTAPIPendingTriageNeverReleasesUnobservedOrPartialStreams(t *testing.T) {
	cases := []struct {
		name, metadata, wire string
		status               int
		want                 string
	}{
		{"fast explicit rejection", `{"downstream_bytes_written":0,"upstream_attempt_ms":2999}`, "wire", 429, "A"},
		{"slow gateway", `{"downstream_bytes_written":0,"upstream_attempt_ms":3000}`, "wire", 502, "C"},
		{"slow rejection", `{"downstream_bytes_written":0,"upstream_attempt_ms":3000}`, "wire", 429, "C"},
		{"short gateway without known dispatch outcome", `{"downstream_bytes_written":0,"upstream_attempt_ms":100}`, "wire", 503, "C"},
		{"status unknown even on a fast failure", `{"downstream_bytes_written":0,"upstream_attempt_ms":100}`, "", 0, "C"},
		{"legacy rejection without duration", `{"downstream_bytes_written":0}`, "wire", 429, "C"},
		{"old timeout", `{}`, "", 0, "C"},
		{"partial text then upstream failure", `{"downstream_bytes_written":11,"upstream_terminal":"error","downstream_write_state":"not_completed"}`, "wire", 200, "C"},
		{"client disconnect", `{"downstream_bytes_written":0,"downstream_write_state":"disconnected"}`, "", 0, "C"},
		{"HTTP 200 without usage", `{"downstream_bytes_written":0}`, "wire", 200, "C"},
		{"fast first-frame response failure", `{"downstream_bytes_written":103,"responses_failed_before_output":true,"upstream_terminal":"response.failed","downstream_write_state":"not_completed","upstream_attempt_ms":2999}`, "wire", 200, "A"},
		{"fast zero-delivery response failure", `{"downstream_bytes_written":0,"upstream_terminal":"response.failed","downstream_write_state":"failed","upstream_attempt_ms":2999}`, "wire", 200, "A"},
		{"slow response failure", `{"downstream_bytes_written":100,"responses_failed_before_output":true,"upstream_terminal":"response.failed","downstream_write_state":"not_completed","upstream_attempt_ms":3000}`, "wire", 200, "C"},
		{"missing response terminal", `{"downstream_bytes_written":0,"upstream_terminal":"missing","downstream_write_state":"not_completed","upstream_attempt_ms":15}`, "wire", 200, "C"},
		{"response failure after delivery", `{"downstream_bytes_written":30,"upstream_terminal":"response.failed","downstream_write_state":"not_completed","upstream_attempt_ms":15}`, "wire", 200, "C"},
		{"response failure with usage observation", `{"downstream_bytes_written":0,"responses_failed_before_output":true,"upstream_terminal":"response.failed","downstream_write_state":"not_completed","upstream_attempt_ms":15,"usage_observations":1}`, "wire", 200, "C"},
		{"complete with raw usage", `{"downstream_write_state":"complete","unverified_usage_observation":{"raw_numeric_usage":{"input_tokens":3}}}`, "wire", 200, "B"},
		{"unpriced upstream work", `{"downstream_bytes_written":0,"unverified_usage_observation":{"raw_numeric_usage":{"input_tokens":3}}}`, "wire", 503, "C"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db, input := setupZTAPISettlement(t)
			require.NoError(t, db.AutoMigrate(&ZTAPIRequestAttempt{}, &ZTAPIPendingResolution{}))
			row, err := BeginZTAPIRequestSettlement(input)
			require.NoError(t, err)
			_, err = BeginZTAPIRequestAttempt(row.OperationID, 2, "test-credential-version", "/v1/responses")
			require.NoError(t, err)
			require.NoError(t, RecordZTAPIRequestAttemptResponse(row.OperationID, 1, 2, tc.status, tc.wire))
			var metadata map[string]any
			require.NoError(t, common.UnmarshalJsonStr(tc.metadata, &metadata))
			metadata["version"] = 1
			metadata["needs_supplier_statement"] = false
			encoded, err := common.Marshal(map[string]any{"ztapi_metering_evidence": metadata})
			require.NoError(t, err)
			row, err = PendZTAPIRequestSettlement(row.OperationID, string(encoded), ZTAPIMissingUpstreamBillingUnconfirmed)
			require.NoError(t, err)
			now := time.Now().Add(16 * time.Minute)
			result, err := InspectZTAPIPendingTriage(db, *row, now)
			require.NoError(t, err)
			require.Equal(t, tc.want, result.Tier)
			_, err = ReleaseZTAPITriagedPending(row.ID, 0, time.Now())
			require.Error(t, err, "observation window cannot be bypassed")
			_, err = ReleaseZTAPITriagedPending(row.ID, 0, now)
			if tc.want != "A" {
				require.ErrorIs(t, err, ErrZTAPISettlementConflict)
				assertZTAPISettlementBalances(t, db, *row, 800, 800)
				return
			}
			require.NoError(t, err)
			assertZTAPISettlementBalances(t, db, *row, 1000, 1000)
			var release ZTAPIPendingResolution
			require.NoError(t, db.Where("settlement_id = ?", row.ID).Take(&release).Error)
			require.Contains(t, release.ProofJSON, ZTAPIAutoUpstreamErrorSource)
			_, err = ReleaseZTAPITriagedPending(row.ID, 0, now)
			require.Error(t, err)
			assertZTAPISettlementBalances(t, db, *row, 1000, 1000)
		})
	}
}

func TestZTAPIPendingResponsesFailureRejectsAnyNonzeroOrOmittedUsage(t *testing.T) {
	n, ms, statement := int64(0), int64(15), false
	e := &types.ZTAPIMeteringEvidence{DownstreamBytesWritten: &n, UpstreamAttemptMS: &ms,
		NeedsSupplierStatement: &statement, UpstreamTerminal: "response.failed", DownstreamWriteState: "not_completed"}
	a := ZTAPIRequestAttempt{HTTPStatus: 200, Protocol: "/hub/v1/responses"}
	for _, body := range []string{
		`{"prompt_tokens":1}`,
		`{"input_tokens_details":{"cached_tokens":-1}}`,
		`{"ztapi_billing_dimension_evidence":{"dimensions":[{"dimension":"tool_search","quantity":1}]}}`,
		`{"ztapi_billing_dimension_evidence":{"omitted_dimensions":1}}`,
	} {
		require.False(t, ztapiPendingFastResponsesFailure(ZTAPIRequestSettlement{UsageJSON: body}, e, a))
	}
}

func TestZTAPIPendingXcloudZeroReceiptRequiresMatureAndFreshCollector(t *testing.T) {
	db, input := setupZTAPISettlement(t)
	require.NoError(t, db.AutoMigrate(&ZTAPIRequestAttempt{}, &ZTAPIPendingResolution{}))
	require.NoError(t, MigrateZTAPIXcloudSampleMargin(db))
	const source = "claude-sonnet-5-5"
	cred := strings.Repeat("a", 64)
	input.PublicModel = "zt-claude-sonnet-5.5"
	input.PriceSnapshotJSON = `{"SourceModel":"claude-sonnet-5-5","AllowedChannelIDs":[4]}`
	state := xcloudSampleRoute{SourceModel: source, ChannelID: 4, CredentialSHA256: cred, ObservedAt: time.Now().Unix()}
	require.NoError(t, db.Create(&state).Error)
	row, err := BeginZTAPIRequestSettlement(input)
	require.NoError(t, err)
	_, err = BeginZTAPIRequestAttempt(row.OperationID, 4, cred, "/v1/messages")
	require.NoError(t, err)
	require.NoError(t, RecordXcloudSampleWireID(db, row.ID, 4, cred, "exact-zero-row"))
	require.NoError(t, RecordZTAPIRequestAttemptResponse(row.OperationID, 1, 4, 502, "exact-zero-row"))
	row, err = PendZTAPIRequestSettlement(row.OperationID, `{"ztapi_metering_evidence":{"version":1,"downstream_bytes_written":0,"upstream_attempt_ms":40,"needs_supplier_statement":true}}`, ZTAPIMissingUpstreamBillingUnconfirmed)
	require.NoError(t, err)
	proof := ZTAPIXcloudZeroReceipt{LogID: 71, WireID: "exact-zero-row", Source: source, Group: "claude-max", CreatedAt: row.CreatedAt.Unix()}
	now := time.Now().Add(26 * time.Minute)
	_, err = ReleaseZTAPITriagedXcloudPending(row.ID, time.Now(), proof)
	require.ErrorIs(t, err, ErrZTAPISettlementConflict)
	_, err = ReleaseZTAPITriagedXcloudPending(row.ID, now, proof)
	require.ErrorIs(t, err, ErrZTAPISettlementConflict, "stale collector")
	require.NoError(t, db.Model(&state).Update("observed_at", now.Unix()).Error)
	wrong := proof
	wrong.Group = "wrong"
	_, err = ReleaseZTAPITriagedXcloudPending(row.ID, now, wrong)
	require.ErrorIs(t, err, ErrZTAPISettlementConflict)
	assertZTAPISettlementBalances(t, db, *row, 800, 800)
	_, err = ReleaseZTAPITriagedXcloudPending(row.ID, now, proof)
	require.NoError(t, err)
	assertZTAPISettlementBalances(t, db, *row, 1000, 1000)
	var sample xcloudSampleRequest
	require.NoError(t, db.Take(&sample, row.ID).Error)
	require.Equal(t, "no_charge", sample.Status)
}

func TestZTAPIPendingTriageBlocksPositiveXcloudDebitEvenThroughOriginalAPI(t *testing.T) {
	db, input := setupZTAPISettlement(t)
	require.NoError(t, db.AutoMigrate(&ZTAPIRequestAttempt{}, &ZTAPIPendingResolution{}))
	require.NoError(t, MigrateZTAPIXcloudSampleMargin(db))
	row, err := BeginZTAPIRequestSettlement(input)
	require.NoError(t, err)
	_, err = BeginZTAPIRequestAttempt(row.OperationID, 4, "test-credential-version", "/v1/messages")
	require.NoError(t, err)
	require.NoError(t, RecordZTAPIRequestAttemptResponse(row.OperationID, 1, 4, 502, "sample-wire"))
	row, err = PendZTAPIRequestSettlement(row.OperationID, `{"ztapi_metering_evidence":{"version":1,"downstream_bytes_written":0}}`, ZTAPIMissingUpstreamBillingUnconfirmed)
	require.NoError(t, err)
	require.NoError(t, db.Create(&xcloudSampleBill{SettlementID: row.ID, XcloudSampleDebit: XcloudSampleDebit{BillID: "paid-xc", CredentialSHA256: "test-credential-version", UpstreamRequestID: "sample-wire", CashMicroU: 14966}}).Error)
	admin := User{Username: "sample-operator", Role: common.RoleRootUser, Status: common.UserStatusEnabled, AffCode: "sample-operator"}
	require.NoError(t, db.Create(&admin).Error)
	tier, err := InspectZTAPIPendingTriage(db, *row, time.Now().Add(time.Hour))
	require.NoError(t, err)
	require.Equal(t, "C", tier.Tier)
	require.EqualValues(t, 14966, tier.CashMicroU)
	proof := ZTAPINoChargeProof{Source: "manual", ProofID: "claimed-zero", VerificationReference: "statement", Attempts: []ZTAPINoChargeAttempt{{Attempt: 1, ChannelID: 4, CredentialVersion: "test-credential-version", UpstreamRequestID: "sample-wire", VerificationReference: "statement"}}}
	_, err = ResolveZTAPIPendingNoCharge(row.ID, admin.Id, proof)
	require.ErrorIs(t, err, ErrZTAPISettlementConflict)
	assertZTAPISettlementBalances(t, db, *row, 800, 800)
}

func TestZTAPIPendingTriageUsesCurrentChannelMetadata(t *testing.T) {
	db, input := setupZTAPISettlement(t)
	require.NoError(t, db.AutoMigrate(&Channel{}, &ZTAPIRequestAttempt{}))
	require.NoError(t, MigrateZTAPIXcloudSampleMargin(db))
	base := "https://www.xcloudtoken.com/v1"
	require.NoError(t, db.Create(&Channel{Id: 61, Name: "regional pool", BaseURL: &base}).Error)
	row, err := BeginZTAPIRequestSettlement(input)
	require.NoError(t, err)
	_, err = BeginZTAPIRequestAttempt(row.OperationID, 61, "test-credential", "/v1/responses")
	require.NoError(t, err)
	require.NoError(t, RecordZTAPIRequestAttemptResponse(row.OperationID, 1, 61, 429, "supplier-wire"))
	row, err = PendZTAPIRequestSettlement(row.OperationID, `{"ztapi_metering_evidence":{"version":1,"downstream_bytes_written":0,"upstream_attempt_ms":25,"needs_supplier_statement":true}}`, ZTAPIMissingUpstreamBillingUnconfirmed)
	require.NoError(t, err)
	triage, err := InspectZTAPIPendingTriage(db, *row, time.Now().Add(16*time.Minute))
	require.NoError(t, err)
	require.True(t, triage.Xcloud)
	require.False(t, triage.CanRelease)
	replacement := "https://api.example.net"
	require.NoError(t, db.Model(&Channel{}).Where("id = ?", 61).Update("base_url", replacement).Error)
	triage, err = InspectZTAPIPendingTriage(db, *row, time.Now().Add(time.Hour))
	require.NoError(t, err)
	require.True(t, triage.Xcloud, "current channel cannot overwrite the dispatch snapshot")
	require.False(t, triage.CanRelease)
	require.False(t, IsZTAPIXcloudChannel(Channel{Id: 62, Name: "generic openai"}))
}
