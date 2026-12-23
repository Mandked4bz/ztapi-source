package router

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
)

func TestZTAPIRealRedisPortalHandoff(t *testing.T) {
	rawURL := os.Getenv("ZTAPI_REDIS_TEST_URL")
	if rawURL == "" {
		if os.Getenv("ZTAPI_REQUIRE_REDIS_INTEGRATION") == "true" {
			t.Fatal("dedicated Redis fixture required")
		}
		t.Skip("dedicated Redis fixture not configured")
	}
	options, err := redis.ParseURL(rawURL)
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1:6379", options.Addr)
	require.Equal(t, 13, options.DB)
	require.NotEmpty(t, options.Password)
	ctx := context.Background()
	client := redis.NewClient(options)
	require.NoError(t, client.Ping(ctx).Err())
	require.NoError(t, client.FlushDB(ctx).Err())
	t.Cleanup(func() { require.NoError(t, client.FlushDB(ctx).Err()); require.NoError(t, client.Close()) })
	db := setupZTAPIAuthRouterTestDB(t)
	engine := newZTAPIRealRouter(t, false)
	prior := common.RDB
	common.RDB, common.RedisEnabled = client, true
	t.Cleanup(func() { common.RDB = prior })

	alice := model.User{Username: "portal-alice", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AffCode: "portal-a"}
	bob := model.User{Username: "portal-bob", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AffCode: "portal-b"}
	require.NoError(t, db.Create(&alice).Error)
	require.NoError(t, db.Create(&bob).Error)
	now := time.Now().UTC()
	desktop, err := service.CreateZTAPISession(bob.Id, 0, "192.0.2.10", "desktop", now)
	require.NoError(t, err)
	oldBrowser, err := service.CreateZTAPISession(alice.Id, 0, "192.0.2.10", "browser", now)
	require.NoError(t, err)
	request := func(path, body, bearer, uid, origin, cookie string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "https://ztapi.vip/api/auth/"+path, strings.NewReader(body))
		req.RemoteAddr = "192.0.2.10:1234"
		req.Header.Set("Content-Type", "application/json")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if bearer != "" {
			req.Header.Set("Authorization", "Bearer "+bearer)
		}
		if uid != "" {
			req.Header.Set("New-Api-User", uid)
		}
		if cookie != "" {
			req.AddCookie(&http.Cookie{Name: "ztapi_refresh", Value: cookie})
		}
		out := httptest.NewRecorder()
		engine.ServeHTTP(out, req)
		return out
	}
	uid := strconv.Itoa(bob.Id)
	require.Equal(t, 401, request("portal-handoff", `{"page":"topup"}`, "sk-not-a-session", uid, "", "").Code)
	require.Equal(t, 401, request("portal-handoff", `{"page":"topup"}`, desktop.AccessToken, strconv.Itoa(alice.Id), "", "").Code)
	require.Equal(t, 400, request("portal-handoff", `{"page":"unknown"}`, desktop.AccessToken, uid, "", "").Code)
	require.Equal(t, 400, request("portal-handoff", `{"page":"topup","page":"billing"}`, desktop.AccessToken, uid, "", "").Code)
	issue := func(page string) (string, string) {
		response := request("portal-handoff", `{"page":"`+page+`"}`, desktop.AccessToken, uid, "", "")
		require.Equal(t, 200, response.Code)
		require.Equal(t, "no-store", response.Header().Get("Cache-Control"))
		var payload struct {
			Data struct {
				Code      string
				ExpiresIn int `json:"expires_in"`
				Page      string
			}
		}
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &payload))
		require.Regexp(t, "^[A-Za-z0-9_-]{43}$", payload.Data.Code)
		require.Equal(t, 30, payload.Data.ExpiresIn)
		require.Equal(t, page, payload.Data.Page)
		hash := sha256.Sum256([]byte(payload.Data.Code))
		key := "ztapi:portal_handoff:" + hex.EncodeToString(hash[:])
		ttl, err := client.PTTL(ctx, key).Result()
		require.NoError(t, err)
		require.True(t, ttl > 0 && ttl <= 30*time.Second)
		require.NotContains(t, client.Get(ctx, key).Val(), payload.Data.Code)
		return payload.Data.Code, key
	}
	code, key := issue("billing")
	body := `{"code":"` + code + `"}`
	require.Equal(t, 403, request("portal-handoff/exchange", body, "", "", "https://evil.example", "").Code)
	var responses [2]*httptest.ResponseRecorder
	var group sync.WaitGroup
	for i := range responses {
		group.Add(1)
		go func(i int) {
			defer group.Done()
			responses[i] = request("portal-handoff/exchange", body, "", "", "https://ztapi.vip", oldBrowser.RefreshToken)
		}(i)
	}
	group.Wait()
	if responses[0].Code != 200 {
		responses[0], responses[1] = responses[1], responses[0]
	}
	require.Equal(t, 200, responses[0].Code)
	require.Equal(t, 401, responses[1].Code)
	require.Equal(t, int64(0), client.Exists(ctx, key).Val())
	var exchange struct {
		Data struct {
			AccessToken string `json:"access_token"`
			Ephemeral   bool
			Page        string
			User        struct{ ID int }
		}
	}
	require.NoError(t, json.Unmarshal(responses[0].Body.Bytes(), &exchange))
	require.True(t, exchange.Data.Ephemeral)
	require.Equal(t, "billing", exchange.Data.Page)
	require.Equal(t, bob.Id, exchange.Data.User.ID)
	cookie := responses[0].Result().Cookies()[0]
	require.True(t, cookie.Secure && cookie.HttpOnly)
	require.Equal(t, "/api/auth", cookie.Path)
	require.Equal(t, http.SameSiteLaxMode, cookie.SameSite)
	require.Zero(t, cookie.MaxAge)
	require.True(t, cookie.Expires.IsZero())
	require.NotContains(t, responses[0].Header().Get("Set-Cookie"), "Expires")
	require.NotContains(t, responses[0].Header().Get("Set-Cookie"), "Max-Age")
	_, err = service.RotateZTAPISession(oldBrowser.RefreshToken, "", "", time.Now())
	require.ErrorIs(t, err, service.ErrZTAPIRefreshRevoked)
	_, err = service.RotateZTAPISession(desktop.RefreshToken, "", "", time.Now())
	require.NoError(t, err)
	require.Equal(t, 401, request("refresh", "", "", strconv.Itoa(alice.Id), "", cookie.Value).Code)
	refresh := request("refresh", "", "", uid, "", cookie.Value)
	require.Equal(t, 200, refresh.Code)
	require.NotContains(t, refresh.Header().Get("Set-Cookie"), "Expires")
	require.NotContains(t, refresh.Header().Get("Set-Cookie"), "Max-Age")
	require.Contains(t, refresh.Body.String(), `"ephemeral":true`)
	require.Equal(t, 401, request("portal-handoff", `{"page":"topup"}`, exchange.Data.AccessToken, uid, "", "").Code)
	code, key = issue("topup")
	require.True(t, client.PExpire(ctx, key, time.Millisecond).Val())
	time.Sleep(10 * time.Millisecond)
	require.Equal(t, 401, request("portal-handoff/exchange", `{"code":"`+code+`"}`, "", "", "https://ztapi.vip", "").Code)
	code, _ = issue("topup")
	require.NoError(t, db.Model(&bob).Update("status", common.UserStatusDisabled).Error)
	require.Equal(t, 403, request("portal-handoff/exchange", `{"code":"`+code+`"}`, "", "", "https://ztapi.vip", "").Code)
}
