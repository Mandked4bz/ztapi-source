package model

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestZTAPIRC70PairedCatalogFlip(t *testing.T) {
	path := os.Getenv("ZTAPI_QIANXING_PAIRED_CATALOG")
	if path == "" {
		t.Skip("set sanitized 37-model paired catalog fixture")
	}
	t.Setenv("ZTAPI_UPSTREAM_MASTER_KEY", "synthetic-cross-workspace-catalog-key")
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	copyPath := filepath.Join(t.TempDir(), "catalog.sqlite")
	require.NoError(t, os.WriteFile(copyPath, raw, 0600))
	db, err := gorm.Open(sqlite.Open(copyPath), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	prev := DB
	DB = db
	conn, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { DB = prev; _ = conn.Close() })
	ctx := context.Background()
	before, keys, err := ZTAPIReferralCatalogIdentity(ctx, db)
	require.NoError(t, err)
	var history []ZTAPIModelPublicationSnapshot
	require.NoError(t, db.Find(&history).Error)
	baseline := func(tx *gorm.DB) error {
		h, k, e := ZTAPIReferralCatalogIdentity(ctx, tx)
		require.NoError(t, e)
		require.Equal(t, before, h)
		require.Equal(t, keys, k)
		return nil
	}
	stage := func(tx *gorm.DB) error {
		h, k, e := ZTAPIReferralCatalogIdentity(ctx, tx)
		require.NoError(t, e)
		require.NotEqual(t, before, h)
		require.Len(t, k, len(keys)+2)
		items, e := BuildZTAPIRC70KimiPriceGateItems(tx)
		require.NoError(t, e)
		for _, d := range []string{"cache_write_5m", "cache_write_1h"} {
			key := "kimi-k3/" + ZTAPIProtocolOpenAICompatible + "/channel:2/tier:1/" + d
			require.Contains(t, k, key)
			require.Contains(t, items, key)
		}
		return nil
	}
	_, err = ApplyZTAPIRC70Catalog(ctx, 1, true, baseline, stage)
	require.NoError(t, err)
	require.NoError(t, baseline(db))
	_, err = ApplyZTAPIRC70Catalog(ctx, 1, false, baseline, func(*gorm.DB) error { return errors.New("fixture cost gate refused") })
	require.Error(t, err)
	require.NoError(t, baseline(db))
	InvalidateZTAPIAliasCache()
	_, err = GetZTAPIRuntimePublication("zt-kimi-k3")
	require.NoError(t, err)
	ztapiAliasCache.RLock()
	oldAliases, oldSources := ztapiAliasCache.aliases, ztapiAliasCache.sources
	ztapiAliasCache.RUnlock()
	result, err := ApplyZTAPIRC70Catalog(ctx, 1, false, baseline, stage)
	require.NoError(t, err)
	require.NotEqualValues(t, 1673, result.KimiSnapshotID)
	require.NotEqualValues(t, 1726, result.SunburstSnapshotID)
	// Reproduce another live Web process which still has the prior cache.
	ztapiAliasCache.Lock()
	ztapiAliasCache.epoch++
	ztapiAliasCache.aliases, ztapiAliasCache.sources = oldAliases, oldSources
	ztapiAliasCache.loaded, ztapiAliasCache.loadedAt = true, time.Now()
	ztapiAliasCache.Unlock()
	t.Cleanup(InvalidateZTAPIAliasCache)
	for alias, id := range map[string]int64{"zt-kimi-k3": result.KimiSnapshotID, "zt-gpt-image-2.5-sunburst": result.SunburstSnapshotID} {
		publication, err := GetZTAPIRuntimePublication(alias)
		require.NoError(t, err)
		require.Equal(t, id, publication.SnapshotID)
	}
	publications, err := loadZTAPIActivePublications(db)
	require.NoError(t, err)
	public := buildZTAPIPublicCatalog(publications)
	require.Len(t, public, 37)
	vision, textOnly := 0, 0
	for _, row := range public {
		if row.SupportsVision {
			vision++
		} else if row.Modality == ZTAPIModalityText {
			textOnly++
		}
	}
	require.Equal(t, 20, vision)
	require.Equal(t, 14, textOnly)
	for _, old := range history {
		var stored ZTAPIModelPublicationSnapshot
		require.NoError(t, db.First(&stored, old.ID).Error)
		require.Equal(t, old, stored)
	}
	if export := os.Getenv("ZTAPI_RC70_PAIRED_OUTPUT"); export != "" {
		require.NoError(t, db.Exec("VACUUM INTO ?", export).Error)
	}
}
