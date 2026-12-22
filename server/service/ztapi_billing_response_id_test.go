package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestZTAPIWorkbenchXcloudBillingResponseID(t *testing.T) {
	// Previously matched Xcloud bills have 27 decimal digits and 12 letters.
	xcID := strings.Repeat("7", 27) + "aBcDeFgHiJkL"
	mixedID := "202611180423471234567890123" + "a9d6c4mQceWJ"
	const origin = "www.xcloudtoken.com"
	const chat = "/v1/chat/completions"
	for _, tc := range []struct {
		name, method, scheme, host, path, want string
		alias                                  []string
	}{
		{"xcloud alias", "POST", "https", origin, chat, xcID, []string{xcID}},
		{"alphanumeric Xcloud suffix", "POST", "https", origin, chat, mixedID, []string{mixedID}},
		{"no letter in Xcloud suffix", "POST", "https", origin, chat, "", []string{strings.Repeat("7", 39)}},
		{"short Xcloud suffix", "POST", "https", origin, chat, "", []string{mixedID[:len(mixedID)-1]}},
		{"Xcloud alias with non-ASCII letter", "POST", "https", origin, chat, "", []string{mixedID[:len(mixedID)-1] + "\u00c9"}},
		{"responses alias", "POST", "https", origin, "/v1/responses", xcID, []string{xcID}},
		{"duplicate header", "POST", "https", origin, chat, "", []string{xcID, xcID}},
		{"secret-like value", "POST", "https", origin, chat, "", []string{"sk-zt-synthetic-only"}},
		{"multiple comma values", "POST", "https", origin, chat, "", []string{xcID + ", " + xcID}},
		{"missing header", "POST", "https", origin, chat, "", nil},
		{"native messages alias", "POST", "https", origin, "/v1/messages", xcID, []string{xcID}},
		{"unrelated path", "POST", "https", origin, "/v1/messages/count_tokens", "", []string{xcID}},
		{"encoded path", "POST", "https", origin, "/v1/%63hat/completions", "", []string{xcID}},
		{"differing host", "POST", "https", origin + ".fixture.invalid", chat, "", []string{xcID}},
		{"untrusted protocol", "POST", "http", origin, chat, "", []string{xcID}},
		{"untrusted host port", "POST", "https", origin + ":8443", chat, "", []string{xcID}},
		{"incorrect method", "GET", "https", origin, chat, "", []string{xcID}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := ztapiXcloudWorkbenchRequestID(tc.method, tc.scheme, tc.host, tc.path, tc.alias)
			if got != tc.want {
				t.Errorf("receipt selection = %q; want %q", got, tc.want)
			}
		})
	}
}

func TestObserveWorkbenchXcloudNativeMessagesWire(t *testing.T) {
	db, user, token := setupServiceTokenQuotaTest(t)
	require.NoError(t, db.AutoMigrate(&model.ZTAPIRequestSettlement{}, &model.ZTAPIRequestAttempt{}))
	require.NoError(t, model.MigrateZTAPIXcloudSampleMargin(db))
	cred := strings.Repeat("a", 64)
	require.NoError(t, model.ObserveXcloudSamplePoll(db, "claude-sonnet-5-5", 4, cred, time.Now().UTC()))
	row, err := model.BeginZTAPIRequestSettlement(model.ZTAPIRequestSettlement{OperationID: "messages-xc-wire", RequestID: "messages-xc-request", UserID: user.Id, TokenID: token.Id, PublicModel: "zt-claude-sonnet-5.5", PriceSnapshotJSON: `{"SourceModel":"claude-sonnet-5-5","AllowedChannelIDs":[4]}`, ReservedQuota: 10, TokenUnlimited: token.UnlimitedQuota})
	require.NoError(t, err)
	a, err := model.BeginZTAPIRequestAttempt(row.OperationID, 4, cred, "/v1/messages")
	require.NoError(t, err)
	row.WorkbenchTaskID = "fixture-task"
	s := &ztapiDurableBilling{row: row, attempt: a}
	wire := strings.Repeat("7", 27) + "a9b8c7d6e5f4"
	resp := &http.Response{Request: httptest.NewRequest(http.MethodPost, "https://www.xcloudtoken.com/v1/messages", nil), StatusCode: 200, Header: http.Header{common.RequestIdKey: {wire}, "X-Request-Id": {"unrelated-trace"}}}
	require.NoError(t, ObserveZTAPIBillingResponse(&relaycommon.RelayInfo{Billing: s, IsStream: true}, resp))
	var stored model.ZTAPIRequestAttempt
	require.NoError(t, db.Take(&stored, a.ID).Error)
	require.Equal(t, wire, stored.UpstreamRequestID)
	matched, err := model.XcloudSampleMatch(db, "claude-sonnet-5-5", 4, cred, wire)
	require.NoError(t, err)
	require.True(t, matched)
}
