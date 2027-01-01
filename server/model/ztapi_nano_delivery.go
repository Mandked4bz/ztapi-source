package model

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"github.com/QuantumNous/new-api/pkg/qximage"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"time"
)

const (
	NanoSaleQuota = 40000
	NanoChannel   = 16
	NanoUnknown   = "upstream_delivery_failed_unconfirmed"
	NanoLoss      = "upstream_billed_undelivered"
	nanoWriting   = `["image_delivery_incomplete"]`
)

// A gate has to be provisioned independently; neither a successful late bill
// nor a process restart may implicitly reopen the SKU.
type NanoGate struct {
	Public  string `gorm:"type:varchar(64);primaryKey;not null"`
	Paused  bool   `gorm:"not null"`
	Samples string `gorm:"type:varchar(20);not null"`
}
type NanoReceipt struct {
	SettlementID  uint       `gorm:"type:bigint unsigned;primaryKey;autoIncrement:false;not null"`
	Digest        string     `gorm:"type:varchar(64);uniqueIndex;not null"`
	Public        string     `gorm:"type:varchar(64);not null"`
	State         string     `gorm:"type:varchar(48);index;not null"`
	SupplierQuota int64      `gorm:"type:bigint;not null"`
	BillID        *int64     `gorm:"type:bigint;uniqueIndex"`
	CreatedAt     time.Time  `gorm:"precision:3;not null;index"`
	BilledAt      *time.Time `gorm:"precision:3"`
}

func NanoSKU(p string) bool {
	return p == "zt-nano-banana-pro" || p == "zt-nano-banana-2" || p == "zt-nano-banana-3"
}
func NanoAvailable(db *gorm.DB, p string) bool {
	var g NanoGate
	return NanoSKU(p) && db != nil && db.Where("public = ?", p).Take(&g).Error == nil && !g.Paused && g.Public == p
}

func nanoSample(tx *gorm.DB, p string, failed bool) error {
	var g NanoGate
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("public = ?", p).Take(&g).Error; err != nil {
		return err
	}
	if failed {
		g.Samples += "1"
	} else {
		g.Samples += "0"
	}
	if len(g.Samples) > 20 {
		g.Samples = g.Samples[len(g.Samples)-20:]
	}
	faults := 0
	for _, bit := range g.Samples {
		switch bit {
		case '1':
			faults++
		case '0':
		default:
			return ErrZTAPISettlementConflict
		}
	}
	g.Paused = g.Paused || qximage.Pause(len(g.Samples), faults)
	return tx.Save(&g).Error
}

func nanoSnapshotExpectedQuotas(rawSnapshot string) (saleQuota int64, supplierQuota int64, pSourceModel string, ok bool) {
	var p struct {
		SourceModel, PricePolicy, PublicName string
		AllowedChannelIDs                    []int
		SaleUSD                              map[string]string
	}
	if json.Unmarshal([]byte(rawSnapshot), &p) != nil || p.PricePolicy != NanoPolicy || p.PublicName == "" || p.PublicName != "zt-"+p.SourceModel || len(p.AllowedChannelIDs) != 1 || p.AllowedChannelIDs[0] != NanoChannel || !NanoSKU(p.PublicName) {
		return 0, 0, "", false
	}
	supplierQuota = NanoDefaultSupplierQuota
	if rawSupp := p.SaleUSD["selected_supplier_quota"]; rawSupp != "" {
		parsed, err := json.Number(rawSupp).Int64()
		if err != nil || parsed <= 0 {
			return 0, 0, "", false
		}
		supplierQuota = parsed
	}
	rawSale := p.SaleUSD["selected_sale_usd"]
	if rawSale == "" {
		rawSale = p.SaleUSD["image_count"]
	}
	if specs, hasSpecs := NanoSpecsFromSaleMap(p.SaleUSD); hasSpecs {
		selectedSize := p.SaleUSD["selected_size"]
		matched := false
		for _, s := range specs {
			if (selectedSize == "" || s.Size == selectedSize) && s.SaleUSD == rawSale && s.SupplierQuota == supplierQuota {
				saleQuota = s.SaleQuota
				matched = true
				break
			}
		}
		if !matched {
			return 0, 0, "", false
		}
		return saleQuota, supplierQuota, p.SourceModel, true
	}
	q, _, tariffOK := NanoSaleTariffWithCost(rawSale, supplierQuota)
	if !tariffOK {
		return 0, 0, "", false
	}
	return q, supplierQuota, p.SourceModel, true
}

