package model

import (
	"errors"
	"math"
	"math/bits"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrXcloudSampleRouteUnavailable = errors.New("sample-priced route temporarily unavailable")
var errXcloudSampleEvidence = errors.New("invalid or ambiguous Xcloud debit evidence")

const sampleWatchFreshness = 10 * time.Minute
const sampleWatchPendingLimit = 32

func sampleRouteChannel(model string) int {
	switch model {
	case "gpt-6.1-terra", "gpt-6.2-astra", "gpt-6.2-sol":
		return 7
	case "claude-haiku-5-5", "claude-sonnet-5-5", "claude-fable-5-2":
		return 4
	}
	return 0
}

// A fresh credential-bound collector heartbeat is not evidence of payment.
// Only an individual supplier receipt can resolve a dispatched request.
type xcloudSampleRoute struct {
	SourceModel        string `gorm:"type:varchar(64);primaryKey"`
	ChannelID          int    `gorm:"primaryKey;autoIncrement:false"`
	ObservedAt         int64  `gorm:"not null"`
	CredentialSHA256   string `gorm:"type:char(64);not null"`
	PausedSettlementID uint   `gorm:"not null"`
	PausedAt           int64  `gorm:"not null"`
}

func (xcloudSampleRoute) TableName() string { return "ztapi_xcloud_sample_routes" }

type xcloudSampleRequest struct {
	CredentialSHA256 string    `gorm:"type:char(64);not null;index:idx_xc_wire,priority:1"`
	WireID           string    `gorm:"type:varchar(128);not null;index:idx_xc_wire,priority:2;index:idx_xc_wire_id"`
	SettlementID     uint      `gorm:"primaryKey;autoIncrement:false"`
	SourceModel      string    `gorm:"type:varchar(64);not null;index:idx_xc_sample_pending,priority:1"`
	ChannelID        int       `gorm:"not null;index:idx_xc_sample_pending,priority:2"`
	Status           string    `gorm:"type:varchar(16);not null;index:idx_xc_sample_pending,priority:3"`
	CreatedAt        time.Time `gorm:"not null;index:idx_xc_sample_pending,priority:4"`
	BillCount        int64     `gorm:"not null"`
	CashMicroU       int64     `gorm:"not null"`
	NetQuota         int64     `gorm:"not null"`
	BookedNetQuota   int64     `gorm:"not null"`
}

func (xcloudSampleRequest) TableName() string { return "ztapi_xcloud_sample_requests" }

// Only the trusted supplier statement collector supplies these fields. The
// append-only bill id is independent of the upstream attempt's request id.
type XcloudSampleDebit struct {
	CredentialSHA256  string `gorm:"type:char(64);not null"`
	BillID            string `gorm:"type:varchar(128);primaryKey"`
	UpstreamRequestID string `gorm:"type:varchar(200);not null"`
	SourceModel       string `gorm:"type:varchar(64);not null"`
	Group             string `gorm:"column:supplier_group;type:varchar(32);not null"`
	EvidenceSHA256    string `gorm:"type:char(64);not null"`
	CashMicroU        int64  `gorm:"not null"`
}
type xcloudSampleBill struct {
	XcloudSampleDebit `gorm:"embedded"`
	SettlementID      uint `gorm:"not null;index"`
}

func (xcloudSampleBill) TableName() string { return "ztapi_xcloud_sample_bills" }
func MigrateZTAPIXcloudSampleMargin(db *gorm.DB) error {
	return db.AutoMigrate(&xcloudSampleRoute{}, &xcloudSampleRequest{}, &xcloudSampleBill{}, &xcloudSampleWireClaim{}, &xcloudSampleNoChargeReview{})
}

func xcloudSampleFloor(q, c int64) bool {
	if q < 0 || c < 0 {
		return false
	}
	// q in station quota (2 micro-U face); c in actual supplier cash micro-U.
	// At 7 CNY/U, 6.8 cash FX, 5% acquiring fee, bonus and referral,
	// the inclusive 10% stress floor is 11*q >= 7*c. Never round a ratio.
	ah, al := bits.Mul64(uint64(q), 11)
	bh, bl := bits.Mul64(uint64(c), 7)
	return ah > bh || ah == bh && al >= bl
}

func lockSampleRoute(tx *gorm.DB, src string, ch int) (xcloudSampleRoute, error) {
	var r xcloudSampleRoute
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("source_model = ? AND channel_id = ?", src, ch).Take(&r).Error
	return r, err
}

func sampleRouteHeartbeatReady(r xcloudSampleRoute, now time.Time) bool {
	return r.PausedSettlementID == 0 && ztapiSupplierSHA256Pattern.MatchString(r.CredentialSHA256) &&
		r.ObservedAt >= now.Add(-sampleWatchFreshness).Unix() && r.ObservedAt <= now.Unix()
}

func sampleRoutePendingReady(oldest []time.Time, now time.Time) bool {
	return len(oldest) < sampleWatchPendingLimit && (len(oldest) == 0 || !oldest[0].Before(now.Add(-sampleWatchFreshness)))
}

func XcloudSampleRouteReady(db *gorm.DB, sourceModel string, channelID int) error {
	if db == nil || channelID == 0 || sampleRouteChannel(sourceModel) != channelID {
		return ErrXcloudSampleRouteUnavailable
	}
	r, err := lockSampleRoute(db, sourceModel, channelID)
	now := time.Now().UTC()
	if err != nil || !sampleRouteHeartbeatReady(r, now) {
		return ErrXcloudSampleRouteUnavailable
	}
	var oldest []time.Time
	// Use a current read after the route lock, not an older InnoDB snapshot.
	err = db.Model(&xcloudSampleRequest{}).Clauses(clause.Locking{Strength: "UPDATE"}).Where("source_model = ? AND channel_id = ? AND status = ?", sourceModel, channelID, "pending").Order("created_at").Limit(sampleWatchPendingLimit).Pluck("created_at", &oldest).Error
	if err != nil || !sampleRoutePendingReady(oldest, now) {
		return ErrXcloudSampleRouteUnavailable
	}
	return nil
}

// The market uses a consistent, read-only view. Dispatch must still acquire
// the route and pending-row locks and verify the actual credential binding.
func xcloudSampleRouteReadyReadOnly(db *gorm.DB, sourceModel string, channelID int, now time.Time) (bool, error) {
	var route xcloudSampleRoute
	err := db.Where("source_model = ? AND channel_id = ?", sourceModel, channelID).Take(&route).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil || !sampleRouteHeartbeatReady(route, now) {
		return false, err
	}
	var oldest []time.Time
	err = db.Model(&xcloudSampleRequest{}).Where("source_model = ? AND channel_id = ? AND status = ?", sourceModel, channelID, "pending").
		Order("created_at").Limit(sampleWatchPendingLimit).Pluck("created_at", &oldest).Error
	return err == nil && sampleRoutePendingReady(oldest, now), err
}

func sampleSourceForPublicModel(public string) string {
	switch public {
	case "zt-claude-haiku-5.5":
		return "claude-haiku-5-5"
	case "zt-claude-sonnet-5.5":
		return "claude-sonnet-5-5"
	}
	return strings.TrimPrefix(public, "zt-")
}

func XcloudSampleRouteMatches(name string, channelID int) bool {
	return channelID != 0 && sampleRouteChannel(sampleSourceForPublicModel(name)) == channelID
}

func sampleSnapshotMatches(snapshot, source string, channel int) bool {
	var snap struct {
		SourceModel       string
		AllowedChannelIDs []int
	}
	return common.UnmarshalJsonStr(snapshot, &snap) == nil && snap.SourceModel == source && len(snap.AllowedChannelIDs) == 1 && snap.AllowedChannelIDs[0] == channel
}

func trackSampleDispatch(tx *gorm.DB, row *ZTAPIRequestSettlement, ch, prior int, credential string) error {
	if ch != 4 && ch != 7 {
		return nil
	}
	src := sampleSourceForPublicModel(row.PublicModel)
	if sampleRouteChannel(src) != ch {
		return nil
	}
	if !sampleSnapshotMatches(row.PriceSnapshotJSON, src, ch) || prior != 0 {
		return ErrXcloudSampleRouteUnavailable
	}
	if err := XcloudSampleRouteReady(tx, src, ch); err != nil {
		return err
	}
	r, err := lockSampleRoute(tx, src, ch)
	if err != nil || r.CredentialSHA256 != credential {
		return ErrXcloudSampleRouteUnavailable
	}
	return tx.Create(&xcloudSampleRequest{SettlementID: row.ID, SourceModel: src, ChannelID: ch, CredentialSHA256: credential, Status: "pending"}).Error
}

// The supplier's own request ID is not necessarily the next provider's trace
// ID: keep it separate from the settlement and health event identifier.
func RecordXcloudSampleWireID(db *gorm.DB, settlement uint, ch int, cred, id string) error {
	if db == nil || settlement == 0 || !ztapiSupplierSHA256Pattern.MatchString(cred) || !ztapiSupplierCodePattern.MatchString(id) {
		return errXcloudSampleEvidence
	}
	var existing xcloudSampleRequest
	if e := db.Take(&existing, settlement).Error; e != nil {
		return e
	}
	if ch == 0 || existing.ChannelID != ch || sampleRouteChannel(existing.SourceModel) != ch || existing.CredentialSHA256 != cred {
		return errXcloudSampleEvidence
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if _, err := lockSampleRoute(tx, existing.SourceModel, ch); err != nil {
			return err
		}
		var sample xcloudSampleRequest
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&sample, settlement).Error; err != nil {
			return err
		}
		if sample.ChannelID != ch || sample.SourceModel != existing.SourceModel || sample.CredentialSHA256 != cred {
			return errXcloudSampleEvidence
		}
		if err := claimXcloudSampleWire(tx, sample, id); err != nil {
			return err
		}
		if sample.WireID == id {
			return nil
		}
		return tx.Model(&sample).Update("wire_id", id).Error
	})
}

