package model

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The wire claim serializes automatic capture and manual attachment, including
// across routes.
type xcloudSampleWireClaim struct {
	SettlementID uint   `gorm:"primaryKey;autoIncrement:false"`
	WireKey      string `gorm:"type:char(64);not null;uniqueIndex"`
}

func (xcloudSampleWireClaim) TableName() string { return "ztapi_xcloud_sample_wire_claims" }

// This audit record remains intact if the collector later finds a real debit.
type xcloudSampleNoChargeReview struct {
	SettlementID   uint      `gorm:"primaryKey;autoIncrement:false"`
	EvidenceSHA256 string    `gorm:"type:char(64);not null;uniqueIndex"`
	ResolutionID   uint      `gorm:"not null"`
	OperatorID     int       `gorm:"not null"`
	CreatedAt      time.Time `gorm:"not null"`
}

func (xcloudSampleNoChargeReview) TableName() string { return "ztapi_xcloud_sample_no_charge_reviews" }

// Caller holds the route and sample locks. Legacy monitor rows still take
// precedence even though they predate the unique wire claim.
func claimXcloudSampleWire(tx *gorm.DB, sample xcloudSampleRequest, wireID string) error {
	claim := xcloudSampleWireClaim{SettlementID: sample.SettlementID, WireKey: ztapiSupplierRefundHash(strings.ToLower(wireID))}
	if sample.WireID != "" && sample.WireID != wireID {
		return ErrZTAPISettlementConflict
	}
	query := tx.Model(&xcloudSampleRequest{}).Where("settlement_id <> ? AND wire_id = ?", sample.SettlementID, wireID)
	if exists, err := xcloudSampleExists(query); err != nil {
		return err
	} else if exists {
		return ErrZTAPISettlementConflict
	}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&claim).Error; err != nil {
		return err
	}
	var saved xcloudSampleWireClaim
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&saved, sample.SettlementID).Error; err != nil {
		return xcloudNoChargeRequired(err)
	}
	if saved.WireKey != claim.WireKey {
		return ErrZTAPISettlementConflict
	}
	return nil
}

func xcloudNoChargeRequired(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrZTAPISettlementConflict
	}
	return err
}

func xcloudSampleExists(query *gorm.DB) (bool, error) {
	var found int
	result := query.Select("1").Limit(1).Scan(&found)
	return result.RowsAffected != 0, result.Error
}

// The caller already holds settlement, wallet, token, route and sample
// locks and has checked the complete indexed debit exposure.
func recordZTAPIManualZeroSampleTx(tx *gorm.DB, row ZTAPIRequestSettlement, sample xcloudSampleRequest, resolution ZTAPIPendingResolution, digest string) error {
	if !row.Dispatched || row.ChargedQuota != 0 || row.RefundedQuota != 0 || row.TokenChargedQuota != 0 ||
		sample.Status != "pending" || sample.BookedNetQuota != 0 || sample.NetQuota != 0 ||
		sample.SourceModel != sampleSourceForPublicModel(row.PublicModel) ||
		!sampleSnapshotMatches(row.PriceSnapshotJSON, sample.SourceModel, sample.ChannelID) {
		return ErrZTAPISettlementConflict
	}
	reused, err := xcloudSampleExists(tx.Model(&xcloudSampleBill{}).Where("evidence_sha256 = ? AND settlement_id <> ?", digest, row.ID))
	if err != nil {
		return err
	}
	if reused {
		return ErrZTAPISettlementConflict
	}
	if err := validateXcloudNoChargeRelease(tx, row, sample, resolution, sample.WireID, digest); err != nil {
		return err
	}
	if err := claimXcloudSampleWire(tx, sample, sample.WireID); err != nil {
		return err
	}
	review := xcloudSampleNoChargeReview{SettlementID: row.ID, EvidenceSHA256: digest,
		ResolutionID: resolution.ID, OperatorID: resolution.OperatorID}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&review).Error; err != nil {
		return err
	}
	var saved xcloudSampleNoChargeReview
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&saved, row.ID).Error; err != nil {
		return xcloudNoChargeRequired(err)
	}
	if saved.EvidenceSHA256 != digest || saved.ResolutionID != resolution.ID || saved.OperatorID != resolution.OperatorID {
		return ErrZTAPISettlementConflict
	}
	return tx.Model(&sample).Update("status", "no_charge").Error
}

