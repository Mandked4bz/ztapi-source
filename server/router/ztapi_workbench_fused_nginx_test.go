package router

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const workbenchNginxHeaderPrefix = "X-ZTAPI-Workbench-"
const workbenchNginxHeaderSnippet = "../../deploy/nginx/workbench-single-v1-headers.conf"

var workbenchNginxHeaderNames = []string{"Fused", "Proof", "Attempt", "Step", "Stage", "Parent", "Parent-Limit", "Retry-Of", "Retry-Cap", "Stream"}

func TestWorkbenchFusedNginxHeaderTemplate(t *testing.T) {
	snippet, err := os.ReadFile(workbenchNginxHeaderSnippet)
	require.NoError(t, err)
	mappings := make(map[string]string)
	for _, line := range strings.Split(string(snippet), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		require.Len(t, fields, 3)
		require.Equal(t, "proxy_set_header", fields[0])
		require.NotContains(t, mappings, fields[1])
		mappings[fields[1]] = fields[2]
	}
	require.Len(t, mappings, len(workbenchNginxHeaderNames))
	for _, name := range workbenchNginxHeaderNames {
		header := workbenchNginxHeaderPrefix + name
		require.Equal(t, "$http_"+strings.ReplaceAll(strings.ToLower(header), "-", "_")+";", mappings[header])
	}
}

func TestWorkbenchFusedNginxHeaderAllowlist(t *testing.T) {
	if os.Getenv("ZTAPI_TEST_FUSED_NGINX") != "true" {
		t.Skip("local Nginx container verification not requested")
	}
	const expectedRoutes = 6
	observed := make(chan *http.Request, expectedRoutes+1)
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/.well-known/ztapi-workbench" {
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusOK)
			return
		}
		observed <- r.Clone(context.Background())
		w.WriteHeader(http.StatusNoContent)
	}))
	defer backend.Close()
	snippet, err := os.ReadFile(workbenchNginxHeaderSnippet)
	require.NoError(t, err)
	locations := filepath.Join(t.TempDir(), "workbench.locations.conf")
	require.NoError(t, os.WriteFile(locations, []byte(`location ~ ^/__workbench_budget/(messages|responses)(/subscribe|/cancel)?$ {
        proxy_pass http://ztapi_workbench_pilot_backend;
        proxy_pass_request_headers off;
        proxy_next_upstream off;
        proxy_set_header Authorization $http_authorization;
        proxy_set_header Content-Type $http_content_type;
        proxy_set_header X-ZTAPI-Task $http_x_ztapi_task;
        proxy_set_header X-ZTAPI-Hold $http_x_ztapi_hold;
`+string(snippet)+"\n}\n"), 0600))
	origin := workbenchNginxFixture(t, backend, locations)
	client := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{Proxy: nil}}
	defer client.CloseIdleConnections()
	for _, protocol := range []string{"messages", "responses"} {
		for _, operation := range []string{"", "/subscribe", "/cancel"} {
			endpoint := "/__workbench_budget/" + protocol + operation
			req, err := http.NewRequest(http.MethodPost, origin+endpoint, strings.NewReader("{}"))
			require.NoError(t, err)
			req.Header.Set("Authorization", "Bearer synthetic")
			req.Header.Set("X-Unwanted", "must-not-reach-upstream")
			for _, name := range workbenchNginxHeaderNames {
				req.Header.Set(workbenchNginxHeaderPrefix+name, "fixture-"+name)
			}
			reply, err := client.Do(req)
			require.NoError(t, err)
			reply.Body.Close()
			require.Equal(t, http.StatusNoContent, reply.StatusCode)
			got := <-observed
			require.Equal(t, endpoint, got.URL.Path)
			require.Equal(t, "Bearer synthetic", got.Header.Get("Authorization"))
			require.Empty(t, got.Header.Get("X-Unwanted"))
			for _, name := range workbenchNginxHeaderNames {
				require.Equal(t, []string{"fixture-" + name}, got.Header.Values(workbenchNginxHeaderPrefix+name), endpoint)
			}
		}
	}
}