func findXcloudSample(db *gorm.DB, src string, ch int, cred, id string) (*xcloudSampleRequest, error) {
	if db == nil || ch == 0 || sampleRouteChannel(src) != ch || !ztapiSupplierSHA256Pattern.MatchString(cred) || !ztapiSupplierCodePattern.MatchString(id) {
		return nil, errXcloudSampleEvidence
	}
	var rows []xcloudSampleRequest
	if err := db.Where("credential_sha256 = ? AND wire_id = ?", cred, id).Limit(2).Find(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, nil
	}
	if len(rows) != 1 || rows[0].WireID != id || rows[0].ChannelID != ch || rows[0].SourceModel != src {
		return nil, errXcloudSampleEvidence
	}
	return &rows[0], nil
}

func XcloudSampleMatch(db *gorm.DB, src string, ch int, cred, id string) (bool, error) {
	w, e := findXcloudSample(db, src, ch, cred, id)
	return w != nil, e
}

func XcloudSampleIsReviewedNoCharge(db *gorm.DB, src string, ch int, cred, id string) (bool, error) {
	w, err := findXcloudSample(db, src, ch, cred, id)
	if err != nil || w == nil {
		return false, err
	}
	if w.BillCount != 0 || w.CashMicroU != 0 || w.NetQuota != 0 || w.BookedNetQuota != 0 {
		return false, nil
	}
	if w.Status == "no_charge" {
		return true, nil
	}
	if w.Status != "pending" {
		return false, nil
	}
	// When Xcloud's authenticated statement explicitly records a zero-charge
	// error row (type=5, quota=0) and ZTAPI already released the customer hold
	// with zero charge (e.g., upstream HTTP 400/429/5xx), transition to no_charge
	// atomically; any late positive bill still trips below_floor via RecordXcloudSampleDebit.
	resolved := false
	err = db.Transaction(func(tx *gorm.DB) error {
		r, lockErr := lockSampleRoute(tx, src, ch)
		if lockErr != nil {
			return lockErr
		}
		if r.CredentialSHA256 != cred {
			return errXcloudSampleEvidence
		}
		var current xcloudSampleRequest
		if lockErr = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&current, w.SettlementID).Error; lockErr != nil {
			return lockErr
		}
		if current.ChannelID != ch || current.SourceModel != src || current.CredentialSHA256 != cred || current.WireID != id ||
			current.BillCount != 0 || current.CashMicroU != 0 || current.NetQuota != 0 || current.BookedNetQuota != 0 {
			return nil
		}
		if current.Status == "no_charge" {
			resolved = true
			return nil
		}
		if current.Status != "pending" {
			return nil
		}
		var s ZTAPIRequestSettlement
		if lockErr = tx.Select("id", "public_model", "charged_quota", "refunded_quota", "dispatched", "status").Take(&s, current.SettlementID).Error; lockErr != nil {
			return lockErr
		}
		if sampleSourceForPublicModel(s.PublicModel) != src || s.Status != ZTAPISettlementReleased || !s.Dispatched || s.ChargedQuota != 0 || s.RefundedQuota != 0 {
			return nil
		}
		if lockErr = tx.Model(&current).Update("status", "no_charge").Error; lockErr != nil {
			return lockErr
		}
		resolved = true
		return nil
	})
	return resolved, err
}