// ReconcileZTAPIXcloudSampleNoCharge only records the supplier observation. It
// cannot release a hold or change the existing proof, attempt, wallet or route.
func ReconcileZTAPIXcloudSampleNoCharge(id uint, operatorID int, wireID, evidenceSHA256 string) (uint, error) {
	if id == 0 || operatorID <= 0 || !ztapiSupplierCodePattern.MatchString(wireID) || !ztapiSupplierSHA256Pattern.MatchString(evidenceSHA256) {
		return 0, ErrZTAPISettlementInvalid
	}
	var resolutionID uint
	err := ztapiSettlementTransaction(func(tx *gorm.DB) error {
		// Dispatch locks settlement -> route -> sample. The collector starts at
		// route, and reads the settlement without taking its lock.
		var row ZTAPIRequestSettlement
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&row, id).Error; err != nil {
			return err
		}
		if row.Status != ZTAPISettlementReleased || !row.Dispatched || row.ChargedQuota != 0 || row.TokenChargedQuota != 0 || row.RefundedQuota != 0 {
			return ErrZTAPISettlementConflict
		}
		source := sampleSourceForPublicModel(row.PublicModel)
		channel := sampleRouteChannel(source)
		if channel == 0 || !sampleSnapshotMatches(row.PriceSnapshotJSON, source, channel) {
			return ErrZTAPISettlementConflict
		}
		route, err := lockSampleRoute(tx, source, channel)
		if err != nil {
			return xcloudNoChargeRequired(err)
		}
		var sample xcloudSampleRequest
		if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&sample, id).Error; err != nil {
			return xcloudNoChargeRequired(err)
		}
		if sample.SourceModel != source || sample.ChannelID != channel || !ztapiSupplierSHA256Pattern.MatchString(sample.CredentialSHA256) || sample.CredentialSHA256 != route.CredentialSHA256 ||
			(sample.Status != "pending" && sample.Status != "no_charge") || sample.CashMicroU != 0 || sample.NetQuota != 0 || sample.BookedNetQuota != 0 {
			return ErrZTAPISettlementConflict
		}
		var operator User
		if err = tx.Take(&operator, operatorID).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if operator.Status != common.UserStatusEnabled || !common.HasAdminPermission(operator.Role, common.PermissionFinanceWrite) {
			return ErrZTAPISupplierRefundUnauthorized
		}
		var resolution ZTAPIPendingResolution
		if err = tx.Where("settlement_id = ?", id).Take(&resolution).Error; err != nil {
			return xcloudNoChargeRequired(err)
		}
		if err = validateXcloudNoChargeRelease(tx, row, sample, resolution, wireID, evidenceSHA256); err != nil {
			return err
		}
		group, _ := ZTAPIXcloudChannelGroup20261128(channel)
		var bills []xcloudSampleBill
		if err = tx.Where("settlement_id = ? OR (credential_sha256 = ? AND upstream_request_id = ?) OR (evidence_sha256 = ? AND settlement_id <> ?)",
			id, sample.CredentialSHA256, wireID, evidenceSHA256, id).Find(&bills).Error; err != nil {
			return err
		}
		if int64(len(bills)) != sample.BillCount {
			return ErrZTAPISettlementConflict
		}
		for _, bill := range bills {
			if bill.SettlementID != id || bill.CredentialSHA256 != sample.CredentialSHA256 || bill.SourceModel != source || bill.Group != group || bill.UpstreamRequestID != wireID || bill.CashMicroU != 0 {
				return ErrZTAPISettlementConflict
			}
		}
		if err = claimXcloudSampleWire(tx, sample, wireID); err != nil {
			return err
		}
		var saved xcloudSampleNoChargeReview
		err = tx.Where("settlement_id = ?", id).Take(&saved).Error
		if err == nil {
			if saved.EvidenceSHA256 != evidenceSHA256 || saved.ResolutionID != resolution.ID || sample.Status != "no_charge" || sample.WireID != wireID {
				return ErrZTAPISettlementConflict
			}
			resolutionID = saved.ResolutionID
			return nil
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		review := xcloudSampleNoChargeReview{SettlementID: id, EvidenceSHA256: evidenceSHA256, ResolutionID: resolution.ID, OperatorID: operatorID}
		if err = tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&review).Error; err != nil {
			return err
		}
		// MySQL can count a duplicate no-op as an affected row. Read back
		// under a lock to distinguish it from successful insertion.
		if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&saved, id).Error; err != nil {
			return xcloudNoChargeRequired(err)
		}
		if saved.ResolutionID != resolution.ID || saved.EvidenceSHA256 != evidenceSHA256 {
			return ErrZTAPISettlementConflict
		}
		resolutionID = saved.ResolutionID
		return tx.Model(&sample).Updates(map[string]any{"wire_id": wireID, "status": "no_charge"}).Error
	})
	if err != nil {
		return 0, err
	}
	return resolutionID, nil
}

