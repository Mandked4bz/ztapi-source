package controller

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestZTAPIUsernameClaimRevokesSessionAndPreservesTrial(t *testing.T) {
	db := setupZTAPIAuthControllerTest(t)
	require.NoError(t, db.AutoMigrate(&model.ZTAPIClientTrial{}))
	engine := newZTAPIUserPasswordEngine()
	engine.PUT("/user/self/username", middleware.UserAuth(), ClaimSelfUsername)
	const password = "current-password-123"
	u := createZTAPIPasswordUser(t, db, "zt_trial_023_abcd", password, common.RoleCommonUser)
	require.NoError(t, db.Create(&model.ZTAPIClientTrial{UserID: u.Id, Slot: 23, Batch: "fixture", GrantQuota: 5000000, WorkbenchClientOnly: true}).Error)
	login := loginZTAPIPasswordUser(t, engine, u.Username, password)
	for _, payload := range []string{`{"username":"admin-example","original_password":"current-password-123"}`, `{"username":"123456","original_password":"current-password-123"}`, `{"username":"newcustomer","original_password":"incorrect"}`} {
		resp := performZTAPIUserPasswordRequest(engine, http.MethodPut, "/user/self/username", login.Data.AccessToken, u.Id, payload)
		require.NotContains(t, resp.Body.String(), `"success":true`)
	}
	resp := performZTAPIUserPasswordRequest(engine, http.MethodPut, "/user/self", login.Data.AccessToken, u.Id, `{"username":"bypass"}`)
	require.NotContains(t, resp.Body.String(), `"success":true`)
	resp = performZTAPIUserPasswordRequest(engine, http.MethodPut, "/user/self/username", login.Data.AccessToken, u.Id, fmt.Sprintf(`{"username":"NewCustomer","original_password":%q}`, password))
	assertZTAPIPasswordUpdateSucceeded(t, resp)
	assertManagementCredentialStatus(t, engine, u.Id, login.Data.AccessToken, http.StatusUnauthorized)
	var stored model.User
	require.NoError(t, db.First(&stored, u.Id).Error)
	require.Equal(t, "newcustomer", stored.Username)
	require.Equal(t, u.Username, stored.PreviousUsername)
	require.Equal(t, u.Quota, stored.Quota)
	var trial model.ZTAPIClientTrial
	require.NoError(t, db.First(&trial, "user_id = ?", u.Id).Error)
	require.Nil(t, trial.ActivatedAt)
	require.Nil(t, trial.PromotedAt)
	require.Equal(t, 23, trial.Slot)
	login = loginZTAPIPasswordUser(t, engine, "newcustomer", password)
	resp = performZTAPIUserPasswordRequest(engine, http.MethodPut, "/user/self/username", login.Data.AccessToken, u.Id, fmt.Sprintf(`{"username":"secondname","original_password":%q}`, password))
	require.NotContains(t, resp.Body.String(), `"success":true`)
}
