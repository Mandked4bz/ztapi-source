package service

import (
	"encoding/base64"
	"encoding/json"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

func verifiedNanoBill(b xcloudTokenLogRow, a model.ZTAPIRequestAttempt, now time.Time) bool {
	if b.Type != 2 || !b.ExplicitQuota || b.ID <= 0 || b.Quota <= 0 || b.Quota > 5_000_000 || b.RequestID != a.UpstreamRequestID || b.RequestID == "" || !model.NanoSKU("zt-"+b.ModelName) || b.Group != "nano-banana-pro" || b.CreatedAt < a.CreatedAt.Unix()-3 || b.CreatedAt > now.Unix()+3 {
		return false
	}
	m, ok := decodeQianxingStatementUsage(b.Other)
	if !ok || m.BillingMode != "tiered_expr" || m.RequestPath != "/v1beta/models/"+b.ModelName+":generateContent" || !qianxingStatRatio(m, "20") || m.UserGroupRatio != "-1" || len(m.ToolSurcharges) != 0 || len(m.BillingTokens) != 0 {
		return false
	}
	if b.Quota == 100000 {
		if m.MatchedTier != "base" {
			return false
		}
		raw, e := base64.StdEncoding.DecodeString(m.Expression)
		if e != nil || string(raw) != `tier("base", fixed(0.01)) * image_count` {
			return false
		}
	}
	var details struct {
		Price json.Number `json:"fixed_price"`
		Count int         `json:"image_count"`
		Unit  string      `json:"billing_unit"`
	}
	if common.UnmarshalJsonStr(b.Other, &details) != nil || details.Count != 1 || details.Unit != "request" {
		return false
	}
	price, e := decimal.NewFromString(details.Price.String())
	expectedQuota := price.Mul(decimal.NewFromInt(20 * 500000))
	return e == nil && price.IsPositive() && expectedQuota.Equal(decimal.NewFromInt(b.Quota))
}

// Only released orders qualify. Sharing the statement cache prevents a
// second supplier read when both token and image records are pending.
func reconcileNanoLosses(db *gorm.DB, load func(model.ZTAPIRequestAttempt) map[string][]xcloudTokenLogRow, now time.Time) error {
	var after uint
	for {
		var rows []struct {
			model.ZTAPIRequestAttempt
			OperationID string
		}
		err := db.Table("nano_receipts n").Select("a.*, s.operation_id").
			Joins("JOIN ztapi_request_settlements s ON s.id=n.settlement_id").
			Joins("JOIN ztapi_request_attempts a ON a.settlement_id=s.id").
			Where("n.state=? AND n.settlement_id>? AND s.status=? AND a.channel_id=? AND a.attempt=1 AND a.created_at BETWEEN ? AND ?", model.NanoUnknown, after, model.ZTAPISettlementReleased, model.NanoChannel, now.Add(-48*time.Hour), now.Add(-90*time.Second)).
			Order("n.settlement_id").Limit(100).Scan(&rows).Error
		if err != nil {
			return err
		}
		for _, row := range rows {
			a := row.ZTAPIRequestAttempt
			after = a.SettlementID
			list := load(a)[a.UpstreamRequestID]
			if len(list) != 1 || !verifiedNanoBill(list[0], a, now) {
				continue
			}
			b := list[0]
			if err := model.RecordNanoLoss(row.OperationID, b.RequestID, b.ModelName, a.CredentialVersion, b.ID, b.Quota, b.CreatedAt); err != nil {
				return err
			}
		}
		if len(rows) < 100 {
			return nil
		}
	}
}
