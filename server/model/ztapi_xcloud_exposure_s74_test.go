package model

import (
	"database/sql"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func testWorkbenchBoundedSampleProjection(t *testing.T) {
	require.NoError(t, MigrateZTAPIXcloudSampleMargin(DB))
	f := newCommercialMySQLFixture(t, DB, 1000)
	f.input.PublicModel = "zt-claude-sonnet-5.5"
	f.input.Status = ZTAPISettlementPending
	f.input.Dispatched = true
	f.input.ReservedQuota = 265949
	f.input.PriceSnapshotJSON = `{"PricePolicy":"xcloud_token_quota_guard_v1","SourceModel":"claude-sonnet-5-5","AllowedChannelIDs":[4]}`
	require.NoError(t, DB.Create(&f.input).Error)
	now := time.Now().UTC()
	src := "claude-sonnet-5-5"
	require.NoError(t, DB.Create(&xcloudSampleRoute{SourceModel: src, ChannelID: 4, ObservedAt: now.Unix(), CredentialSHA256: sampleTestCredential}).Error)
	require.NoError(t, DB.Create(&xcloudSampleRequest{SourceModel: src, ChannelID: 4, SettlementID: f.input.ID, Status: "pending", CreatedAt: now.Add(-time.Hour), CredentialSHA256: sampleTestCredential}).Error)
	t.Cleanup(func() {
		_ = DB.Where("source_model = ? AND channel_id = ?", src, 4).Delete(&xcloudSampleRoute{}).Error
		_ = DB.Delete(&xcloudSampleRequest{}, f.input.ID).Error
	})
	assertProjection := func(want bool) {
		require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
			ready, err := xcloudSampleRouteReadyReadOnly(tx, src, 4, now)
			require.NoError(t, err)
			require.Equal(t, want, ready)
			return nil
		}, &sql.TxOptions{ReadOnly: true}))
	}
	assertProjection(true)
	require.NoError(t, XcloudSampleRouteReady(DB, src, 4))
	require.NoError(t, DB.Model(&f.input).Update("reserved_quota", sampleWatchReviewBudgetQuota+1).Error)
	assertProjection(false)
	require.ErrorIs(t, XcloudSampleRouteReady(DB, src, 4), ErrXcloudSampleReconciliationUnavailable)
	require.NoError(t, DB.Model(&f.input).Updates(map[string]any{"reserved_quota": 265949, "price_snapshot_json": `{"AllowedChannelIDs":[4],"SourceModel":"claude-sonnet-5-5"}`}).Error)
	assertProjection(false)
	require.ErrorIs(t, XcloudSampleRouteReady(DB, src, 4), ErrXcloudSampleRouteUnavailable)
}
