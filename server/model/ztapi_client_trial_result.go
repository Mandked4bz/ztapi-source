package model

import (
	"context"
	"encoding/json"
	"time"

	"gorm.io/gorm"
)

// Only the audited supplemental grant for this campaign changes the clock.
// An ordinary credit, a matching balance or a task retry is not an enrollment.
func (p *ZTAPIClientTrial) isResultTrial() bool {
	return p != nil && p.Batch == ZTAPIClientTrialBatch && p.Slot >= 1 && p.Slot <= 10 &&
		p.UserID > 0 && p.UserID != 107 && p.UserID != 402 && p.UserID != 403 &&
		p.GrantQuota == trialExpandedQuota && p.WorkbenchClientOnly && p.AllowedModels == ztapiClientTrialModels
}

func (p *ZTAPIClientTrial) awaitsPaidResult() bool {
	return p.isResultTrial() && p.ActivatedAt == nil && p.ExpiresAt == nil && p.PromotedAt == nil && p.RecoveredAt == nil
}

// Only the original delivery request may call this. A failed activation must not
// undo a charge or be rescheduled by a worker or subscriber.
func ActivateDeliveredTrial(ctx context.Context, op string, userID, tokenID, grantID int) error {
	if op == "" || userID <= 0 || tokenID <= 0 || grantID <= 0 || DB == nil {
		return ErrZTAPISettlementInvalid
	}
	return ztapiSettlementTransaction(func(tx *gorm.DB) error {
		tx = tx.WithContext(ctx)
		row, err := ztapiSettlementLock(tx, op)
		if err != nil {
			return err
		}
		if row.UserID != userID || row.TokenID != tokenID || row.Status != ZTAPISettlementSettled ||
			row.FinalAttempt != 1 || row.ChargedQuota <= 0 {
			return nil
		}
		_, token, err := ztapiSettlementOwners(tx, row)
		if err != nil {
			return err
		}
		if !ztapiClientTrialNativeHold(row, token) {
			return nil
		}
		var attempt ZTAPIRequestAttempt
		if err := tx.Take(&attempt, "settlement_id = ? AND attempt = 1", row.ID).Error; err != nil {
			return err
		}
		return activateTrialResultTx(tx, row, token, &attempt, grantID)
	})
}

func activateTrialResultTx(tx *gorm.DB, row *ZTAPIRequestSettlement, token *Token, attempt *ZTAPIRequestAttempt, grantID int) error {
	if grantID <= 0 || row.Status != ZTAPISettlementSettled || !row.Dispatched || row.FinalAttempt != 1 ||
		row.ChargedQuota <= 0 || row.RefundedQuota != 0 || !token.WorkbenchOnly ||
		attempt.ChannelID != ztapiClientTrialChannel || attempt.Protocol != "/v1/responses" ||
		attempt.HTTPStatus != 200 || attempt.UpstreamRequestID == "" || attempt.SafetyOutcome {
		return nil
	}
	var usage struct {
		Meter struct {
			Terminal string `json:"upstream_terminal"`
			Write    string `json:"downstream_write_state"`
			Source   string `json:"usage_source"`
			Complete bool   `json:"usage_integrity_complete"`
		} `json:"ztapi_metering_evidence"`
	}
	if json.Unmarshal([]byte(row.UsageJSON), &usage) != nil || usage.Meter.Terminal != "response.completed" ||
		usage.Meter.Write != "complete" || usage.Meter.Source != "upstream_reported" || !usage.Meter.Complete {
		return nil
	}
	p, err := ztapiTrialPolicy(tx, row.UserID, true)
	if err != nil || !p.awaitsPaidResult() {
		return err
	}
	now := time.Now().UTC().Truncate(time.Millisecond)
	if err := p.checkFrozen(row, true, false, now); err != nil {
		return err
	}
	id, err := verifiedTrialSupplement(tx, p)
	if err != nil {
		return err
	}
	if id != grantID {
		return ErrZTAPISettlementConflict
	}
	result := tx.Model(p).Where("activated_at IS NULL AND expires_at IS NULL AND promoted_at IS NULL AND recovered_at IS NULL").
		Updates(map[string]any{"activated_at": now, "expires_at": now.Add(ztapiClientTrialLifetime)})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected > 1 {
		return ErrZTAPISettlementConflict
	}
	return nil
}
