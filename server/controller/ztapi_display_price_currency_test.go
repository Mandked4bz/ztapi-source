package controller

import (
	"math"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestZTAPIDisplayPriceCurrencyInUserCatalog(t *testing.T) {
	t.Setenv("ZTAPI_CNY_TOPUP_PUBLIC", "false")
	db := setupModelListControllerTestDB(t)
	seedPublicModelListSnapshot(t, db, "gpt-5.5", "zt-gpt-5.5")
	require.NoError(t, db.Create(&model.User{Id: 1003, Username: "price-currency-user", Password: "password", Group: "default", Status: common.UserStatusEnabled}).Error)
	old := operation_setting.USDExchangeRate
	t.Cleanup(func() { operation_setting.USDExchangeRate = old })
	for _, tc := range []struct {
		name string
		rate float64
		want bool
	}{
		{"configured", 7.3, true}, {"zero", 0, false}, {"negative", -1, false}, {"nan", math.NaN(), false}, {"infinity", math.Inf(1), false}, {"extreme", 1e100, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			operation_setting.USDExchangeRate = tc.rate
			recorder := httptest.NewRecorder()
			ctx, _ := gin.CreateTestContext(recorder)
			ctx.Request = httptest.NewRequest(http.MethodGet, "/api/user/models", nil)
			ctx.Set("id", 1003)
			GetUserModels(ctx)
			var body struct {
				Success bool     `json:"success"`
				Data    []string `json:"data"`
				Rate    *float64 `json:"display_cny_per_unit"`
			}
			require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &body))
			require.True(t, body.Success)
			require.Equal(t, []string{"zt-gpt-5.5"}, body.Data)
			if tc.want {
				require.NotNil(t, body.Rate)
				require.Equal(t, tc.rate, *body.Rate)
			} else {
				require.Nil(t, body.Rate)
			}
		})
	}
}

func TestZTAPIPublicRechargeDisplayRate(t *testing.T) {
	t.Setenv("ZTAPI_CNY_TOPUP_PUBLIC", "true")
	for _, tc := range []struct {
		raw  string
		want float64
	}{{"7.00", 7}, {"7.25", 7.25}, {"", 7.3}, {"NaN", 7.3}, {"-7", 7.3}, {"101", 7.3}, {"1e1000000", 7.3}} {
		t.Run(tc.raw, func(t *testing.T) {
			t.Setenv("ZTAPI_CNY_TOPUP_CNY_PER_U", tc.raw)
			rate, valid := effectiveDisplayCNYRate(7.3)
			require.True(t, valid)
			require.Equal(t, tc.want, rate)
		})
	}
	t.Setenv("ZTAPI_CNY_TOPUP_CNY_PER_U", "7.00")
	t.Setenv("ZTAPI_CNY_TOPUP_PUBLIC", "false")
	rate, valid := effectiveDisplayCNYRate(7.3)
	require.True(t, valid)
	require.Equal(t, 7.3, rate)
}

func TestZTAPIPublicAlipayPromo(t *testing.T) {
	setting := operation_setting.GetPaymentSetting()
	old := *setting
	t.Cleanup(func() { *setting = old })
	setting.ComplianceConfirmed = true
	setting.ComplianceTermsVersion = operation_setting.CurrentComplianceTermsVersion
	t.Setenv("ZTAPI_CNY_TOPUP_PUBLIC", "true")
	t.Setenv("ZTAPI_CNY_TOPUP_ENABLED", "true")
	t.Setenv("ZTAPI_CNY_TOPUP_CNY_PER_U", "7.00")
	t.Setenv("ZTAPI_CNY_TOPUP_METHODS", "alipay")
	rate, ok := publicAlipayDisplayRate()
	require.True(t, ok)
	require.Equal(t, 7.0, rate)
	for _, methods := range []string{"wxpay", "", "alipay,alipay", "alipay,invalid"} {
		t.Setenv("ZTAPI_CNY_TOPUP_METHODS", methods)
		_, ok := publicAlipayDisplayRate()
		require.False(t, ok)
	}
}