func validateXcloudNoChargeRelease(tx *gorm.DB, row ZTAPIRequestSettlement, sample xcloudSampleRequest, resolution ZTAPIPendingResolution, wireID, evidenceSHA256 string) error {
	var proof ZTAPINoChargeProof
	if resolution.OperatorID <= 0 || resolution.LedgerID <= 0 || resolution.LedgerID != row.LastLedgerID ||
		common.UnmarshalJsonStr(resolution.ProofJSON, &proof) != nil || len(proof.Attempts) != 1 {
		return ErrZTAPISettlementConflict
	}
	identity, err := common.Marshal([]string{proof.Source, proof.ProofID})
	if err != nil || ztapiSupplierRefundHash(string(identity)) != resolution.ProofKey {
		return ErrZTAPISettlementConflict
	}
	var attempts []ZTAPIRequestAttempt
	if err := tx.Where("settlement_id = ?", row.ID).Limit(2).Find(&attempts).Error; err != nil {
		return err
	}
	if len(attempts) != 1 {
		return ErrZTAPISettlementConflict
	}
	a, approved := attempts[0], proof.Attempts[0]
	if a.Attempt != 1 || approved.Attempt != a.Attempt || a.ChannelID != sample.ChannelID || approved.ChannelID != a.ChannelID ||
		a.CredentialVersion != sample.CredentialSHA256 || approved.CredentialVersion != a.CredentialVersion || approved.UpstreamRequestID != a.UpstreamRequestID ||
		(row.FinalAttempt != 0 && row.FinalAttempt != a.Attempt) || !xcloudNoChargeProofBinds(proof, row.ID, sample.SourceModel, a, wireID, evidenceSHA256) {
		return ErrZTAPISettlementConflict
	}
	if exists, err := HasZTAPISettlementFinalizationIntentTx(tx, row.RequestID); err != nil {
		return err
	} else if exists {
		return ErrZTAPISettlementConflict
	}
	return validateXcloudNoChargeLedger(tx, row)
}

func xcloudNoChargeProofBinds(proof ZTAPINoChargeProof, settlementID uint, sourceModel string, attempt ZTAPIRequestAttempt, wireID, evidenceSHA256 string) bool {
	if proof.Source != "xcloud_owner_reviewed_no_charge" || strings.TrimSpace(proof.ProofID) == "" || len(proof.Attempts) != 1 {
		return false
	}
	ref := "xcloud:" + wireID + ":sha256:" + evidenceSHA256
	if proof.VerificationReference == ref && proof.Attempts[0].VerificationReference == ref {
		return true
	}

	// The historic #10260 approval predates structured references. Only this
	// exact reviewed record is compatible; never parse free-form attestations.
	if settlementID != 10260 || sourceModel != "claude-sonnet-5-5" || attempt.ChannelID != 4 || attempt.Protocol != "/v1/messages" ||
		attempt.HTTPStatus != 502 || attempt.UpstreamRequestID != "" || proof.ProofID != wireID {
		return false
	}
	group, ok := ZTAPIXcloudChannelGroup20261128(attempt.ChannelID)
	return ok && group == "claude-max" &&
		proof.VerificationReference == "Owner signed off 2026-12-02 on Xcloud gateway no-charge record for ZTAPI settlement 10260; XCLOUD-10260-READBACK-20261202.json sha256:"+evidenceSHA256 &&
		proof.Attempts[0].VerificationReference == "Owner-linked supplier request "+wireID+"; claude-max / claude-sonnet-5-5; HTTP 502 and zero fee; exact all-type query yielded one error and no debit through 2026-12-02 16:17 Asia/Shanghai."
}

func validateXcloudNoChargeLedger(tx *gorm.DB, row ZTAPIRequestSettlement) error {
	if row.InitialReservedQuota <= 0 || row.ReservedQuota < row.InitialReservedQuota {
		return ErrZTAPISettlementConflict
	}
	var ledger []BalanceLedger
	if err := tx.Where("request_id = ? AND user_id = ?", row.RequestID, row.UserID).Order("id").Find(&ledger).Error; err != nil {
		return err
	}
	prefix := "ztapi:" + row.OperationID
	var reserved int64
	for i, entry := range ledger {
		if i == len(ledger)-1 {
			if reserved == row.ReservedQuota && entry.ID == row.LastLedgerID && entry.IdempotencyKey == prefix+":no-charge" &&
				entry.SourceType == BalanceLedgerSourceBillingRefund && entry.Delta == row.ReservedQuota {
				return nil
			}
			break
		}
		if entry.SourceType != BalanceLedgerSourceUsageReservation || entry.Delta >= 0 || entry.Delta < -(row.ReservedQuota-reserved) {
			break
		}
		reserved -= entry.Delta
		if i == 0 {
			if reserved != row.InitialReservedQuota || entry.IdempotencyKey != prefix+":begin" {
				break
			}
		} else if entry.IdempotencyKey != prefix+":reserve:"+strconv.FormatInt(reserved, 10) {
			break
		}
	}
	return ErrZTAPISettlementConflict
}
