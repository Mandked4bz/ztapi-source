package model

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	gormmysql "gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// The optional local fixture contains production catalog metadata only. No
// production credential or customer table is imported into the test database.
func TestZTAPIClaude56SharedCatalog(t *testing.T) {
	path := os.Getenv("ZTAPI_CLAUDE56_CATALOG_FIXTURE")
	if path == "" {
		t.Skip("set ZTAPI_CLAUDE56_CATALOG_FIXTURE to the local sanitized catalog export")
	}
	t.Setenv("ZTAPI_UPSTREAM_MASTER_KEY", "synthetic-cross-workspace-catalog-key")
	t.Setenv("ZTAPI_SOURCE_COMMIT", strings.Repeat("a", 40))
	file, err := os.Open(path)
	require.NoError(t, err)
	defer file.Close()
	raw := make(map[string][]map[string]any)
	dec := json.NewDecoder(file)
	dec.UseNumber()
	require.NoError(t, dec.Decode(&raw))
	previous := DB
	dialect := sqlite.Open(filepath.Join(t.TempDir(), "catalog.sqlite"))
	if dsn := os.Getenv("ZTAPI_COMMERCIAL_MYSQL_TEST_DSN"); dsn != "" {
		safe, err := commercialMySQLTestDSN(dsn, true)
		require.NoError(t, err)
		dialect = gormmysql.Open(safe)
	}
	db, err := gorm.Open(dialect, &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	DB = db
	conn, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { DB = previous; _ = conn.Close() })
	require.NoError(t, db.AutoMigrate(&Channel{}, &Ability{}, &ZTAPICatalogLock{}, &ZTAPIModelConfig{}, &Option{},
		&ZTAPIAuditEvent{}, &ZTAPIModelPublicationSnapshot{}, &ZTAPIModelPriceSource{}))
	for _, name := range []string{"ztapi_audit_events", "channels", "abilities", "ztapi_model_configs", "ztapi_model_publication_snapshots", "ztapi_model_price_sources", "options"} {
		for _, row := range raw[name] {
			for k, v := range row {
				if num, ok := v.(json.Number); ok {
					row[k] = num.String()
				}
			}
			if name == "channels" {
				// Omit production credential material even if a fixture mistakenly contains it.
				delete(row, "ztapi_key_ciphertext")
				row["key"] = ""
				row["ztapi_key_ciphertext"], err = encryptZTAPIChannelKey(fmt.Sprintf("synthetic-m2-channel-%v", row["id"]))
				require.NoError(t, err)
			}
			require.NoError(t, db.Table(name).Create(&row).Error, "seed %s", name)
		}
	}
	ctx := context.Background()
	active, err := loadZTAPIQuotedPublications(db)
	require.NoError(t, err)
	if len(active) != 37 {
		var configs []ZTAPIModelConfig
		require.NoError(t, db.Where("published=?", true).Find(&configs).Error)
		seen := map[string]bool{}
		for _, p := range active {
			seen[p.PublicName] = true
		}
		for _, cfg := range configs {
			if !seen[cfg.PublicNameValue()] {
				var snap ZTAPIModelPublicationSnapshot
				require.NoError(t, db.First(&snap, cfg.PublicationSnapshotID).Error)
				_, reason := ztapiQianxingRetailSnapshot(db, &snap)
				t.Logf("missing %s: %v", cfg.SourceModel, reason)
			}
		}
	}
	require.Equal(t, 37, len(active))
	expected := map[string]int64{}
	for _, pub := range active {
		expected[pub.PublicName] = pub.SnapshotID
	}
	before, keys, err := ZTAPIReferralCatalogIdentity(ctx, db)
	require.NoError(t, err)
	in := ZTAPIClaude56LaunchInput{OperatorID: 1, ApprovedAt: time.Now().Unix(), CredentialSHA256: common.HashZTAPIKey("synthetic-m2-channel-14"), ExpectedIDs: expected}
	check := func(tx *gorm.DB, ids map[string]int64) error {
		require.Len(t, ids, 39)
		after, nextKeys, err := ZTAPIReferralCatalogIdentity(ctx, tx)
		require.NoError(t, err)
		require.NotEqual(t, before, after)
		require.Len(t, nextKeys, len(keys)+10)
		pubs, err := loadZTAPIQuotedPublications(tx)
		require.NoError(t, err)
		require.Equal(t, 39, len(pubs))
		for _, p := range pubs {
			if prev, ok := expected[p.PublicName]; ok {
				require.Equal(t, prev, p.SnapshotID)
				continue
			}
			require.Equal(t, []int{14}, p.AllowedChannelIDs)
			require.Len(t, p.BillingDimensions, 5)
			require.True(t, common.ZTAPIRC70SupportsVision(p.PublicName, p.SourceModel))
			var snap ZTAPIModelPublicationSnapshot
			require.NoError(t, tx.First(&snap, p.SnapshotID).Error)
			var cost ZTAPIModelPriceSource
			require.NoError(t, tx.First(&cost, snap.QianxingCostSourceID).Error)
			items, err := ztapiQianxingReferralItems(snap, cost)
			require.NoError(t, err)
			require.Len(t, items, 5)
			require.Equal(t, 5, len(p.SaleUSD))
			if p.SourceModel == "claude-opus-5-6" {
				require.Equal(t, map[string]string{"input_tokens": "3.1200000000", "output_tokens": "15.6000000000", "cache_read": "0.1560000000", "cache_write_5m": "3.9000000000", "cache_write_1h": "6.2400000000"}, p.SaleUSD)
			} else {
				require.Equal(t, map[string]string{"input_tokens": "1.5600000000", "output_tokens": "7.8000000000", "cache_read": "0.0780000000", "cache_write_5m": "1.9500000000", "cache_write_1h": "3.1200000000"}, p.SaleUSD)
			}
			for _, item := range items {
				bucket, err := ztapiProfitBucket(item, decimal.RequireFromString("6.63"))
				require.NoError(t, err)
				require.True(t, bucket.MeetsFloor)
			}
			snap.OutputPricePerMillion++
			_, err = ztapiQianxingRetailSnapshot(tx, &snap)
			require.Error(t, err)
		}
		return nil
	}
	_, err = ApplyZTAPIClaude56Launch(ctx, in, true, check)
	require.NoError(t, err)
	active, err = loadZTAPIQuotedPublications(db)
	require.NoError(t, err)
	require.Len(t, active, 37)
	_, err = ApplyZTAPIClaude56Launch(ctx, in, false, check)
	require.NoError(t, err)
	if export := os.Getenv("ZTAPI_CLAUDE56_CATALOG_OUTPUT"); export != "" && db.Dialector.Name() == "sqlite" {
		require.NoError(t, db.Exec("VACUUM INTO ?", export).Error)
	}
	_, err = ApplyZTAPIClaude56Launch(ctx, in, false, check)
	require.Error(t, err)
}
