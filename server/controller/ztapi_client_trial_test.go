package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestZTAPIClientTrialWrongModelReserveReturns403BeforeCreatingHold(t *testing.T) {
	t.Setenv("ZTAPI_CLIENT_TRIAL_ENABLED", "true")
	db, err := gorm.Open(sqlite.Open("file:trial-reserve-http?mode=memory&cache=shared"))
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	oldDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = oldDB; _ = sqlDB.Close() })
	require.NoError(t, model.MigrateZTAPIClientTrials(db))
	require.NoError(t, db.AutoMigrate(&model.Token{}, &model.ZTAPIRequestSettlement{}))
	policy := model.ZTAPIClientTrial{UserID: 43, WorkbenchClientOnly: true, AllowedModels: "zt-gpt-6.2-sol,zt-gpt-6.2-astra,zt-gpt-6.3-astra"}
	require.NoError(t, db.Create(&policy).Error)
	router := gin.New()
	for _, name := range []string{"zt-claude-opus-5.5", "zt-gpt-image-2.5-flare"} {
		token := model.Token{UserId: 43, KeyHash: name, WorkbenchOnly: true, Status: common.TokenStatusEnabled,
			ModelLimitsEnabled: true, ModelLimits: name, RemainQuota: 1000, ExpiredTime: time.Now().Add(time.Hour).Unix()}
		require.NoError(t, db.Create(&token).Error)
		router.POST("/"+name, func(c *gin.Context) {
			c.Set("id", token.UserId)
			c.Set("token_id", token.Id)
			c.Next()
		}, ReserveZTAPIWorkbench(1000))
		body := `{"task":"5afe26a0-c454-456b-862e-c87197ae8098","request":"ae171d22-3820-46ab-87c4-8d49774e7831","model":"` + name + `","legs":[{"stage":"main","wire":"test"}]}`
		req := httptest.NewRequest(http.MethodPost, "/"+name, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusForbidden, rec.Code, rec.Body.String())
		require.Contains(t, rec.Body.String(), "client_trial_restricted")
	}
	var holds int64
	require.NoError(t, db.Model(&model.ZTAPIRequestSettlement{}).Count(&holds).Error)
	require.Zero(t, holds)
	require.NoError(t, db.First(&policy, 43).Error)
	require.Nil(t, policy.ActivatedAt)
}
