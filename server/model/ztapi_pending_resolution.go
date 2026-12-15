package model

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type ZTAPINoChargeAttempt struct {
	Attempt               int    `json:"attempt"`
	ChannelID             int    `json:"channel_id"`
	CredentialVersion     string `json:"credential_version"`
	UpstreamRequestID     string `json:"upstream_request_id"`
	VerificationReference string `json:"verification_reference"`
}

// No amount or destination is accepted. An authorized reviewer attests to
// supplier non-billing for every dispatched attempt, not just the last one.
type ZTAPINoChargeProof struct {
	Source                string                 `json:"source"`
	ProofID               string                 `json:"proof_id"`
	VerificationReference string                 `json:"verification_reference"`
	Attempts              []ZTAPINoChargeAttempt `json:"attempts"`
}

const ZTAPILegacyBusinessWriteoffSource = "owner_authorized_legacy_backlog_writeoff_20261213"
const ZTAPILegacyOrphanWriteoffSource = "owner_authorized_legacy_orphan_writeoff_20261213"

type ZTAPIPendingResolution struct {
	ID           uint      `gorm:"primaryKey" json:"id"`
	SettlementID uint      `gorm:"not null;uniqueIndex" json:"settlement_id"`
	ProofKey     string    `gorm:"type:char(64);not null;uniqueIndex" json:"proof_key"`
	OperatorID   int       `gorm:"not null" json:"operator_id"`
	ProofJSON    string    `gorm:"type:text;not null" json:"proof"`
	LedgerID     int       `gorm:"not null" json:"ledger_id"`
	CreatedAt    time.Time `json:"created_at"`
}

func (ZTAPIPendingResolution) TableName() string            { return "ztapi_pending_resolutions" }
func (*ZTAPIPendingResolution) BeforeUpdate(*gorm.DB) error { return ErrZTAPISettlementConflict }
func (*ZTAPIPendingResolution) BeforeDelete(*gorm.DB) error { return ErrZTAPISettlementConflict }

func ResolveZTAPIPendingNoCharge(id uint, operatorID int, proof ZTAPINoChargeProof) (*ZTAPIRequestSettlement, error) {
	return resolveZTAPIPendingNoCharge(id, operatorID, proof, true)
}

func ResolveZTAPIPendingNoChargeSystem(id uint, proof ZTAPINoChargeProof) (*ZTAPIRequestSettlement, error) {
	return resolveZTAPIPendingNoCharge(id, 0, proof, false)
}

func ResolveZTAPIQianxingSupportNoCharge(id uint, now time.Time, proof ZTAPINoChargeProof) (*ZTAPIRequestSettlement, error) {
	if proof.Source != ZTAPIQianxingSupportZeroChargeSource {
		return nil, ErrZTAPISettlementInvalid
	}
	return resolveZTAPIPendingNoChargeAt(id, 0, proof, false, now, nil)
}

func resolveZTAPIPendingNoCharge(id uint, operatorID int, proof ZTAPINoChargeProof, requireCurrentAuthority bool) (*ZTAPIRequestSettlement, error) {
	return resolveZTAPIPendingNoChargeAt(id, operatorID, proof, requireCurrentAuthority, time.Now(), nil)
}

