package router

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestS90R3TokenVisibility(t *testing.T) {
	setupZTAPIAuthRouterTestDB(t)
	engine := newZTAPIRealRouter(t, false)
	seedZTAPIRouterUser(t, "r3viewer", "fixture-pass-r3")
	var user model.User
	require.NoError(t, model.DB.Where("username=?", "r3viewer").First(&user).Error)
	internal, err := model.OpenTelegramWallet(context.Background(), &user, strings.Repeat("b", 64), []string{"fixture"})
	require.NoError(t, err)
	require.Equal(t, common.TokenStatusEnabled, internal.Status)
	require.Empty(t, internal.KeyCiphertext)
	normal := model.Token{UserId: user.Id, Name: "ordinary", Status: common.TokenStatusEnabled, KeyHash: strings.Repeat("c", 64)}
	require.NoError(t, model.DB.Create(&normal).Error)
	const addr = "192.0.2.67:1700"
	login := performZTAPIRouterRequest(engine, "POST", "/api/auth/login", `{"username":"r3viewer","password":"fixture-pass-r3"}`, "", addr)
	var res ztAPIRealRouterResponse
	require.Equal(t, 200, login.Code)
	require.NoError(t, common.Unmarshal(login.Body.Bytes(), &res))
	require.NotEmpty(t, res.Data.AccessToken)
	for _, tc := range []struct {
		path string
		want int
	}{{"/api/token/", 1}, {"/api/token/search?keyword=Telegram", 0}, {"/api/token/search?keyword=tg2", 0}, {"/api/token/search?keyword=Telegram%20AI", 0}, {"/api/token/search?keyword=ordinary", 1}} {
		t.Run(tc.path, func(t *testing.T) {
			rec := performZTAPIRouterRequest(engine, "GET", tc.path, "", "Bearer "+res.Data.AccessToken, addr)
			require.Equal(t, 200, rec.Code)
			var page struct {
				Success bool
				Data    struct {
					Total int
					Items []struct {
						ID   int
						Name string
					}
				}
			}
			require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &page))
			require.True(t, page.Success)
			require.Equal(t, tc.want, page.Data.Total)
			require.Len(t, page.Data.Items, tc.want)
			require.NotContains(t, rec.Body.String(), "tg2:")
			require.NotContains(t, rec.Body.String(), "Telegram AI")
			if tc.want == 1 {
				require.Equal(t, normal.Id, page.Data.Items[0].ID)
			}
		})
	}
	engine.GET("/r3-token-check", middleware.TokenAuth(), func(c *gin.Context) { c.Status(204) })
	for _, path := range []string{"/api/token/", "/r3-token-check"} {
		rec := performZTAPIRouterRequest(engine, "GET", path, "", "Bearer "+internal.KeyHash, addr)
		require.Equal(t, http.StatusUnauthorized, rec.Code)
	}
}