func nanoBind(tx *gorm.DB, r *ZTAPIRequestSettlement, id string) error {
	quota, _, srcModel, ok := nanoSnapshotExpectedQuotas(r.PriceSnapshotJSON)
	if !ok || r.PublicModel != "zt-"+srcModel || r.ReservedQuota != quota || r.InitialReservedQuota != quota || !r.Dispatched || id == "" {
		return ErrZTAPISettlementConflict
	}
	var attempts []ZTAPIRequestAttempt
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("settlement_id = ?", r.ID).Find(&attempts).Error; err != nil {
		return err
	}
	if len(attempts) != 1 || attempts[0].Attempt != 1 || attempts[0].ChannelID != NanoChannel || attempts[0].HTTPStatus != 200 || attempts[0].SafetyOutcome || attempts[0].UpstreamRequestID != id {
		return ErrZTAPISettlementConflict
	}
	var n int64
	if err := tx.Model(&ZTAPIRequestAttempt{}).Where("upstream_request_id = ?", id).Count(&n).Error; err != nil {
		return err
	}
	if n != 1 {
		return ErrZTAPISettlementConflict
	}
	return nil
}

// Stage the ambiguous state BEFORE the first byte. A crash must not turn
// a potentially visible image into a zero-charge or replayable request.
func StageNano(op, id string, failed bool) (*ZTAPIRequestSettlement, error) {
	line := ZTAPIPendingSettlementLineage{FinalAttempt: 1, ChannelID: NanoChannel, UpstreamRequestID: id}
	receipt := NanoReceipt{Digest: fmt.Sprintf("%x", sha256.Sum256([]byte(id))), State: "writing"}
	if failed {
		receipt.State = NanoUnknown
	}
	pre := func(tx *gorm.DB, r *ZTAPIRequestSettlement) error {
		if err := nanoBind(tx, r, id); err != nil {
			return err
		}
		if r.Status == ZTAPISettlementReleased && failed {
			return nil
		}
		if r.Status != ZTAPISettlementReserved {
			return ErrZTAPISettlementConflict
		}
		receipt.SettlementID, receipt.Public = r.ID, r.PublicModel
		return tx.Create(&receipt).Error
	}
	if !failed {
		return pendZTAPIRequestSettlementWithLineageAndHook(op, `{"image_count":1}`, nanoWriting, line, pre, nil)
	}
	hook := func(tx *gorm.DB, r *ZTAPIRequestSettlement) error {
		if receipt.SettlementID == 0 {
			var prev NanoReceipt
			if err := tx.First(&prev, r.ID).Error; err != nil {
				return err
			}
			if prev.Digest != receipt.Digest || prev.Public != r.PublicModel || (prev.State != NanoUnknown && prev.State != NanoLoss) {
				return ErrZTAPISettlementConflict
			}
			return nil
		}
		return nanoSample(tx, r.PublicModel, true)
	}
	return releaseMediaReservation(op, `{"image_count":0,"delivery_failed":true}`, "[]", line, "", pre, hook, "verified pre-write image failure; supplier cost unconfirmed")
}

