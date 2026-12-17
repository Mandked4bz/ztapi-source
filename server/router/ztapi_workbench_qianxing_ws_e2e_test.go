package router

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

func testWorkbenchFusedQianxingWebSocket(t *testing.T, fixture func(*testing.T, m2MediaRoute) m2MediaFixture) {
	t.Helper()
	raw, err := os.ReadFile("../testdata/qianxing_codex_responses_22373.sse")
	require.NoError(t, err)
	var frames [][]byte
	responseID := ""
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	scanner.Buffer(make([]byte, 4096), 2<<20)
	for scanner.Scan() {
		s := scanner.Text()
		if !strings.HasPrefix(s, "data: ") || s == "data: [DONE]" {
			continue
		}
		wire := []byte(strings.TrimPrefix(s, "data: "))
		var event struct {
			Type     string
			Response struct{ ID string }
		}
		require.NoError(t, json.Unmarshal(wire, &event))
		if event.Type == "response.created" {
			responseID = event.Response.ID
		}
		frames = append(frames, wire)
	}
	require.NoError(t, scanner.Err())
	require.Len(t, frames, 135)
	require.True(t, strings.HasPrefix(responseID, "resp_"))
	for _, damaged := range []bool{false, true} {
		name := "settled-and-replayed"
		if damaged {
			name = "conflicting-terminal-stays-pending"
		}
		t.Run(name, func(t *testing.T) {
			t.Setenv("ZTAPI_WORKBENCH_SINGLE_UPLOAD", "true")
			t.Setenv("ZTAPI_WORKBENCH_QIANXING_RESPONSES_WEBSOCKET", "true")
			route := m2MediaRoute{"zt-gpt-6-sol", "gpt-6-sol", "gpt-6-sol", model.ZTAPIProviderOpenAI,
				"responses", "responses", "https://fast.qianxing.pro", "/v1/responses", 13, 12288}
			f := fixture(t, route)
			minted := f.accountRequest(http.MethodPost, "/api/workbench/keys",
				fmt.Sprintf(`{"name":%q,"status":1,"expired_time":%d,"remain_quota":%d,"model_limits_enabled":true,"model_limits":%q}`,
					"workbench-r37-"+uuid.NewString(), time.Now().Add(10*time.Minute).Unix(), f.limit, route.public))
			require.Equal(t, 200, minted.Code, minted.Body.String())
			var key struct{ Data struct{ Key string } }
			require.NoError(t, common.Unmarshal(minted.Body.Bytes(), &key))
			require.NotEmpty(t, key.Data.Key)
			var before model.User
			require.NoError(t, f.db.First(&before, f.userID).Error)
			var upgrades, creates, posts atomic.Int32
			// A plausible connection ID must never replace a generation ID.
			const upgradeID = "202612171412014060987338268d9d6FSfOQO5M"
			supplier := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method == http.MethodPost {
					posts.Add(1)
					http.Error(w, "unexpected HTTP fallback", 400)
					return
				}
				if req.Method != http.MethodGet || req.URL.Path != route.path ||
					req.Header.Get("Authorization") != "Bearer "+m2MediaCredential(13) ||
					req.Header.Get("OpenAI-Beta") != "responses_websockets=2026-02-06" ||
					req.Header.Get("X-ZTAPI-Workbench-Proof") != "" {
					t.Error("WS upgrade used incorrect path, headers or leaked client proof")
					http.Error(w, "invalid fixture request", 400)
					return
				}
				u := websocket.Upgrader{}
				conn, err := u.Upgrade(w, req, http.Header{"X-Oneapi-Request-Id": {upgradeID}})
				if err != nil {
					t.Error(err)
					return
				}
				defer conn.Close()
				upgrades.Add(1)
				_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
				kind, data, err := conn.ReadMessage()
				if err != nil || kind != websocket.TextMessage {
					t.Error("missing response.create")
					return
				}
				var msg map[string]json.RawMessage
				if json.Unmarshal(data, &msg) != nil || string(msg["type"]) != `"response.create"` ||
					string(msg["model"]) != `"gpt-6-sol"` || string(msg["store"]) != "false" || msg["stream"] != nil {
					t.Error("invalid response.create envelope")
					return
				}
				creates.Add(1)
				for i, frame := range frames {
					if damaged && i == len(frames)-1 {
						frame = bytes.ReplaceAll(frame, []byte(responseID), []byte("resp_unrelated_response"))
					}
					if err := conn.WriteMessage(websocket.TextMessage, frame); err != nil {
						t.Error("fixture failed to write response")
						return
					}
				}
			}))
			transport := qianxingLoopbackTransport(t, supplier)
			service.GetHttpClient().Transport = transport
			server := httptest.NewServer(f.engine)
			t.Cleanup(server.Close)
			client := &http.Client{Timeout: 10 * time.Second}
			task, attempt, step := uuid.NewString(), uuid.NewString(), uuid.NewString()
			proof := strings.Repeat("a", 64)
			hold := uuid.NewSHA1(uuid.NameSpaceOID, []byte(fmt.Sprintf("workbench-native-v1/%d/%s/%s/0", f.userID, task, attempt))).String()
			do := func(path, wire string) (int, string) {
				t.Helper()
				req, err := http.NewRequest(http.MethodPost, server.URL+"/__workbench_budget/responses"+path, strings.NewReader(wire))
				require.NoError(t, err)
				req.Header.Set("Authorization", "Bearer "+key.Data.Key)
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("X-ZTAPI-Workbench-Fused", "single-v1")
				req.Header.Set("X-ZTAPI-Workbench-Proof", proof)
				if path == "" {
					req.Header.Set("X-ZTAPI-Task", task)
					req.Header.Set("X-ZTAPI-Hold", hold)
					req.Header.Set("X-ZTAPI-Workbench-Attempt", attempt)
					req.Header.Set("X-ZTAPI-Workbench-Step", step)
					req.Header.Set("X-ZTAPI-Workbench-Stage", "main")
					req.Header.Set("X-ZTAPI-Workbench-Stream", "resumable-v1")
				}
				resp, err := client.Do(req)
				require.NoError(t, err)
				defer resp.Body.Close()
				body, err := io.ReadAll(resp.Body)
				require.NoError(t, err)
				return resp.StatusCode, string(body)
			}
			wire, _ := m2MediaWire(t, route)
			status, stream := do("", wire)
			require.Equal(t, 200, status, stream)
			var row model.ZTAPIRequestSettlement
			require.NoError(t, f.db.Where("operation_id = ?", hold).Take(&row).Error)
			require.Equal(t, common.HashZTAPIKey(wire), row.WorkbenchBodySHA256)
			var dispatched model.ZTAPIRequestAttempt
			require.NoError(t, f.db.Where("settlement_id = ? AND attempt = 1", row.ID).Take(&dispatched).Error)
			require.Equal(t, 13, dispatched.ChannelID)
			require.True(t, row.Dispatched)
			require.EqualValues(t, 1, creates.Load())
			require.EqualValues(t, 1, upgrades.Load())
			require.Zero(t, posts.Load(), "no HTTP fallback after response.create")
			subscribe := fmt.Sprintf(`{"task":%q,"hold":%q,"after_seq":0}`, task, hold)
			if damaged {
				require.Equal(t, model.ZTAPISettlementPending, row.Status)
				require.Contains(t, row.MissingDimensionsJSON, "dispatch_evidence_missing")
				require.Empty(t, dispatched.UpstreamRequestID)
				require.NotContains(t, stream, "event: response.completed")
				status, _ = do("/subscribe", subscribe)
				require.Equal(t, http.StatusGone, status)
				return
			}
			require.Equal(t, model.ZTAPISettlementSettled, row.Status, row.MissingDimensionsJSON)
			require.Equal(t, "[]", row.MissingDimensionsJSON)
			require.Positive(t, row.ChargedQuota)
			require.Equal(t, responseID, dispatched.UpstreamRequestID)
			require.Equal(t, 1, strings.Count(stream, "event: response.completed"))
			for range 2 {
				status, replay := do("/subscribe", subscribe)
				require.Equal(t, 200, status, replay)
				require.Equal(t, 1, strings.Count(replay, "event: response.completed"))
			}
			status, _ = do("", wire)
			require.Equal(t, http.StatusConflict, status)
			require.EqualValues(t, 1, creates.Load())
			var wallet model.User
			require.NoError(t, f.db.First(&wallet, f.userID).Error)
			require.EqualValues(t, int64(before.Quota)-row.ChargedQuota, wallet.Quota)
		})
	}
}

func qianxingLoopbackTransport(t *testing.T, server *httptest.Server) *http.Transport {
	t.Helper()
	const host = "fast.qianxing.pro"
	public, private, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(1), DNSNames: []string{host},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, public, private)
	require.NoError(t, err)
	issued, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	roots := x509.NewCertPool()
	roots.AddCert(issued)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: private}}}
	server.StartTLS()
	t.Cleanup(server.Close)
	addr := server.Listener.Addr().String()
	dialer := &net.Dialer{}
	transport := &http.Transport{
		TLSClientConfig: &tls.Config{RootCAs: roots},
		DialContext: func(ctx context.Context, network, dest string) (net.Conn, error) {
			if dest != host+":443" {
				return nil, fmt.Errorf("test blocked non-pinned upstream")
			}
			return dialer.DialContext(ctx, network, addr)
		},
	}
	t.Cleanup(transport.CloseIdleConnections)
	return transport
}
