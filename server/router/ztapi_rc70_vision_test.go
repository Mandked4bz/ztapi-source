package router

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestWorkbenchRC70RejectImage(t *testing.T) {
	testWorkbenchRC70RejectImage(t, func(t *testing.T, route m2MediaRoute) m2MediaFixture { return newM2MediaFixture(t, route) })
}

func testWorkbenchRC70RejectImage(t *testing.T, fixture func(*testing.T, m2MediaRoute) m2MediaFixture) {
	for _, route := range []m2MediaRoute{
		{"zt-gpt-6-luna", "gpt-6-luna", "gpt-6-luna-hc", model.ZTAPIProviderOpenAI, "responses", "responses", m2YunxinOrigin, "/v1/responses", 2, 0},
		{"zt-gpt-5.6-luna", "gpt-5.6-luna", "gpt-5.6-luna-hc", model.ZTAPIProviderOpenAI, "responses", "responses", m2YunxinOrigin, "/v1/responses", 2, 12288},
		{"zt-gpt-6.2-astra", "gpt-6.2-astra", "gpt-6.2-astra", model.ZTAPIProviderOpenAI, "responses", "responses", "https://fast.qianxing.pro", "/v1/responses", 42, 12288},
	} {
		t.Run(route.public, func(t *testing.T) {
			t.Setenv("ZTAPI_WORKBENCH_SINGLE_UPLOAD", "true")
			f := fixture(t, route)
			key := catalogSyncMint(t, f)
			var before model.User
			require.NoError(t, f.db.First(&before, f.userID).Error)
			wire := fmt.Sprintf(`{"model":%q,"stream":true,"max_output_tokens":1024,"input":[{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,AAAA"}]}]}`, route.public)
			task, attempt, step := uuid.NewString(), uuid.NewString(), uuid.NewString()
			reserve := catalogSyncPost(t, f, key, "/reserve", fmt.Sprintf(`{"task":%q,"request":%q,"model":%q,"legs":[{"stage":"main","wire":%q}]}`, task, attempt, route.public, wire), nil)
			require.Equal(t, http.StatusBadRequest, reserve.Code, reserve.Body.String())
			require.Equal(t, "false", reserve.Header().Get("X-ZTAPI-Workbench-Dispatched"))
			require.Contains(t, reserve.Body.String(), "image_input_unsupported")
			hold := uuid.NewSHA1(uuid.NameSpaceOID, []byte(fmt.Sprintf("workbench-native-v1/%d/%s/%s/0", f.userID, task, attempt))).String()
			fused := catalogSyncPost(t, f, key, "/responses", wire, map[string]string{
				"X-ZTAPI-Task": task, "X-ZTAPI-Hold": hold, "X-ZTAPI-Workbench-Attempt": attempt, "X-ZTAPI-Workbench-Step": step,
				"X-ZTAPI-Workbench-Fused": "single-v1", "X-ZTAPI-Workbench-Proof": strings.Repeat("a", 64), "X-ZTAPI-Workbench-Stage": "main", "X-ZTAPI-Workbench-Stream": "resumable-v1",
			})
			require.Equal(t, http.StatusBadRequest, fused.Code, fused.Body.String())
			require.Equal(t, "false", fused.Header().Get("X-ZTAPI-Workbench-Dispatched"))
			var n int64
			require.NoError(t, f.db.Model(&model.ZTAPIRequestSettlement{}).Where("user_id = ?", f.userID).Count(&n).Error)
			require.Zero(t, n)
			require.NoError(t, f.db.Model(&model.ZTAPIRequestAttempt{}).Count(&n).Error)
			require.Zero(t, n)
			var after model.User
			require.NoError(t, f.db.First(&after, f.userID).Error)
			require.Equal(t, before.Quota, after.Quota)
		})
	}
}
