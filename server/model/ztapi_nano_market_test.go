//go:build s89offline

package model

import (
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"strings"
	"testing"
)

func TestS89MarketGate(t *testing.T) {
	t.Setenv("ZTAPI_PROFIT_PUBLICATION_HMAC", strings.Repeat("4c", 32))
	db := setupBalanceLedgerTestDB(t)
	require.NoError(t, db.AutoMigrate(&ZTAPIModelConfig{}, &ZTAPIModelPriceSource{}, &ZTAPIModelPublicationSnapshot{}))
	for _, src := range []string{"nano-banana-2", "nano-banana-pro"} {
		require.NoError(t, SeedOfflineNano(db, src))
	}
	for _, other := range []string{"nano-banana-3", "nano-banana-2.1", "gpt-image-2.6"} {
		require.Error(t, SeedOfflineNano(db, other))
	}
	visible := func() []string {
		pubs, e := workbenchMarketPublications(db)
		require.NoError(t, e)
		var names []string
		for _, p := range pubs {
			require.Equal(t, ZTAPIModalityImage, p.Modality)
			names = append(names, p.PublicName)
		}
		return names
	}
	require.Len(t, visible(), 2)
	fail := func(alias string) {
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return nanoSample(tx, alias, true) }))
	}
	fail("zt-nano-banana-pro")
	require.Equal(t, []string{"zt-nano-banana-2"}, visible())
	for i := 0; i < 20; i++ {
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return nanoSample(tx, "zt-nano-banana-2", false) }))
	}
	for i := 0; i < 3; i++ {
		require.Len(t, visible(), 1)
		fail("zt-nano-banana-2")
	}
	require.Empty(t, visible())
}
