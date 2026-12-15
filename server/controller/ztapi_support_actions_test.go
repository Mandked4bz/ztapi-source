package controller

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/support/bridgeapi"
	"github.com/stretchr/testify/require"
)

func TestSupportActionsPrivateSignatureAndReplay(t *testing.T) {
	const body = `{"action":"public_reconcile_request","id":"ba2f6757-c5bf-48ac-b0ee-83859443130f"}`
	now := time.Unix(1800000000, 0)
	secret := bytes.Repeat([]byte{'k'}, 32)
	claimed := map[string]bool{}
	var calls int
	var storageFailure bool
	handler := supportActionsHandler(secret, func() time.Time { return now }, func(_ context.Context, n string) (bool, error) {
		if storageFailure {
			return false, errors.New("fixture unavailable")
		}
		if claimed[n] {
			return false, nil
		}
		claimed[n] = true
		return true, nil
	}, func(_ context.Context, r bridgeapi.ActionRequest) bridgeapi.ActionResult {
		require.True(t, r.Valid())
		calls++
		return bridgeapi.ActionResult{State: "still_pending"}
	})
	run := func(nonce, raw string, adjust func(*http.Request)) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", bridgeapi.ActionsPath, strings.NewReader(raw))
		r.RemoteAddr = "172.18.0.2:30042"
		stamp := strconv.FormatInt(now.Unix(), 10)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set(bridgeapi.HeaderTimestamp, stamp)
		r.Header.Set(bridgeapi.HeaderNonce, nonce)
		r.Header.Set(bridgeapi.HeaderSignature, bridgeapi.Signature(secret, stamp, nonce, r.Method, r.URL.Path, []byte(raw)))
		if adjust != nil {
			adjust(r)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	require.Equal(t, 404, run(strings.Repeat("1", 32), body, func(r *http.Request) {
		r.RemoteAddr = "203.0.113.9:30300"
		r.Header.Set("X-Forwarded-For", "172.18.0.2")
	}).Code)
	require.Equal(t, 401, run(strings.Repeat("2", 32), body, func(r *http.Request) {
		r.Header.Set("Cookie", "session=fixture")
	}).Code)
	require.Equal(t, 401, run(strings.Repeat("3", 32), body, func(r *http.Request) {
		r.Header.Set(bridgeapi.HeaderSignature, strings.Repeat("0", 64))
	}).Code)
	require.Equal(t, 401, run(strings.Repeat("4", 32), body, func(r *http.Request) {
		stamp := strconv.FormatInt(now.Unix()-91, 10)
		r.Header.Set(bridgeapi.HeaderTimestamp, stamp)
		r.Header.Set(bridgeapi.HeaderSignature, bridgeapi.Signature(secret, stamp, strings.Repeat("4", 32), r.Method, r.URL.Path, []byte(body)))
	}).Code)
	require.Equal(t, 413, run(strings.Repeat("5", 32), strings.Repeat("x", bridgeapi.MaxActionBody+1), nil).Code)
	require.Equal(t, 400, run(strings.Repeat("6", 32), strings.Replace(body, `"id":`, `"charge":1,"id":`, 1), nil).Code)
	require.Equal(t, 400, run(strings.Repeat("6", 32), strings.Replace(body, `"id":`, `"id":"fixture","id":`, 1), nil).Code)
	w := run(strings.Repeat("7", 32), body, nil)
	require.Equal(t, 200, w.Code)
	require.JSONEq(t, `{"state":"still_pending"}`, w.Body.String())
	require.Equal(t, 401, run(strings.Repeat("7", 32), body, nil).Code)
	storageFailure = true
	require.Equal(t, 503, run(strings.Repeat("8", 32), body, nil).Code)
	require.Equal(t, 1, calls)
}