func resolveZTAPIPendingNoChargeAt(id uint, operatorID int, proof ZTAPINoChargeProof, requireCurrentAuthority bool, now time.Time, receipt *ZTAPIXcloudZeroReceipt) (*ZTAPIRequestSettlement, error) {
	if id == 0 || (requireCurrentAuthority && operatorID <= 0) || (!requireCurrentAuthority && operatorID < 0) || strings.TrimSpace(proof.Source) == "" || len(proof.Source) > 128 || strings.TrimSpace(proof.ProofID) == "" || len(proof.ProofID) > 256 || strings.TrimSpace(proof.VerificationReference) == "" || len(proof.VerificationReference) > 512 || len(proof.Attempts) < 1 || len(proof.Attempts) > 2 {
		return nil, ErrZTAPISettlementInvalid
	}
	for _, a := range proof.Attempts {
		if strings.TrimSpace(a.VerificationReference) == "" || len(a.VerificationReference) > 512 || len(a.CredentialVersion) > 64 || len(a.UpstreamRequestID) > 200 {
			return nil, ErrZTAPISettlementInvalid
		}
	}
	orphanWriteoff := proof.Source == ZTAPILegacyOrphanWriteoffSource
	businessWriteoff := proof.Source == ZTAPILegacyBusinessWriteoffSource
	immediateQianxing := proof.Source == ZTAPIQianxingSupportZeroChargeSource
	qianxing := proof.Source == ZTAPIQianxingZeroChargeSource || immediateQianxing
	if (orphanWriteoff || businessWriteoff) && !requireCurrentAuthority {
		return nil, ErrZTAPISupplierRefundUnauthorized
	}
	if qianxing && (requireCurrentAuthority || operatorID != 0) {
		return nil, ErrZTAPISupplierRefundUnauthorized
	}
	raw, err := common.Marshal(proof)
	if err != nil {
		return nil, err
	}
	identity, _ := common.Marshal([]string{proof.Source, proof.ProofID})
	proofKey := ztapiSupplierRefundHash(string(identity))
	var row ZTAPIRequestSettlement
	if DB == nil {
		return nil, ErrZTAPISettlementInvalid
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err = ztapiSettlementTransactionOn(DB.WithContext(ctx), func(tx *gorm.DB) error {
		// Lock before any snapshot reads so concurrent dispatch evidence is current.
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&row, id).Error; err != nil {
			return err
		}
		if requireCurrentAuthority {
			var operator User
			if err := tx.First(&operator, operatorID).Error; err != nil {
				return err
			}
			if operator.Status != common.UserStatusEnabled || !common.HasAdminPermission(operator.Role, common.PermissionFinanceWrite) {
				return ErrZTAPISupplierRefundUnauthorized
			}
		}
		var existing ZTAPIPendingResolution
		if err := tx.Where("settlement_id = ?", id).Take(&existing).Error; err == nil {
			if existing.ProofKey != proofKey || existing.ProofJSON != string(raw) || row.Status != ZTAPISettlementReleased {
				return ErrZTAPISettlementConflict
			}
			return SyncZTAPIAttemptBillingReviewsTx(tx, &row)
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if row.Status != ZTAPISettlementPending {
			return ErrZTAPISettlementPending
		}
		if exists, err := HasZTAPISettlementFinalizationIntentTx(tx, row.RequestID); err != nil {
			return err
		} else if exists {
			return ErrZTAPISettlementConflict
		}
		var attempts []ZTAPIRequestAttempt
		if err := tx.Where("settlement_id = ?", id).Order("attempt").Find(&attempts).Error; err != nil {
			return err
		}
		if len(attempts) != len(proof.Attempts) {
			return ErrZTAPISettlementConflict
		}
		for i, a := range attempts {
			p := proof.Attempts[i]
			if p.Attempt != a.Attempt || p.ChannelID != a.ChannelID || p.CredentialVersion != a.CredentialVersion || p.UpstreamRequestID != a.UpstreamRequestID {
				return ErrZTAPISettlementConflict
			}
		}
		if qianxing {
			if err := validateZTAPIQianxingPendingAttemptsTx(tx, &row, attempts, now, immediateQianxing); err != nil {
				return err
			}
			if err := EnsureZTAPIAttemptBillingReviewsTx(tx, &row); err != nil {
				return err
			}
		}
		var user *User
		var token *Token
		if !orphanWriteoff {
			var err error
			// Wallet locks must precede all collector locks in refund paths.
			user, token, err = ztapiSettlementOwners(tx, &row)
			if err != nil {
				return err
			}
		}
		var sample *xcloudSampleRequest
		var manualSampleDigest string
		if proof.Source == ZTAPIAutoUpstreamErrorSource {
			triage, err := inspectZTAPIPendingTriage(tx, row, now, true)
			if err != nil {
				return err
			}
			if receipt != nil && operatorID == 0 && !requireCurrentAuthority {
				sample, err = validateZTAPIXcloudZeroReceipt(tx, row, triage, *receipt, now)
				if err != nil {
					return err
				}
			} else if !triage.CanRelease {
				return ErrZTAPISettlementConflict
			}
		} else {
			var exposure ZTAPIPendingTriage
			if err := xcloudPendingExposure(tx, row, attempts, true, &exposure); err != nil {
				return err
			}
			if exposure.CashMicroU != 0 ||
				(businessWriteoff && exposure.xcloudSample != nil) ||
				(qianxing && exposure.Xcloud) ||
				(orphanWriteoff && exposure.Xcloud) {
				return ErrZTAPISettlementConflict
			}
			if requireCurrentAuthority && exposure.xcloudSample != nil && exposure.WireID != "" {
				prefix := "xcloud:" + exposure.WireID + ":sha256:"
				digest, ok := strings.CutPrefix(proof.VerificationReference, prefix)
				if !ok || !ztapiSupplierSHA256Pattern.MatchString(digest) || !exposure.xcloudOnlyZeroBills ||
					exposure.xcloudRoute == nil || exposure.xcloudRoute.CredentialSHA256 != exposure.xcloudSample.CredentialSHA256 ||
					len(attempts) != 1 || !xcloudNoChargeProofBinds(proof, row.ID, exposure.XcloudSource, attempts[0], exposure.WireID, digest) {
					return ErrZTAPISettlementConflict
				}
				sample, manualSampleDigest = exposure.xcloudSample, digest
			} else if exposure.BillCount != 0 {
				return ErrZTAPISettlementConflict
			}
		}
		if orphanWriteoff {
			return resolveZTAPILegacyOrphanWriteoffTx(tx, &row, attempts, operatorID, proofKey, string(raw))
		}
		memo := "reviewed supplier non-billing releases original reservation"
		if businessWriteoff {
			memo = "owner-authorized customer charge waiver; supplier cost not certified"
		}
		entry, err := ztapiSettlementWalletDeltaTx(tx, user, row.ReservedQuota, row.RequestID, "ztapi:"+row.OperationID+":no-charge", memo, BalanceLedgerSourceBillingRefund, false)
		if err != nil {
			return err
		}
		if !row.TokenUnlimited {
			if _, err = ztapiSettlementTokenDeltaTx(tx, token, row.TokenReservedQuota, false); err != nil {
				return err
			}
		}
		if entry != nil {
			row.LastLedgerID = entry.ID
		}
		resolution := ZTAPIPendingResolution{SettlementID: row.ID, ProofKey: proofKey, OperatorID: operatorID, ProofJSON: string(raw), LedgerID: row.LastLedgerID}
		if err = tx.Create(&resolution).Error; err != nil {
			return err
		}
		row.Status = ZTAPISettlementReleased
		row.CacheSyncPending = true
		if err = tx.Save(&row).Error; err != nil {
			return err
		}
		if sample != nil {
			if manualSampleDigest != "" {
				if err = recordZTAPIManualZeroSampleTx(tx, row, *sample, resolution, manualSampleDigest); err != nil {
					return err
				}
			} else {
				if err = validateXcloudNoChargeLedger(tx, row); err != nil {
					return err
				}
				if err = tx.Model(sample).Update("status", "no_charge").Error; err != nil {
					return err
				}
			}
		}
		return SyncZTAPIAttemptBillingReviewsTx(tx, &row)
	})
	if err != nil {
		return nil, err
	}
	syncZTAPISettlementCaches(&row)
	return &row, nil
}

// An orphan close records a review outcome, not a refund. The deleted
// customer's original ledger and any remaining token history are immutable.
func resolveZTAPILegacyOrphanWriteoffTx(tx *gorm.DB, row *ZTAPIRequestSettlement, attempts []ZTAPIRequestAttempt, operator int, proofKey, proofJSON string) error {
	if !row.Dispatched || row.ChargedQuota != 0 || row.TokenChargedQuota != 0 || row.RefundedQuota != 0 ||
		row.InitialReservedQuota <= 0 || row.ReservedQuota < row.InitialReservedQuota ||
		len(attempts) != 1 || attempts[0].HTTPStatus != 503 || attempts[0].SafetyOutcome ||
		row.MissingDimensionsJSON != `["orphan_deleted_user_review"]` {
		return ErrZTAPISettlementConflict
	}
	if err := tx.Unscoped().Clauses(clause.Locking{Strength: "UPDATE"}).First(&User{}, row.UserID).Error; !errors.Is(err, gorm.ErrRecordNotFound) {
		if err != nil {
			return err
		}
		return ErrZTAPISettlementConflict
	}
	var ledger []BalanceLedger
	if err := tx.Where("user_id = ? AND request_id = ?", row.UserID, row.RequestID).Order("id").Find(&ledger).Error; err != nil {
		return err
	}
	remaining := row.ReservedQuota
	for _, l := range ledger {
		if l.SourceType != BalanceLedgerSourceUsageReservation || l.Delta >= 0 || l.Delta < -remaining {
			return ErrZTAPISettlementConflict
		}
		remaining += l.Delta
	}
	if remaining != 0 || len(ledger) == 0 || ledger[0].Delta != -row.InitialReservedQuota ||
		ledger[len(ledger)-1].ID != row.LastLedgerID {
		return ErrZTAPISettlementConflict
	}
	if err := tx.Create(&ZTAPIPendingResolution{SettlementID: row.ID, ProofKey: proofKey, OperatorID: operator, ProofJSON: proofJSON}).Error; err != nil {
		return err
	}
	row.Status = ZTAPISettlementReleased
	row.CacheSyncPending = false
	if err := tx.Save(row).Error; err != nil {
		return err
	}
	return SyncZTAPIAttemptBillingReviewsTx(tx, row)
}
