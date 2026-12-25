package router

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestWorkbenchTransitionProtocol(t *testing.T) {
	p := workbenchAcceptancePolicy{jointExecution: true, models: map[string]WorkbenchAcceptanceModel{}}
	const opus, sonnet, astra = "zt-claude-opus-5.6", "zt-claude-sonnet-5.6", "zt-gpt-6.3-astra"
	for _, id := range []string{opus, sonnet, astra} {
		require.Empty(t, p.modelProtocol(id))
	}
	p.qianxing = &workbenchQianxingTransition{}
	for _, id := range []string{opus, sonnet} {
		require.Equal(t, workbenchMessagesProtocol, p.modelProtocol(id), id)
		require.Empty(t, p.modelProtocol(id+"-unpublished"))
	}
	require.Equal(t, workbenchResponsesProtocol, p.modelProtocol(astra))
	p.models[opus] = WorkbenchAcceptanceModel{Execution: &model.ZTAPIWorkbenchExecution{ClientProtocol: workbenchResponsesProtocol}}
	require.Equal(t, workbenchResponsesProtocol, p.modelProtocol(opus), "explicit static policy takes precedence")
}

// Use the paired publication DB and sanitized legacy policy. Neither 5.6
// model may enter the pilot via a static execution pin, even during setup.
func TestWorkbenchTransitionProtocolCatalogAndSettlement(t *testing.T) {
	path, pins := os.Getenv("ZTAPI_QIANXING_PAIRED_CATALOG"), os.Getenv("ZTAPI_QIANXING_BASELINE_WB_PINS")
	if path == "" || pins == "" {
		t.Skip("requires paired catalog and sanitized pre-transition pins")
	}
	t.Setenv("ZTAPI_WORKBENCH_SINGLE_UPLOAD", "true")
	seed := m2MediaRoute{"zt-claude-fable-5-1", "claude-fable-5-1", "claude-fable-5-1", model.ZTAPIProviderAnthropic, "messages", "messages", "https://fast.qianxing.pro", "/v1/messages", 14, 6656}
	f := newM2MediaFixture(t, seed, path)
	t.Setenv("ZTAPI_WORKBENCH_MARKET_HEALTH", "true")
	var conf workbenchPilotConfig
	raw, err := os.ReadFile(pins)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, &conf))
	const opus, sonnet, astra = "zt-claude-opus-5.6", "zt-claude-sonnet-5.6", "zt-gpt-6.3-astra"
	require.Len(t, conf.Models, 33)
	// The paired DB omits the legacy channels' model_mapping column.
	// Restore aliases in the isolated fixture, never in the policy.
	aliases := map[int]map[string]string{}
	for i, pin := range conf.Models {
		require.NotContains(t, []string{opus, sonnet, astra}, pin.Model)
		conf.Models[i].CredentialSHA256 = common.HashZTAPIKey(m2MediaCredential(pin.ChannelID))
		if pin.Execution.SourceModel != pin.Execution.UpstreamModel {
			if aliases[pin.ChannelID] == nil {
				aliases[pin.ChannelID] = map[string]string{}
			}
			aliases[pin.ChannelID][pin.Execution.SourceModel] = pin.Execution.UpstreamModel
		}
	}
	for id, mapping := range aliases {
		data, err := json.Marshal(mapping)
		require.NoError(t, err)
		require.NoError(t, f.db.Model(&model.Channel{}).Where("id = ? AND model_mapping IS NULL", id).Update("model_mapping", string(data)).Error)
	}
	var audit model.ZTAPIAuditEvent
	require.NoError(t, f.db.Where("action = ? AND public_name = ?", "model.qianxing_launch_20261215", astra).First(&audit).Error)
	var proof struct {
		Digest string `json:"credential_evidence_sha256"`
	}
	require.NoError(t, json.Unmarshal([]byte(audit.Payload), &proof))
	cred := func(id string) string {
		p, err := model.GetZTAPIRuntimePublication(id)
		require.NoError(t, err)
		require.Len(t, p.AllowedChannelIDs, 1)
		return common.HashZTAPIKey(m2MediaCredential(p.AllowedChannelIDs[0]))
	}
	conf.QianxingTransition = &workbenchQianxingTransition{EvidenceSHA256: proof.Digest, CodexSHA256: cred(astra), ClaudeSHA256: cred(seed.public)}
	f.engine = gin.New()
	f.engine.Use(middleware.RequestId(), middleware.I18n())
	require.NoError(t, mountWorkbenchPilotConfig(f.engine, conf))
	market, err := model.ZTAPIWorkbenchMarket(context.Background())
	require.NoError(t, err)
	require.Len(t, market, 39)
	for _, entry := range market {
		require.Equal(t, "available", entry.Signal, entry.ModelName)
	}
	rec := f.accountRequest(http.MethodGet, "/api/workbench/models", "")
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var reply struct {
		Success bool
		Data    []string
		Catalog []struct {
			ID        string `json:"model_name"`
			Workbench struct {
				Contract     string
				ProjectTools bool   `json:"project_tools"`
				Thinking     string `json:"messages_thinking"`
				Images       string `json:"image_inputs"`
			}
		}
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &reply))
	require.True(t, reply.Success)
	require.Len(t, reply.Catalog, 36)
	seen := map[string]bool{}
	for _, row := range reply.Catalog {
		w := row.Workbench
		require.NotEmpty(t, row.ID)
		require.False(t, seen[row.ID], row.ID)
		seen[row.ID] = true
		require.Contains(t, reply.Data, row.ID)
		require.Contains(t, []string{"ztapi-workbench-messages-v1", "ztapi-workbench-responses-v1"}, w.Contract, row.ID)
		if row.ID == opus || row.ID == sonnet {
			require.Equal(t, "ztapi-workbench-messages-v1", w.Contract)
			require.True(t, w.ProjectTools)
			require.Equal(t, "native-v1", w.Thinking)
			require.Equal(t, "inline-base64-v1", w.Images)
		}
	}
	f.limit = 5_000_000 // Each key must fit the wallet after the preceding settlements.
	for _, id := range []string{opus, sonnet} {
		require.True(t, seen[id], id)
		pub, err := model.GetZTAPIRuntimePublication(id)
		require.NoError(t, err)
		source := strings.ReplaceAll(strings.TrimPrefix(id, "zt-"), ".", "-")
		f.route = m2MediaRoute{id, source, source, model.ZTAPIProviderAnthropic, "messages", "messages", seed.origin, seed.path, pub.AllowedChannelIDs[0], 6656}
		key := catalogSyncMint(t, f)
		for _, fused := range []bool{false, true} {
			for _, effort := range []string{"auto", "low", "medium", "high", "max"} {
				t.Run(fmt.Sprintf("%s/fused-%t/%s", id, fused, effort), func(t *testing.T) {
					testTransitionDispatch(t, f, key, fused, effort)
				})
			}
		}
	}
}

