package service

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
)

func TestZTAPIQianxingBillingRequestID(t *testing.T) {
	const h = "X-New-Api-Request-Id"
	const wire = "202612160317101944525968268d9d6AP8YPEtC"
	const one = common.RequestIdKey
	for _, tc := range []struct {
		name, url, method, path string
		channel                 int
		header                  http.Header
		want                    string
		invalid                 bool
	}{
		{"responses", "https://fast.qianxing.pro/v1/responses", "POST", "/v1/responses", 13, http.Header{h: {wire}}, wire, false},
		{"messages", "https://qianxing.pro/v1/messages", "POST", "/v1/messages", 14, http.Header{h: {wire}}, wire, false},
		{"chat", "https://fast.qianxing.pro/v1/chat/completions", "POST", "/v1/chat/completions", 14, http.Header{h: {wire}}, wire, false},
		{"oneapi only", "https://fast.qianxing.pro/v1/responses", "POST", "/v1/responses", 13, http.Header{one: {wire}}, wire, false},
		{"both agree", "https://qianxing.pro/v1/messages", "POST", "/v1/messages", 14, http.Header{h: {wire}, one: {wire}}, wire, false},
		{"conflicting aliases", "https://fast.qianxing.pro/v1/responses", "POST", "/v1/responses", 13, http.Header{h: {wire}, one: {"different-wire"}}, "", true},
		{"oneapi multiple", "https://fast.qianxing.pro/v1/responses", "POST", "/v1/responses", 13, http.Header{h: {wire}, one: {wire, wire}}, "", true},
		{"oneapi duplicate casing", "https://fast.qianxing.pro/v1/responses", "POST", "/v1/responses", 13, http.Header{one: {wire}, "x-oneapi-request-id": {wire}}, "", true},
		{"oneapi secret prefix", "https://fast.qianxing.pro/v1/responses", "POST", "/v1/responses", 13, http.Header{one: {"bearer-test"}}, "", true},
		{"oneapi empty present", "https://fast.qianxing.pro/v1/responses", "POST", "/v1/responses", 13, http.Header{h: {wire}, one: {""}}, "", true},
		{"oneapi uncontrolled origin", "https://example.test/v1/responses", "POST", "/v1/responses", 13, http.Header{one: {wire}}, "", false},
		{"untrusted host", "https://fast.qianxing.pro.example.test/v1/responses", "POST", "/v1/responses", 13, http.Header{h: {wire}}, "", false},
		{"redirect path", "https://fast.qianxing.pro/v1/messages", "POST", "/v1/responses", 13, http.Header{h: {wire}}, "", false},
		{"unmanaged route", "https://fast.qianxing.pro/v1/responses", "POST", "/v1/responses", 2, http.Header{h: {wire}}, "", false},
		{"insecure scheme", "http://fast.qianxing.pro/v1/responses", "POST", "/v1/responses", 13, http.Header{h: {wire}}, "", false},
		{"multiple values", "https://fast.qianxing.pro/v1/responses", "POST", "/v1/responses", 13, http.Header{h: {wire, wire}}, "", true},
		{"mixed case duplicate", "https://fast.qianxing.pro/v1/responses", "POST", "/v1/responses", 13, http.Header{h: {wire}, "x-new-api-request-id": {wire}}, "", true},
		{"combined values", "https://fast.qianxing.pro/v1/responses", "POST", "/v1/responses", 13, http.Header{h: {wire + ", " + wire}}, "", true},
		{"secret prefix", "https://fast.qianxing.pro/v1/responses", "POST", "/v1/responses", 13, http.Header{h: {"SK-ab"}}, "", true},
		{"echoed credential", "https://fast.qianxing.pro/v1/responses", "POST", "/v1/responses", 13, http.Header{h: {"id.fixture-credential"}}, "", true},
		{"unavailable", "https://fast.qianxing.pro/v1/responses", "POST", "/v1/responses", 13, nil, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resp := &http.Response{Request: httptest.NewRequest(tc.method, tc.url, nil), Header: tc.header}
			got, invalid := ztapiQianxingBillingRequestID(resp, tc.channel, tc.path, "fixture-credential")
			require.Equal(t, tc.want, got)
			require.Equal(t, tc.invalid, invalid)
		})
	}
}

func TestZTAPIObservePersistsQianxingStatementWireID(t *testing.T) {
	for _, tc := range []struct {
		channel int
		path    string
	}{{13, "/v1/responses"}, {14, "/v1/messages"}, {14, "/v1/chat/completions"}} {
		t.Run(tc.path, func(t *testing.T) {
			db, user, token := setupServiceTokenQuotaTest(t)
			require.NoError(t, db.AutoMigrate(&model.ZTAPIRequestSettlement{}, &model.ZTAPIRequestAttempt{}))
			row, err := model.BeginZTAPIRequestSettlement(model.ZTAPIRequestSettlement{
				OperationID: "qianxing-header-op", RequestID: "qianxing-header-local-id",
				UserID: user.Id, TokenID: token.Id, PublicModel: "zt-gpt-6.3-astra",
				TokenUnlimited: token.UnlimitedQuota, PriceSnapshotJSON: `{}`, ReservedQuota: 10,
			})
			require.NoError(t, err)
			attempt, err := model.BeginZTAPIRequestAttempt(row.OperationID, tc.channel, "credential-fixture", tc.path)
			require.NoError(t, err)
			s := &ztapiDurableBilling{row: row, attempt: attempt}
			info := &relaycommon.RelayInfo{Billing: s, IsStream: true}
			wire := fmt.Sprintf("statement-wire-id-%d", tc.channel)
			resp := &http.Response{Request: httptest.NewRequest(http.MethodPost, "https://fast.qianxing.pro"+tc.path, nil),
				StatusCode: http.StatusOK, Header: http.Header{common.RequestIdKey: {wire}, "X-Request-Id": {"different-trace-id"}}}
			require.NoError(t, ObserveZTAPIBillingResponse(info, resp))
			var stored model.ZTAPIRequestAttempt
			require.NoError(t, db.First(&stored, attempt.ID).Error)
			require.Equal(t, wire, stored.UpstreamRequestID)
			require.Equal(t, http.StatusOK, stored.HTTPStatus)
			require.True(t, s.qianxingReceiptAttempts[attempt.Attempt])
		})
	}
}