// Re-evaluate only monitoring tables, never a customer's ledger or the shared channel.
func evaluateSampleRequest(tx *gorm.DB, r *xcloudSampleRoute, w *xcloudSampleRequest) error {
	var s ZTAPIRequestSettlement
	if err := tx.Select("id", "public_model", "charged_quota", "refunded_quota", "reserved_quota", "operation_id", "request_id", "user_id", "dispatched", "status", "final_attempt").Take(&s, w.SettlementID).Error; err != nil {
		return err
	}
	if sampleSourceForPublicModel(s.PublicModel) != w.SourceModel || s.ChargedQuota < 0 || s.RefundedQuota < 0 || s.RefundedQuota > s.ChargedQuota {
		return errXcloudSampleEvidence
	}
	w.BookedNetQuota = s.ChargedQuota - s.RefundedQuota
	w.NetQuota = w.BookedNetQuota
	if s.Status == ZTAPISettlementSettled && s.ChargedQuota > s.ReservedQuota {
		// Only the uncovered portion of this request's final debit can be debt.
		// Other requests or later top-ups must not change this receipt's history.
		var l BalanceLedger
		err := tx.Where("idempotency_key = ? AND request_id = ? AND user_id = ? AND source_type = ?", "ztapi:"+s.OperationID+":settle", s.RequestID, s.UserID, BalanceLedgerSourceUsageSettlement).Take(&l).Error
		if err != nil {
			return err
		}
		need := s.ChargedQuota - s.ReservedQuota
		if l.Delta != -need {
			return errXcloudSampleEvidence
		}
		unpaid := need - min(need, max(int64(0), l.BalanceBefore))
		w.NetQuota = max(int64(0), w.BookedNetQuota-unpaid)
	}
	switch {
	case !s.Dispatched && s.Status == ZTAPISettlementReleased && w.BillCount == 0:
		w.Status = "unsent"
	case s.Status != ZTAPISettlementSettled && s.Status != ZTAPISettlementReleased || w.BillCount == 0:
		w.Status = "pending"
	case !xcloudSampleFloor(w.NetQuota, w.CashMicroU):
		w.Status = "below_floor"
		if r.PausedSettlementID == 0 {
			r.PausedSettlementID = w.SettlementID
			r.PausedAt = time.Now().Unix()
			if err := tx.Save(r).Error; err != nil {
				return err
			}
		}
	case w.NetQuota == 0:
		w.Status = "no_charge"
	default:
		w.Status = "pass"
	}
	return tx.Save(w).Error
}