func testTransitionDispatch(t *testing.T, f m2MediaFixture, key string, fused bool, effort string) {
	wire, images := m2MediaWire(t, f.route)
	if effort != "auto" {
		wire = strings.Replace(wire, `"max_tokens":1024`, `"max_tokens":1024,"thinking":{"type":"adaptive"},"output_config":{"effort":"`+effort+`"}`, 1)
	}
	task, hold, resume := uuid.NewString(), "", ""
	headers := map[string]string{"X-ZTAPI-Task": task, "X-ZTAPI-Workbench-Stream": "resumable-v1"}
	controls := map[string]string{}
	if fused {
		attempt := uuid.NewString()
		hold = uuid.NewSHA1(uuid.NameSpaceOID, []byte(fmt.Sprintf("workbench-native-v1/%d/%s/%s/0", f.userID, task, attempt))).String()
		resume = strings.Repeat("a", 64)
		controls["X-ZTAPI-Workbench-Fused"], controls["X-ZTAPI-Workbench-Proof"] = "single-v1", resume
		for k, v := range controls {
			headers[k] = v
		}
		headers["X-ZTAPI-Workbench-Attempt"], headers["X-ZTAPI-Workbench-Step"], headers["X-ZTAPI-Workbench-Stage"] = attempt, uuid.NewString(), "main"
	} else {
		hold, resume = catalogSyncReserve(t, f, key, task, wire)
	}
	headers["X-ZTAPI-Hold"] = hold
	client := service.GetHttpClient()
	old := client.Transport
	defer func() { client.Transport = old }()
	var calls atomic.Int32
	client.Transport = rc39TestTransport(func(req *http.Request) (*http.Response, error) {
		calls.Add(1)
		if req.Method != "POST" || req.URL.String() != f.route.origin+f.route.path {
			return nil, fmt.Errorf("unexpected offline route")
		}
		raw, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, err
		}
		for _, im := range images {
			if !strings.Contains(string(raw), im) {
				t.Error("lost image")
			}
		}
		if effort != "auto" && !strings.Contains(string(raw), `"effort":"`+effort+`"`) {
			t.Error("lost effort")
		}
		sse := m2MediaSSE(f.route, "msg_"+strings.ReplaceAll(uuid.NewString(), "-", ""))
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(sse)), Request: req}, nil
	})
	dispatch := catalogSyncPost(t, f, key, "/messages", wire, headers)
	require.Equal(t, 200, dispatch.Code, dispatch.Body.String())
	require.Contains(t, dispatch.Body.String(), "event: message_stop")
	sub := catalogSyncPost(t, f, key, "/messages/subscribe", fmt.Sprintf(`{"task":%q,"hold":%q,"after_seq":1,"resume_token":%q}`, task, hold, resume), controls)
	require.Equal(t, 200, sub.Code, sub.Body.String())
	require.Contains(t, sub.Body.String(), "event: message_stop")
	cancel := catalogSyncPost(t, f, key, "/messages/cancel", fmt.Sprintf(`{"task":%q,"hold":%q,"resume_token":%q}`, task, hold, resume), controls)
	require.Equal(t, 200, cancel.Code, cancel.Body.String())
	var row model.ZTAPIRequestSettlement
	require.NoError(t, f.db.Where("operation_id = ?", hold).Take(&row).Error)
	require.Equal(t, model.ZTAPISettlementSettled, row.Status, row.MissingDimensionsJSON)
	require.True(t, row.Dispatched)
	require.Positive(t, row.ChargedQuota)
	require.EqualValues(t, 1, calls.Load())
	if !fused && effort == "auto" {
		task = uuid.NewString()
		hold, _ = catalogSyncReserve(t, f, key, task, wire)
		release := catalogSyncPost(t, f, key, "/release", fmt.Sprintf(`{"task":%q,"hold":%q}`, task, hold), nil)
		require.Equal(t, 200, release.Code, release.Body.String())
		var released model.ZTAPIRequestSettlement
		require.NoError(t, f.db.Where("operation_id = ?", hold).Take(&released).Error)
		require.Equal(t, model.ZTAPISettlementReleased, released.Status)
		require.False(t, released.Dispatched)
		require.Zero(t, released.ChargedQuota)
	}
}
