package service

import (
	"context"
	"encoding/base64"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestS89T01G(t *testing.T) {
	for _, src := range []string{"gemini-4-hydrogen", "gemini-helium", "gemini-4-neon"} {
		t.Run(src, func(t *testing.T) {
			db, u, k := newQianxingTestDB(t, 15)
			rates := map[string]string{"input_tokens": "0.6", "output_tokens": "3", "cache_read": "0.03", "cache_write": "0.75"}
			expr := `tier("base", p * 1.5 + c * 7.5 + cr * 0.075 + cc * 1.875)`
			q := 772
			if src == "gemini-4-neon" {
				rates = map[string]string{"input_tokens": "1.2", "output_tokens": "6", "cache_read": "0.06", "cache_write": "1.5"}
				expr = `tier("base", p * 3 + c * 15 + cr * 0.15 + cc * 3.75)`
				q = 1544
			}
			raw, e := common.Marshal(relaycommon.ZTAPIPublicationSnapshot{PublicName: "zt-" + src, SourceModel: src, Version: 2, Modality: "text", PriceSourceID: 1, PriceSourceVersion: 1, QianxingCostSourceID: 2, AllowedChannelIDs: []int{15}, VisionInlineInputChannelIDs: []int{15}, BillingDimensions: []string{"input_tokens", "output_tokens", "cache_read", "cache_write"}, SaleUSD: rates})
			require.NoError(t, e)
			digest, e := model.FingerprintZTAPICredential(qianxingFixtureKey)
			require.NoError(t, e)
			var receipts []map[string]any
			for i, op := range []string{"good", "cached", "duplicate"} {
				_, e := model.BeginZTAPIRequestSettlement(model.ZTAPIRequestSettlement{OperationID: op, RequestID: "req-" + op, UserID: u.Id, TokenID: k.Id, TokenUnlimited: k.UnlimitedQuota, PublicModel: "zt-" + src, ReservedQuota: 5000, PriceSnapshotJSON: string(raw), CreatedAt: time.Now().Add(-3 * time.Minute)})
				require.NoError(t, e)
				a, e := model.BeginZTAPIRequestAttempt(op, 15, digest.String(), "/v1/chat/completions")
				require.NoError(t, e)
				a.UpstreamRequestID = "wire-" + op
				require.NoError(t, model.RecordZTAPIRequestAttemptResponse(op, 1, 15, 200, a.UpstreamRequestID))
				_, e = model.PendZTAPIRequestSettlement(op, "{}", `["upstream_usage_missing"]`)
				require.NoError(t, e)
				r := qianxingFixtureReceipt(t, *a, src, 101+i, 2, q, 1142, 29, 0, 0, 0)
				var other map[string]any
				require.NoError(t, common.UnmarshalJsonStr(r["other"].(string), &other))
				other["expr_b64"] = base64.StdEncoding.EncodeToString([]byte(expr))
				other["user_group_ratio"] = -1
				other["billing_mode"] = "tiered_expr"
				other["matched_tier"] = "base"
				other["request_path"] = "/v1/chat/completions"
				dims := other["billing_tokens"].(map[string]any)
				dims["img"] = 1089
				if op == "cached" {
					dims["cc"] = 32
				}
				b, e := common.Marshal(other)
				require.NoError(t, e)
				r["other"] = string(b)
				receipts = append(receipts, r)
				if op == "duplicate" {
					receipts = append(receipts, r)
				}
			}
			for _, want := range []int{1, 0} {
				c, hits := qianxingFixtureClient(t, receipts...)
				n, e := ReconcileZTAPIQianxingPendingOnce(context.Background(), db, c, time.Now().Add(time.Second))
				require.NoError(t, e)
				require.Equal(t, 1, *hits)
				require.Equal(t, want, n)
			}
			var rows []model.ZTAPIRequestSettlement
			require.NoError(t, db.Order("id").Find(&rows).Error)
			require.Len(t, rows, 3)
			require.Equal(t, "settled", rows[0].Status)
			require.EqualValues(t, q/2, rows[0].ChargedQuota)
			for _, r := range rows[1:] {
				require.Equal(t, "pending", r.Status)
				require.Zero(t, r.ChargedQuota)
			}
		})
	}
}
