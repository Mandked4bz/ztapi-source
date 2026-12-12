package model

import (
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// BindZTAPIReviewedXcloudWire attaches operator-reviewed lineage only.
// It neither records a debit nor releases a wallet hold.
func BindZTAPIReviewedXcloudWire(id uint, operatorID int, wireID, archiveSHA string) error {
	if id == 0 || operatorID <= 0 || len(wireID) <= 17 ||
		!ztapiSupplierCodePattern.MatchString(wireID) || !ztapiSupplierSHA256Pattern.MatchString(archiveSHA) {
		return ErrZTAPISettlementInvalid
	}
	wireTime, err := time.Parse("20060102150405.000", wireID[:14]+"."+wireID[14:17])
	if err != nil {
		return ErrZTAPISettlementInvalid
	}
	return ztapiSettlementTransaction(func(tx *gorm.DB) error {
		var operator User
		if err := tx.Take(&operator, operatorID).Error; err != nil {
			return err
		}
		if operator.Status != common.UserStatusEnabled || !common.HasAdminPermission(operator.Role, common.PermissionFinanceWrite) {
			return ErrZTAPISupplierRefundUnauthorized
		}
		var row ZTAPIRequestSettlement
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&row, id).Error; err != nil {
			return err
		}
		source := sampleSourceForPublicModel(row.PublicModel)
		ch := sampleRouteChannel(source)
		if ch == 0 || !sampleSnapshotHasQuotaGuard(row.PriceSnapshotJSON, source, ch) ||
			row.Status != ZTAPISettlementPending || !row.Dispatched || row.ReservedQuota <= 0 ||
			row.ChargedQuota != 0 || row.TokenChargedQuota != 0 || row.RefundedQuota != 0 {
			return ErrZTAPISettlementConflict
		}
		intent, err := HasZTAPISettlementFinalizationIntentTx(tx, row.RequestID)
		if err != nil {
			return err
		}
		if intent {
			return ErrZTAPISettlementConflict
		}
		var attempts []ZTAPIRequestAttempt
		if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("settlement_id = ?", id).Limit(2).Find(&attempts).Error; err != nil {
			return err
		}
		if len(attempts) != 1 || attempts[0].Attempt != 1 || attempts[0].ChannelID != ch ||
			attempts[0].HTTPStatus != 0 || attempts[0].SafetyOutcome || attempts[0].UpstreamRequestID != "" ||
			wireTime.Sub(attempts[0].CreatedAt).Abs() > time.Second {
			return ErrZTAPISettlementConflict
		}
		a := attempts[0]
		route, err := lockSampleRoute(tx, source, ch)
		if err != nil {
			return err
		}
		if route.CredentialSHA256 != a.CredentialVersion || route.PausedSettlementID != 0 {
			return ErrZTAPISettlementConflict
		}
		var sample xcloudSampleRequest
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&sample, id).Error; err != nil {
			return err
		}
		if sample.SourceModel != source || sample.ChannelID != ch || sample.CredentialSHA256 != a.CredentialVersion ||
			sample.Status != "pending" || (sample.WireID != "" && sample.WireID != wireID) {
			return ErrZTAPISettlementConflict
		}
		for _, table := range []any{&ZTAPIRequestAttempt{}, &xcloudSampleBill{}} {
			found, err := xcloudSampleExists(tx.Model(table).Where("upstream_request_id = ? AND settlement_id <> ?", wireID, id))
			if err != nil {
				return err
			}
			if found {
				return ErrZTAPISettlementConflict
			}
		}
		if err := RecordXcloudSampleWireID(tx, id, ch, a.CredentialVersion, wireID); err != nil {
			if errors.Is(err, errXcloudSampleEvidence) {
				return ErrZTAPISettlementConflict
			}
			return err
		}
		return nil
	})
}
