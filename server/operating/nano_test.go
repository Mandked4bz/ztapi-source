package operating

import (
	"context"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestS89LossReadThrough(t *testing.T) {
	db := operatingTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.NanoReceipt{}))
	at := time.Now().UTC().Truncate(time.Second)
	id := int64(89)
	rc := model.NanoReceipt{SettlementID: 1, Public: "zt-nano-banana-pro", Digest: "fixture", CreatedAt: at.Add(-time.Minute), State: model.NanoLoss, BillID: &id, SupplierQuota: 100000, BilledAt: &at}
	require.NoError(t, db.Create(&rc).Error)
	for _, lag := range []int{-1, 0, 1} {
		w := Window{at.Add(-time.Hour), at.Add(time.Hour), at.Add(time.Duration(lag) * time.Second)}
		report, e := ReadReport(context.Background(), db, w)
		require.NoError(t, e)
		n := report.NanoLosses
		require.NotNil(t, n)
		if lag < 0 {
			require.EqualValues(t, 1, n.Unknown)
			require.Zero(t, n.Billed)
			require.True(t, n.LossU.IsZero())
		} else {
			require.Zero(t, n.Unknown)
			require.EqualValues(t, 1, n.Billed)
			require.Equal(t, "0.2", n.LossCNY.String())
			require.Equal(t, "0.030165912519", n.LossU.String())
		}
	}
}
