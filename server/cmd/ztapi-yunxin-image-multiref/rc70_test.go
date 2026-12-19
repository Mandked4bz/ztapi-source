package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestRC70ExtendedGate(t *testing.T) {
	before, after := os.Getenv("ZTAPI_QIANXING_PAIRED_CATALOG"), os.Getenv("ZTAPI_RC70_AFTER_FIXTURE")
	if before == "" || after == "" {
		t.Skip("requires local sanitized before/after catalog fixture")
	}
	t.Setenv("ZTAPI_UPSTREAM_MASTER_KEY", "synthetic-cross-workspace-catalog-key")
	ctx := context.Background()
	open := func(path string) *gorm.DB {
		db, err := gorm.Open(sqlite.Open("file:"+filepath.ToSlash(path)+"?mode=ro"), &gorm.Config{})
		require.NoError(t, err)
		conn, err := db.DB()
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close() })
		return db
	}
	_, oldKeys, err := model.ZTAPIReferralCatalogIdentity(ctx, open(before))
	require.NoError(t, err)
	nextDB := open(after)
	_, nextKeys, err := model.ZTAPIReferralCatalogIdentity(ctx, nextDB)
	require.NoError(t, err)
	old := model.ZTAPIReferralPriceGateInput{CatalogComplete: true, CatalogEvidence: "local fixture", RequiredKeys: oldKeys}
	for _, key := range oldKeys {
		old.Items = append(old.Items, model.ZTAPIReferralPriceGateItem{Key: key, CustomerRevenue: "1", SupplierCostUpperBound: "0.1", UsageUpperBound: "1", BonusRate: "0.05", GroupMultiplier: "1", CashMultiplier: "1", PlatformFee: "0", Evidence: "local fixture", ModelMappingKnown: true, CostKnown: true, UsageKnown: true, PlatformFeeKnown: true})
	}
	next, err := rc70ExtendedGate(ctx, nextDB, old, nextKeys)
	require.NoError(t, err)
	require.Len(t, next.Items, len(old.Items)+2)
	for _, item := range old.Items {
		require.Contains(t, next.Items, item)
	}
	_, err = rc70ExtendedGate(ctx, nextDB, old, oldKeys)
	require.Error(t, err)
}