func FinishNano(r *ZTAPIRequestSettlement, id string) error {
	if r == nil || r.ReservedQuota <= 0 {
		return ErrZTAPISettlementInvalid
	}
	quota := r.ReservedQuota
	ev := ZTAPISettlementEvidence{FinalAttempt: 1, ConsumeLog: Log{Type: LogTypeConsume, CreatedAt: r.CreatedAt.Unix(), UserId: r.UserID, TokenId: r.TokenID, ChannelId: NanoChannel, ModelName: r.PublicModel, Quota: int(quota), RequestId: r.RequestID, UpstreamRequestId: id}}
	already := false
	opts := ztapiSettlementFinalizeOptions{directEvidence: true, allowedPendingMissing: nanoWriting,
		precondition: func(tx *gorm.DB, row *ZTAPIRequestSettlement) error {
			if row.ID != r.ID || row.ReservedQuota != quota {
				return ErrZTAPISettlementConflict
			}
			if err := nanoBind(tx, row, id); err != nil {
				return err
			}
			var entry NanoReceipt
			if err := tx.First(&entry, row.ID).Error; err != nil {
				return err
			}
			already = row.Status == ZTAPISettlementSettled && entry.State == "delivered"
			if entry.Digest != fmt.Sprintf("%x", sha256.Sum256([]byte(id))) || (!already && (entry.State != "writing" || row.Status != ZTAPISettlementPending)) {
				return ErrZTAPISettlementConflict
			}
			return nil
		},
		hook: func(tx *gorm.DB, row *ZTAPIRequestSettlement) error {
			if already {
				return nil
			}
			res := tx.Model(&NanoReceipt{}).Where("settlement_id = ? AND state = ?", row.ID, "writing").Update("state", "delivered")
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected != 1 {
				return ErrZTAPISettlementConflict
			}
			return nanoSample(tx, row.PublicModel, false)
		}}
	_, err := finalizeZTAPIRequestSettlementWithOptions(r.OperationID, quota, `{"image_count":1}`, fmt.Sprintf(`[{"dimension":"image_count","units":"1","unit_quota":"%d","charged_quota":%d}]`, quota, quota), &ev, false, opts)
	return err
}

// A late bill changes only supplier attribution. No wallet mutation here.
func RecordNanoLoss(op, id, source, version string, bill, quota, at int64) error {
	if bill <= 0 || quota <= 0 || at > time.Now().Unix()+3 || version == "" {
		return ErrZTAPISettlementConflict
	}
	return ztapiSettlementTransaction(func(tx *gorm.DB) error {
		row, err := ztapiSettlementLock(tx, op)
		if err != nil {
			return err
		}
		if row.PublicModel != "zt-"+source || row.Status != ZTAPISettlementReleased || row.ChargedQuota != 0 {
			return ErrZTAPISettlementConflict
		}
		_, expectedSupplierQuota, _, snapOK := nanoSnapshotExpectedQuotas(row.PriceSnapshotJSON)
		if !snapOK || quota != expectedSupplierQuota {
			return ErrZTAPISettlementConflict
		}
		if err = nanoBind(tx, row, id); err != nil {
			return err
		}
		var a ZTAPIRequestAttempt
		if err = tx.Where("settlement_id = ?", row.ID).Take(&a).Error; err != nil {
			return err
		}
		if a.CredentialVersion != version || at < a.CreatedAt.Unix()-3 {
			return ErrZTAPISettlementConflict
		}
		var rc NanoReceipt
		if err = tx.First(&rc, row.ID).Error; err != nil {
			return err
		}
		if rc.Public != row.PublicModel || rc.Digest != fmt.Sprintf("%x", sha256.Sum256([]byte(id))) {
			return ErrZTAPISettlementConflict
		}
		if rc.State == NanoLoss && rc.BillID != nil && *rc.BillID == bill && rc.SupplierQuota == quota {
			return nil
		}
		if rc.State != NanoUnknown || rc.SupplierQuota != 0 || rc.BillID != nil {
			return ErrZTAPISettlementConflict
		}
		now := time.Now().UTC()
		res := tx.Model(&NanoReceipt{}).Where("settlement_id = ? AND digest = ? AND state = ? AND bill_id IS NULL AND supplier_quota = 0", row.ID, rc.Digest, NanoUnknown).Updates(map[string]any{"state": NanoLoss, "bill_id": bill, "supplier_quota": quota, "billed_at": now})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrZTAPISettlementConflict
		}
		return nil
	})
}