func RecordXcloudSampleDebit(db *gorm.DB, f XcloudSampleDebit) error {
	ch := sampleRouteChannel(f.SourceModel)
	group, _ := ZTAPIXcloudChannelGroup20261128(ch)
	if db == nil || ch == 0 || f.Group != group || f.CashMicroU < 0 || !ztapiSupplierCodePattern.MatchString(f.BillID) ||
		!ztapiSupplierCodePattern.MatchString(f.UpstreamRequestID) || !ztapiSupplierSHA256Pattern.MatchString(f.EvidenceSHA256) {
		return errXcloudSampleEvidence
	}
	return db.Transaction(func(tx *gorm.DB) error {
		r, err := lockSampleRoute(tx, f.SourceModel, ch)
		if err != nil {
			return err
		}
		w, err := findXcloudSample(tx, f.SourceModel, ch, f.CredentialSHA256, f.UpstreamRequestID)
		if err != nil {
			return err
		}
		if w == nil {
			return errXcloudSampleEvidence
		}
		var saved xcloudSampleBill
		err = tx.Where("bill_id = ?", f.BillID).Take(&saved).Error
		if err == nil {
			if saved.XcloudSampleDebit != f || saved.SettlementID != w.SettlementID {
				return errXcloudSampleEvidence
			}
		} else {
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			if w.CashMicroU > math.MaxInt64-f.CashMicroU || w.BillCount == math.MaxInt64 {
				return errXcloudSampleEvidence
			}
			if err = tx.Create(&xcloudSampleBill{XcloudSampleDebit: f, SettlementID: w.SettlementID}).Error; err != nil {
				return err
			}
			w.CashMicroU += f.CashMicroU
			w.BillCount++
		}
		return evaluateSampleRequest(tx, &r, w)
	})
}

