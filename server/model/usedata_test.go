package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestQuotaAnalyticsSlavePostsEventWithoutStartingFlusher(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&User{}, &QuotaData{}))
	old, oldMaster, oldCache := DB, common.IsMasterNode, CacheQuotaData
	t.Cleanup(func() { DB, common.IsMasterNode, CacheQuotaData = old, oldMaster, oldCache })
	DB, common.IsMasterNode, CacheQuotaData = db, false, make(map[string]*QuotaData)
	require.NoError(t, db.Create(&User{Id: 90, Username: "analytics-fixture", AffCode: "analytics90"}).Error)
	UpdateQuotaData()
	LogQuotaData(90, "analytics-fixture", "model", 4, 12345, 7)
	require.Empty(t, CacheQuotaData)
	common.IsMasterNode = true
	LogQuotaData(90, "analytics-fixture", "model", 3, 12346, 5)
	require.Len(t, CacheQuotaData, 1)
	SaveQuotaDataCache()
	require.Empty(t, CacheQuotaData)
	var rows []QuotaData
	require.NoError(t, db.Find(&rows).Error)
	require.Len(t, rows, 1)
	require.Equal(t, 2, rows[0].Count)
	require.Equal(t, 7, rows[0].Quota)
	require.Equal(t, 12, rows[0].TokenUsed)
}
