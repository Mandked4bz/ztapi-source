package service

import (
	"context"
	"encoding/base64"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestS89NanoLateStatement(t *testing.T) {
	db, u, k := newQianxingTestDB(t, 16)
	require.NoError(t, db.AutoMigrate(&model.NanoReceipt{}, &model.NanoGate{}))
	require.NoError(t, db.Create(&model.NanoGate{Public: "zt-nano-banana-2"}).Error)
	digest, e := model.FingerprintZTAPICredential(qianxingFixtureKey)
	require.NoError(t, e)
	r, e := model.BeginZTAPIRequestSettlement(model.ZTAPIRequestSettlement{OperationID: "op", RequestID: "req", UserID: u.Id, TokenID: k.Id, TokenUnlimited: k.UnlimitedQuota, PublicModel: "zt-nano-banana-2", ReservedQuota: 40000, PriceSnapshotJSON: `{"PricePolicy":"qianxing_nano_square_v1","PublicName":"zt-nano-banana-2","SaleUSD":{"image_count":"0.08"},"AllowedChannelIDs":[16],"SourceModel":"nano-banana-2"}`})
	require.NoError(t, e)
	_, e = model.BeginZTAPIRequestAttempt("op", 16, digest.String(), "images")
	require.NoError(t, e)
	require.NoError(t, model.RecordZTAPIRequestAttemptResponse("op", 1, 16, 200, "wire-16"))
	_, e = model.StageNano("op", "wire-16", true)
	require.NoError(t, e)
	at := time.Now()
	other := map[string]any{"billing_mode": "tiered_expr", "matched_tier": "base", "billing_unit": "request", "request_path": "/v1beta/models/nano-banana-2:generateContent", "fixed_price": 0.01, "image_count": 1, "group_ratio": 20, "user_group_ratio": -1, "expr_b64": base64.StdEncoding.EncodeToString([]byte(`tier("base", fixed(0.01)) * image_count`))}
	bill := map[string]any{"id": 123, "type": 2, "created_at": at.Unix(), "quota": 100000, "request_id": "wire-16", "model_name": "nano-banana-2", "group": "nano-banana-pro"}
	for i, mode := range []string{"duplicate", "conflict", "unique", "replay"} {
		other["image_count"] = 1
		if mode == "conflict" {
			other["image_count"] = 2
		}
		wire, e := common.Marshal(other)
		require.NoError(t, e)
		bill["other"] = string(wire)
		batch := []map[string]any{bill}
		if mode == "duplicate" {
			batch = append(batch, bill)
		}
		c, hits := qianxingFixtureClient(t, batch...)
		n, e := ReconcileZTAPIQianxingPendingOnce(context.Background(), db, c, at.Add(120*time.Second))
		require.NoError(t, e)
		require.Zero(t, n)
		var rc model.NanoReceipt
		require.NoError(t, db.First(&rc, r.ID).Error)
		if i < 2 {
			require.Equal(t, model.NanoUnknown, rc.State)
		} else {
			require.Equal(t, model.NanoLoss, rc.State)
			require.EqualValues(t, 100000, rc.SupplierQuota)
		}
		if i == 3 {
			require.Zero(t, *hits)
		} else {
			require.Equal(t, 1, *hits)
		}
		var fresh model.User
		require.NoError(t, db.First(&fresh, u.Id).Error)
		require.Equal(t, 100000, fresh.Quota)
		require.False(t, model.NanoAvailable(db, r.PublicModel))
	}
}