// Recheck late postings and refunds on a successful authenticated read.
// Unseen bills stay pending regardless of how often the poller checks in.
func ObserveXcloudSamplePoll(db *gorm.DB, src string, ch int, credential string, observed time.Time) error {
	end := observed.Unix()
	if db == nil || ch == 0 || sampleRouteChannel(src) != ch || !ztapiSupplierSHA256Pattern.MatchString(credential) || end <= 0 || observed.After(time.Now()) {
		return errXcloudSampleEvidence
	}
	return db.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&xcloudSampleRoute{SourceModel: src, ChannelID: ch, CredentialSHA256: credential}).Error; err != nil {
			return err
		}
		r, err := lockSampleRoute(tx, src, ch)
		if err != nil {
			return err
		}
		if end < r.ObservedAt || r.CredentialSHA256 != credential {
			return errXcloudSampleEvidence
		}
		var cursor uint
		for {
			var rows []xcloudSampleRequest
			err = tx.Table("ztapi_xcloud_sample_requests AS w").Select("w.*").
				Joins("JOIN ztapi_request_settlements AS s ON s.id = w.settlement_id").
				Where("w.source_model = ? AND w.channel_id = ? AND w.settlement_id > ?", src, ch, cursor).
				Where("s.status IN ? AND ((w.status = ? AND (w.bill_count > 0 OR (s.dispatched = ? AND s.status = ?))) OR (w.bill_count > 0 AND w.booked_net_quota <> s.charged_quota - s.refunded_quota))", []string{ZTAPISettlementReleased, ZTAPISettlementSettled}, "pending", false, ZTAPISettlementReleased).
				Order("w.settlement_id").Limit(128).Find(&rows).Error
			if err != nil {
				return err
			}
			for i := range rows {
				if err = evaluateSampleRequest(tx, &r, &rows[i]); err != nil {
					return err
				}
				cursor = rows[i].SettlementID
			}
			if len(rows) < 128 {
				break
			}
		}
		return tx.Model(&r).Update("observed_at", end).Error
	})
}
