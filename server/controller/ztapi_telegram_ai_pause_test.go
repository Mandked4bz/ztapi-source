package controller

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
)

func TestS90R22InFlight(t *testing.T) {
	f := newZTAPIHealthE2EFixture(t)
	require.NoError(t, model.MigrateZTAPIClientTrials(f.db))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	gen := strings.Repeat("a", 64)
	pause := filepath.Join(t.TempDir(), "pause")
	t.Setenv("TELEGRAM_AI_ALLOW_UIDS", strconv.Itoa(f.user.Id))
	t.Setenv("TELEGRAM_AI_ENABLED", "true")
	t.Setenv("TELEGRAM_AI_PAUSE_FILE", pause)
	var err error
	f.token, err = model.OpenTelegramWallet(ctx, &f.user, gen, []string{f.publicName})
	require.NoError(t, err)
	pub, err := model.GetZTAPIRuntimePublication(f.publicName)
	require.NoError(t, err)
	const path = "/v1/chat/completions"
	f.queue(ztapiE2ESuccess(path))
	send := func(task string) *httptest.ResponseRecorder {
		job, rid := relaycommon.WithTelegramTask(ctx, sha256.Sum256([]byte(task)))
		job = relaycommon.WithTelegramWallet(job, relaycommon.TelegramWalletScope{
			UID: f.user.Id, TokenID: f.token.Id, Generation: gen, Model: f.publicName,
			Path: path, Price: fmt.Sprintf("ztapi-snapshot-%d", pub.SnapshotID), RequestID: rid})
		body := fmt.Sprintf(`{"model":%q,"max_tokens":64,"messages":[{"role":"user","content":"Say hello."}]}`, f.publicName)
		r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)).WithContext(job)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Request-ID", rid)
		rec := httptest.NewRecorder()
		f.router.ServeHTTP(rec, r)
		return rec
	}
	// The local supplier takes f.mu before replying. Hold it until the
	// second task has crossed the same gateway's authentication boundary.
	first := make(chan *httptest.ResponseRecorder, 1)
	func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		go func() { first <- send("before") }()
		select {
		case rec := <-first:
			t.Fatalf("first task did not dispatch: %d %s", rec.Code, rec.Body.String())
		case <-time.After(20 * time.Millisecond):
		}
		require.Eventually(t, func() bool { return f.calls.Load() == 1 }, 3*time.Second, time.Millisecond)
		require.NoError(t, os.WriteFile(pause, nil, 0600))
		blocked := send("after")
		require.Equal(t, http.StatusUnauthorized, blocked.Code)
	}()
	rec := <-first
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	WaitForControllerWorkers(t)
	var rows []model.ZTAPIRequestSettlement
	require.NoError(t, f.db.Find(&rows).Error)
	require.Len(t, rows, 1)
	row := rows[0]
	require.Equal(t, model.ZTAPISettlementSettled, row.Status)
	require.Equal(t, f.token.Id, row.TokenID)
	require.EqualValues(t, 17, row.ChargedQuota)
	require.EqualValues(t, 1, f.calls.Load())
	require.EqualValues(t, ztapiE2EInitialQuota-17, f.balances(t).UserQuota)
	t.Logf("upstream=1 settled=1 debit=%d next=401", row.ChargedQuota)
}
