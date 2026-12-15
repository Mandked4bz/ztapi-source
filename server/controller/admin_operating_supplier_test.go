package controller_test

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/operating"
	"github.com/stretchr/testify/require"
)

func TestOperatingSupplierBalanceCASAndPermission(t *testing.T) {
	db, engine := setupChannelControllerTest(t)
	require.NoError(t, db.AutoMigrate(&model.Option{}))
	originalOptions := common.OptionMap
	common.OptionMap = make(map[string]string)
	t.Cleanup(func() { common.OptionMap = originalOptions })
	const path = "/api/admin/operating-pnl/supplier-balances"
	const valid = `{"yunxin_points":"121.50","xcloud_nominal_usd":"18.25","expected_revision":""}`
	for _, role := range []int{common.RoleSupportUser, common.RoleFinanceUser, common.RoleAdminUser} {
		op, token := createChannelOperator(t, db, fmt.Sprintf("balance-role-%d", role), role)
		assertChannelRequestDenied(t, performChannelRequest(t, engine, http.MethodPut, path, op, token, valid, ""))
	}
	root, token := createChannelOperator(t, db, "balance-root", common.RoleRootUser)
	write := func(payload string) int {
		return performChannelRequest(t, engine, http.MethodPut, path, root, token, payload, "").Code
	}
	require.Equal(t, http.StatusBadRequest, write(`{"yunxin_points":"1","xcloud_nominal_usd":"2"}`))
	require.Equal(t, http.StatusBadRequest, write(`{"yunxin_points":"-1","xcloud_nominal_usd":"0","expected_revision":""}`))
	require.Equal(t, http.StatusOK, write(valid))
	first, _, err := operating.ReadManualSupplierSnapshot(db)
	require.NoError(t, err)
	require.NotNil(t, first)
	require.Equal(t, "121.5", first.YunxinPoints)
	require.Len(t, first.Revision, 64)
	require.Equal(t, http.StatusConflict, write(valid))
	require.Equal(t, http.StatusOK, write(fmt.Sprintf(`{"yunxin_points":"1","xcloud_nominal_usd":"0","expected_revision":"%s"}`, first.Revision)))
	last, _, err := operating.ReadManualSupplierSnapshot(db)
	require.NoError(t, err)
	require.Equal(t, "0", last.XcloudNominalUSD)
	require.NotEqual(t, first.Revision, last.Revision)

	qianxingUpdate := fmt.Sprintf(`{"qianxing_nominal_usd":"498.25","expected_revision":"%s"}`, last.Revision)
	require.Equal(t, http.StatusOK, write(qianxingUpdate))
	withQianxing, _, err := operating.ReadManualSupplierSnapshot(db)
	require.NoError(t, err)
	require.Equal(t, "498.25", withQianxing.QianxingNominalUSD)
	require.NotNil(t, withQianxing.QianxingObservedAt)
	require.Equal(t, last.ObservedAt, withQianxing.ObservedAt)
	require.Equal(t, last.YunxinPoints, withQianxing.YunxinPoints)
	require.Equal(t, last.XcloudNominalUSD, withQianxing.XcloudNominalUSD)
	require.Equal(t, http.StatusConflict, write(qianxingUpdate))
	require.Equal(t, http.StatusBadRequest, write(fmt.Sprintf(`{"qianxing_nominal_usd":"-1","expected_revision":"%s"}`, withQianxing.Revision)))

	require.Equal(t, http.StatusOK, write(fmt.Sprintf(`{"yunxin_points":"2","xcloud_nominal_usd":"1","expected_revision":"%s"}`, withQianxing.Revision)))
	legacyEdit, _, err := operating.ReadManualSupplierSnapshot(db)
	require.NoError(t, err)
	require.Equal(t, withQianxing.QianxingNominalUSD, legacyEdit.QianxingNominalUSD)
	require.Equal(t, withQianxing.QianxingObservedAt, legacyEdit.QianxingObservedAt)

	require.Equal(t, http.StatusOK, write(fmt.Sprintf(`{"yunxin_points":"3","expected_revision":"%s"}`, legacyEdit.Revision)))
	onlyYunxin, _, err := operating.ReadManualSupplierSnapshot(db)
	require.NoError(t, err)
	require.Equal(t, "3", onlyYunxin.YunxinPoints)
	require.NotNil(t, onlyYunxin.YunxinObservedAt)
	require.Equal(t, legacyEdit.ObservedAt, onlyYunxin.ObservedAt)
	require.Equal(t, legacyEdit.XcloudNominalUSD, onlyYunxin.XcloudNominalUSD)
	require.Nil(t, onlyYunxin.XcloudObservedAt)
	require.Equal(t, legacyEdit.QianxingObservedAt, onlyYunxin.QianxingObservedAt)
}
