package controller

import (
	"bytes"
	"context"
	"crypto/hmac"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime"
	"net"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/support/bridgeapi"
)

func NewZTAPISupportActionsHandler(gateway ...http.Handler) http.Handler {
	path := os.Getenv("ZTAPI_SUPPORT_ACTIONS_SECRET_FILE")
	if path == "" {
		return http.NotFoundHandler()
	}
	f, err := os.Open(path)
	if err != nil {
		return http.NotFoundHandler()
	}
	defer f.Close()
	secret, err := io.ReadAll(io.LimitReader(f, 33))
	if err != nil || len(secret) != 32 || bytes.Equal(secret, make([]byte, 32)) {
		return http.NotFoundHandler()
	}
	return supportActionsHandler(secret, time.Now, service.ClaimZTAPISupportActionNonce, func(ctx context.Context, in bridgeapi.ActionRequest) bridgeapi.ActionResult {
		if in.Action == bridgeapi.AI && len(gateway) == 1 {
			return runTelegramAI(ctx, in, gateway[0])
		}
		return service.RunZTAPISupportAction(ctx, in)
	})
}

func supportActionsHandler(secret []byte, now func() time.Time, claim func(context.Context, string) (bool, error),
	run func(context.Context, bridgeapi.ActionRequest) bridgeapi.ActionResult) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		host, _, _ := net.SplitHostPort(r.RemoteAddr)
		ip := net.ParseIP(host)
		if r.Method != http.MethodPost || r.URL.Path != bridgeapi.ActionsPath || r.URL.RawPath != "" || r.URL.RawQuery != "" ||
			ip == nil || !ip.IsPrivate() {
			http.NotFound(w, r)
			return
		}
		content, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		stamp := r.Header.Get(bridgeapi.HeaderTimestamp)
		nonce := r.Header.Get(bridgeapi.HeaderNonce)
		signature := r.Header.Get(bridgeapi.HeaderSignature)
		seconds, stampErr := strconv.ParseInt(stamp, 10, 64)
		at := now().Unix()
		if len(secret) != 32 || content != "application/json" || r.Header.Get("Cookie") != "" ||
			r.Header.Get("Origin") != "" || r.Header.Get("Authorization") != "" || r.Header.Get("Content-Encoding") != "" ||
			len(r.Header.Values(bridgeapi.HeaderTimestamp)) != 1 || len(r.Header.Values(bridgeapi.HeaderNonce)) != 1 ||
			len(r.Header.Values(bridgeapi.HeaderSignature)) != 1 || stampErr != nil ||
			strconv.FormatInt(seconds, 10) != stamp || seconds < at-90 || seconds > at+90 ||
			!canonicalActionHex(nonce, 16) || !canonicalActionHex(signature, 32) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, bridgeapi.BodyLimit(r.Header.Get(bridgeapi.AIHeader))))
		if err != nil {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		signed := bridgeapi.Signature(secret, stamp, nonce, http.MethodPost, bridgeapi.ActionsPath, raw)
		if !hmac.Equal([]byte(signed), []byte(signature)) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var fields map[string]json.RawMessage
		var input bridgeapi.ActionRequest
		if common.RejectDuplicateJsonObjectMembers(bytes.NewReader(raw)) != nil || json.Unmarshal(raw, &fields) != nil ||
			fields["action"] == nil || fields["id"] == nil ||
			common.DecodeJsonStrict(bytes.NewReader(raw), &input) != nil || !input.Valid() ||
			(input.Action == bridgeapi.AI && (len(fields) != 3 || fields["ai"] == nil)) ||
			(input.Action != bridgeapi.AI && (len(fields) != 2 || len(raw) > bridgeapi.MaxActionBody)) {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		timeout := 20 * time.Second
		if input.Action == bridgeapi.AI {
			timeout = 185 * time.Second
		}
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		fresh, err := claim(ctx, nonce)
		if err != nil {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if !fresh {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		result := run(ctx, input)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(result)
	})
}

func canonicalActionHex(s string, bytes int) bool {
	if len(s) != 2*bytes {
		return false
	}
	b, err := hex.DecodeString(s)
	return err == nil && hex.EncodeToString(b) == s
}
