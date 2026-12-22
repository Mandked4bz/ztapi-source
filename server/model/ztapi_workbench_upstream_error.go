package model

import (
	"context"
	"encoding/json"
	"net/http"
)

type ZTAPIWorkbenchUpstreamError struct {
	Status   int    `json:"status,omitempty"`
	Category string `json:"category,omitempty"`
	Type     string `json:"type,omitempty"`
	Code     string `json:"code,omitempty"`
	Param    string `json:"param,omitempty"`
}

// RecordZTAPIWorkbenchUpstreamError annotates an existing, owner-bound attempt.
// It cannot create an attempt, change its observed status, or move funds.
func RecordZTAPIWorkbenchUpstreamError(ctx context.Context, task, hold string, userID, tokenID, status int, metadata ZTAPIWorkbenchUpstreamError) error {
	if DB == nil || task == "" || hold == "" || userID <= 0 || tokenID <= 0 || status < http.StatusBadRequest || status > 599 || metadata.Status != status {
		return ErrZTAPISettlementInvalid
	}
	data, err := json.Marshal(metadata)
	if err != nil {
		return err
	}
	if len(data) > 384 {
		return ErrZTAPISettlementInvalid
	}
	settlement := DB.WithContext(ctx).Model(&ZTAPIRequestSettlement{}).Select("id").
		Where("operation_id = ? AND workbench_task_id = ? AND user_id = ? AND token_id = ? AND dispatched = ?", hold, task, userID, tokenID, true)
	result := DB.WithContext(ctx).Model(&ZTAPIRequestAttempt{}).
		Where("settlement_id IN (?) AND attempt = 1 AND http_status = ? AND workbench_upstream_error IS NULL", settlement, status).
		UpdateColumn("workbench_upstream_error", string(data))
	return result.Error
}
