package service

import (
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

func postZTAPIDurableTextQuota(c *gin.Context, info *relaycommon.RelayInfo, usage *dto.Usage) bool {
	session, managed := info.Billing.(*ztapiDurableBilling)
	if !managed {
		return false
	}
	captureZTAPIPendingDelivery(c, info)
	session.mu.Lock()
	frozenJSON := session.row.PriceSnapshotJSON
	channel := 0
	if session.attempt != nil {
		channel = session.attempt.ChannelID
	}
	session.mu.Unlock()
	var snapshot relaycommon.ZTAPIPublicationSnapshot
	if err := common.UnmarshalJsonStr(frozenJSON, &snapshot); err != nil {
		logger.LogError(c, "managed billing snapshot cannot be decoded")
		check := ztapiFrozenUsageDimensions(c, info, usage, frozenJSON)
		_ = pendZTAPIBilling(info, usage, []string{"invalid_frozen_price"}, check)
		return true
	}
	selected, tier, tierErr := relaycommon.SelectZTAPIFrozenTokenTier(&snapshot, usage)
	if tierErr != nil {
		logger.LogError(c, "managed token tier selection requires reconciliation: "+tierErr.Error())
		check := ztapiFrozenUsageDimensions(c, info, usage, frozenJSON)
		_ = pendZTAPIBilling(info, usage, []string{"token_tier_invalid"}, check)
		return true
	}
	check := relaycommon.ValidateZTAPIUsageDimensions(c, ztapiUsageValidationInfo(info, selected), usage)
	if check.Pending {
		missing := append(append([]string{}, check.MissingDimensions...), check.InvalidDimensions...)
		if check.UsageMissing {
			missing = append(missing, "upstream_usage_missing")
		}
		if err := pendZTAPIBilling(info, usage, missing, check); err != nil {
			logger.LogError(c, "managed billing pending handoff failed: "+err.Error())
		}
		return true
	}
	quota, dims, err := calculateZTAPIFrozenCharge(&snapshot, channel, check)
	if err != nil {
		logger.LogError(c, "managed charge calculation requires reconciliation: "+err.Error())
		_ = pendZTAPIBilling(info, usage, []string{"charge_calculation_invalid"}, check)
		return true
	}
	rawUsage, err := marshalZTAPIBillingUsageWithDimensions(info, usage, &check, nil)
	if err != nil {
		return true
	}
	rawDimensions, err := common.Marshal(dims)
	if err != nil {
		return true
	}
	session.mu.Lock()
	defer session.mu.Unlock()
	if session.row.Status != model.ZTAPISettlementReserved {
		return true
	}
	pendBeforeIntent := func(reason string) (*model.ZTAPIRequestSettlement, error) {
		raw, err := marshalZTAPIBillingUsageWithDimensions(info, usage, &check, []string{reason})
		if err != nil {
			return nil, err
		}
		missing, err := common.Marshal([]string{reason})
		if err != nil {
			return nil, err
		}
		return model.PendZTAPIRequestSettlement(session.row.OperationID, string(raw), string(missing))
	}
	if session.attempt == nil {
		row, err := pendBeforeIntent("dispatch_evidence_missing")
		if err == nil {
			session.row = row
		} else {
			logger.LogError(c, "managed dispatch evidence persistence failed: "+err.Error())
		}
		return true
	}
	for _, attempt := range relaycommon.SnapshotZTAPIBillingAttempts(c) {
		if !attempt.Dispatched || session.qianxingReceiptAttempts[attempt.Index] {
			continue
		}
		if err = model.RecordZTAPIRequestAttemptResponse(session.row.OperationID, attempt.Index, attempt.ChannelID, attempt.HTTPStatus, attempt.UpstreamRequestID); err != nil {
			logger.LogError(c, "managed attempt evidence requires reconciliation: "+err.Error())
			row, pendingErr := pendBeforeIntent("attempt_evidence_conflict")
			if pendingErr == nil {
				session.row = row
			}
			return true
		}
	}
	otherInfo := map[string]any{"billing_source": "wallet", "billing_status": "settled", "billing_dimensions": check.Dimensions, "publication_version": snapshot.Version, "price_source_version": snapshot.PriceSourceVersion, "usage_semantic": check.UsageSemantic}
	if evidence := ztapiMeteringSnapshot(info, usage); evidence != nil {
		otherInfo["ztapi_metering_evidence"] = evidence
	}
	if tier != "" {
		otherInfo["billing_tier"] = tier
	}
	appendZTAPIClientInfo(c, otherInfo)
	appendReasoningAuditInfo(info, otherInfo)
	other, _ := common.Marshal(otherInfo)
	elapsed := 0
	if !info.StartTime.IsZero() {
		elapsed = max(0, int(time.Since(info.StartTime).Seconds()))
	}
	logEntry := model.Log{UserId: info.UserId, TokenId: info.TokenId, RequestId: info.RequestId, ChannelId: session.attempt.ChannelID, ModelName: info.OriginModelName, Type: model.LogTypeConsume, Quota: quota, PromptTokens: usage.PromptTokens, CompletionTokens: usage.CompletionTokens, CreatedAt: time.Now().Unix(), Username: c.GetString("username"), TokenName: c.GetString("token_name"), IsStream: info.IsStream, Group: info.UsingGroup, UseTime: elapsed, Other: string(other)}
	row, err := model.FinalizeZTAPIRequestSettlementWithEvidence(session.row.OperationID, int64(quota), string(rawUsage), string(rawDimensions), model.ZTAPISettlementEvidence{FinalAttempt: session.attempt.Attempt, ConsumeLog: logEntry})
	if err != nil {
		logger.LogError(c, fmt.Sprintf("managed settlement failed request=%s: %v", info.RequestId, err))
		// An existing intent requires byte-identical usage for its durable retry.
		pending, pendingErr := model.PendZTAPIRequestSettlement(session.row.OperationID, string(rawUsage), `["settlement_retry_required"]`)
		if pendingErr == nil {
			session.row = pending
		}
		return true
	}
	session.row = row
	session.usageJSON = string(rawUsage)
	session.dimensionsJSON = string(rawDimensions)
	// Durable workers also replay this outbox after process or log-DB failures.
	if _, err = model.ProcessPendingZTAPISettlementLogs(1); err != nil {
		logger.LogError(c, "managed billing log delivery deferred: "+err.Error())
	}
	return true
}

// ztapiClientUserAgentLimit bounds the client-supplied User-Agent kept in logs.
const ztapiClientUserAgentLimit = 120

// appendZTAPIClientInfo records which endpoint and client software made the
// request, so compatibility problems can be traced from the usage log.
func appendZTAPIClientInfo(c *gin.Context, otherInfo map[string]any) {
	if c == nil || c.Request == nil {
		return
	}
	if c.Request.URL != nil && c.Request.URL.Path != "" {
		otherInfo["request_path"] = c.Request.URL.Path
	}
	agent := strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, c.Request.UserAgent())
	if runes := []rune(agent); len(runes) > ztapiClientUserAgentLimit {
		agent = string(runes[:ztapiClientUserAgentLimit])
	}
	if agent = strings.TrimSpace(agent); agent != "" {
		otherInfo["client_user_agent"] = agent
	}
}

func ztapiUsageValidationInfo(info *relaycommon.RelayInfo, snapshot *relaycommon.ZTAPIPublicationSnapshot) *relaycommon.RelayInfo {
	if info == nil {
		return nil
	}
	return &relaycommon.RelayInfo{
		FinalRequestRelayFormat:  info.GetFinalRequestRelayFormat(),
		ResponsesUsageInfo:       info.ResponsesUsageInfo,
		ZTAPIPublicationSnapshot: snapshot,
		ZTAPIMetering:            info.ZTAPIMetering,
	}
}
