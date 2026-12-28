package service

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

func postZTAPIDurableTextQuota(c *gin.Context, info *relaycommon.RelayInfo, usage *dto.Usage) bool {
	session, managed := info.Billing.(*ztapiDurableBilling)
	if !managed {
		return false
	}
	session.mu.Lock()
	frozenJSON := session.row.PriceSnapshotJSON
	channel := 0
	if session.attempt != nil {
		channel = session.attempt.ChannelID
	}
	authorizedImage := session.row.WorkbenchTaskID != "" && session.row.Dispatched &&
		session.workbenchImage != nil && session.workbenchImage.dispatchedPath != "" &&
		session.workbenchImage.authorized.ImageCount > 0 && session.workbenchExecution.UsesInlineImages() &&
		session.attempt != nil && session.attempt.Attempt == 1 && session.workbenchImage.dispatchedPath == session.attempt.Protocol &&
		channel == session.workbenchExecution.PinnedChannelID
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
	validate := relaycommon.ValidateZTAPIUsageDimensions
	if authorizedImage && snapshot.ImageRatio == 1 && slices.Contains(snapshot.AllowedChannelIDs, channel) &&
		workbenchImageTokenPricing(&snapshot) && workbenchImageTokenPricing(selected) {
		validate = relaycommon.ValidateZTAPIWorkbenchSamePriceImageUsageDimensions
	}
	check := validate(c, ztapiUsageValidationInfo(info, selected), usage)
	auditCheck := check
	var (
		inlineSearchProof *model.ZTAPIUnsolicitedSearchProof
		auditReasons      []string
	)
	if check.Pending {
		if chargeCheck, resolvedAudit, proof, ok := resolveInlineQianxingUnsolicitedSearch(c, info, session, &snapshot, channel, usage, check); ok {
			check = chargeCheck
			auditCheck = resolvedAudit
			inlineSearchProof = proof
			auditReasons = []string{model.ZTAPIUnsolicitedSearchInline}
		} else {
			missing := append(append([]string{}, check.MissingDimensions...), check.InvalidDimensions...)
			if check.UsageMissing {
				missing = append(missing, "upstream_usage_missing")
			}
			if err := pendZTAPIBilling(info, usage, missing, check); err != nil {
				logger.LogError(c, "managed billing pending handoff failed: "+err.Error())
			}
			return true
		}
	}
	quota, dims, err := calculateZTAPIFrozenCharge(&snapshot, channel, check)
	if err != nil {
		logger.LogError(c, "managed charge calculation requires reconciliation: "+err.Error())
		_ = pendZTAPIBilling(info, usage, []string{"charge_calculation_invalid"}, auditCheck)
		return true
	}
	if info.ZTAPIUsageLastSnapshot["yunxin_k3_omitted_write"] != 0 && !yunxinK3OmittedWriteProfitable(&snapshot, channel, check, quota, info.ZTAPIUsageLastSnapshot) {
		auditCheck.Pending = true
		_ = pendZTAPIBilling(info, usage, []string{"yunxin_cache_cost_unverified"}, auditCheck)
		return true
	}
	var included *model.ZTAPIYunxinIncludedCost
	if info.ZTAPIUsageLastSnapshot["yunxin_auto_write"] > 0 {
		included = yunxinIncludedCost(&snapshot, channel, check, quota, info.ZTAPIUsageLastSnapshot, tier, selected)
		if included == nil {
			auditCheck.Pending = true
			_ = pendZTAPIBilling(info, usage, []string{"yunxin_cache_cost_unverified"}, auditCheck)
			return true
		}
	}
	rawUsage, err := marshalZTAPIBillingUsageWithSearchProof(info, usage, &auditCheck, auditReasons, inlineSearchProof)
	if err == nil && included != nil {
		rawUsage, err = attachYunxinIncludedCost(rawUsage, included)
	}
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
		fallbackCheck := auditCheck
		fallbackCheck.Pending = true
		raw, err := marshalZTAPIBillingUsageWithDimensions(info, usage, &fallbackCheck, []string{reason})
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
	if err := persistWorkbenchSSEReceipt(session, info.StreamStatus); err != nil {
		pending, pendingErr := pendBeforeIntent("dispatch_evidence_missing")
		if pendingErr == nil {
			session.row = pending
		} else {
			logger.LogError(c, "workbench stream evidence persistence failed")
		}
		return true
	}
	if session.workbenchImage != nil {
		var attempt model.ZTAPIRequestAttempt
		err := model.DB.Where("settlement_id = ? AND attempt = ? AND channel_id = ?", session.row.ID, 1, session.attempt.ChannelID).Take(&attempt).Error
		if reason := workbenchImagePendingReason(session.row.ReservedQuota, int64(quota), attempt, err); reason != "" {
			pending, err := pendBeforeIntent(reason)
			if err == nil {
				session.row = pending
			} else {
				logger.LogError(c, "workbench image settlement evidence persistence failed: "+err.Error())
			}
			return true
		}
	}
	otherInfo := map[string]any{"billing_source": "wallet", "billing_status": "settled", "billing_dimensions": check.Dimensions, "publication_version": snapshot.Version, "price_source_version": snapshot.PriceSourceVersion, "usage_semantic": check.UsageSemantic}
	if evidence := ztapiMeteringSnapshot(info, usage); evidence != nil {
		otherInfo["ztapi_metering_evidence"] = evidence
	}
	if inlineSearchProof != nil {
		otherInfo[model.ZTAPIUnsolicitedSearch] = inlineSearchProof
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
	evidence := model.ZTAPISettlementEvidence{FinalAttempt: session.attempt.Attempt, ConsumeLog: logEntry, PrivateUpstreamRequestID: session.workbenchSSEReceipt != nil}
	row, err := model.FinalizeZTAPIRequestSettlementWithEvidence(session.row.OperationID, int64(quota), string(rawUsage), string(rawDimensions), evidence)
	if err != nil {
		logger.LogError(c, fmt.Sprintf("managed settlement failed request=%s: %v", info.RequestId, err))
		// An existing intent requires byte-identical usage for its durable retry.
		missing := `["settlement_retry_required"]`
		if errors.Is(err, model.ErrZTAPIWorkbenchBudget) {
			missing = `["workbench_wallet_cap_exceeded"]`
		}
		pending, pendingErr := model.PendZTAPIRequestSettlement(session.row.OperationID, string(rawUsage), missing)
		if pendingErr == nil {
			session.row = pending
		}
		return true
	}
	// Keep this proof strictly request-local: an intent retry is not delivery.
	if quota > 0 && session.trialResultGrantID > 0 && session.trialResultGrantID == session.attempt.TrialGrantID &&
		!session.safetyOutcome && info.StreamStatus != nil && info.StreamStatus.IsNormalEnd() && !info.StreamStatus.HasErrors() {
		c.Set(trialDeliveryKey, trialDelivery{row.OperationID, row.UserID, row.TokenID, session.trialResultGrantID})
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

func resolveInlineQianxingUnsolicitedSearch(
	c *gin.Context,
	info *relaycommon.RelayInfo,
	session *ztapiDurableBilling,
	snapshot *relaycommon.ZTAPIPublicationSnapshot,
	channel int,
	usage *dto.Usage,
	check relaycommon.ZTAPIUsageDimensionResult,
) (relaycommon.ZTAPIUsageDimensionResult, relaycommon.ZTAPIUsageDimensionResult, *model.ZTAPIUnsolicitedSearchProof, bool) {
	if info == nil || session == nil || snapshot == nil || usage == nil ||
		check.UsageMissing || len(check.InvalidDimensions) != 0 ||
		!slices.Equal(check.MissingDimensions, []string{"web_search"}) || check.UsageSemantic != "anthropic" ||
		channel != 14 || snapshot.QianxingCostSourceID <= 0 ||
		!types.IsZTAPIQianxingClaudeModel(snapshot.SourceModel) ||
		!slices.Contains(snapshot.AllowedChannelIDs, 14) {
		return relaycommon.ZTAPIUsageDimensionResult{}, relaycommon.ZTAPIUsageDimensionResult{}, nil, false
	}
	session.mu.Lock()
	reservedQuota := session.row.ReservedQuota
	var (
		attemptNum        int
		attemptChannel    int
		attemptProtocol   string
		attemptHTTPStatus int
		attemptReqID      string
	)
	if session.attempt != nil {
		attemptNum = session.attempt.Attempt
		attemptChannel = session.attempt.ChannelID
		attemptProtocol = session.attempt.Protocol
		attemptHTTPStatus = session.attempt.HTTPStatus
		attemptReqID = session.attempt.UpstreamRequestID
	}
	session.mu.Unlock()
	if attemptNum != 1 || attemptChannel != 14 || reservedQuota <= 0 {
		return relaycommon.ZTAPIUsageDimensionResult{}, relaycommon.ZTAPIUsageDimensionResult{}, nil, false
	}
	upstreamPath := attemptProtocol
	if upstreamPath != "/v1/messages" {
		return relaycommon.ZTAPIUsageDimensionResult{}, relaycommon.ZTAPIUsageDimensionResult{}, nil, false
	}
	dispatched := 0
	for _, a := range relaycommon.SnapshotZTAPIBillingAttempts(c) {
		if !a.Dispatched {
			continue
		}
		dispatched++
		if dispatched > 1 || a.Index != 1 || a.ChannelID != 14 || a.HTTPStatus != http.StatusOK {
			return relaycommon.ZTAPIUsageDimensionResult{}, relaycommon.ZTAPIUsageDimensionResult{}, nil, false
		}
		if a.UpstreamRequestID != "" {
			attemptReqID = a.UpstreamRequestID
		}
		attemptHTTPStatus = a.HTTPStatus
	}
	if dispatched == 0 && attemptHTTPStatus != 0 && attemptHTTPStatus != http.StatusOK {
		return relaycommon.ZTAPIUsageDimensionResult{}, relaycommon.ZTAPIUsageDimensionResult{}, nil, false
	}
	counts := make(map[string]int64, len(check.Dimensions))
	quotedDims := make([]relaycommon.ZTAPIUsageDimension, 0, len(check.Dimensions))
	for _, d := range check.Dimensions {
		if d.Quantity <= 0 || d.Quantity > math.MaxInt32 || counts[d.Dimension] != 0 {
			return relaycommon.ZTAPIUsageDimensionResult{}, relaycommon.ZTAPIUsageDimensionResult{}, nil, false
		}
		switch d.Dimension {
		case "web_search":
			if d.Unit != "call" || d.QuoteState != relaycommon.ZTAPIQuoteStateMissing || d.Quantity < 1 || d.Quantity > 2 {
				return relaycommon.ZTAPIUsageDimensionResult{}, relaycommon.ZTAPIUsageDimensionResult{}, nil, false
			}
		case "input_tokens", "output_tokens", "cache_read", "cache_write_5m", "cache_write_1h":
			if d.Unit != "token" || d.QuoteState != relaycommon.ZTAPIQuoteStateQuoted {
				return relaycommon.ZTAPIUsageDimensionResult{}, relaycommon.ZTAPIUsageDimensionResult{}, nil, false
			}
			quotedDims = append(quotedDims, d)
		default:
			return relaycommon.ZTAPIUsageDimensionResult{}, relaycommon.ZTAPIUsageDimensionResult{}, nil, false
		}
		counts[d.Dimension] = d.Quantity
	}
	if counts["web_search"] < 1 || len(quotedDims) == 0 {
		return relaycommon.ZTAPIUsageDimensionResult{}, relaycommon.ZTAPIUsageDimensionResult{}, nil, false
	}
	chargeCheck := check
	chargeCheck.Pending = false
	chargeCheck.MissingDimensions = nil
	chargeCheck.Dimensions = quotedDims
	candQuota, _, err := calculateZTAPIFrozenCharge(snapshot, channel, chargeCheck)
	if err != nil || candQuota <= 0 || int64(candQuota) > reservedQuota {
		return relaycommon.ZTAPIUsageDimensionResult{}, relaycommon.ZTAPIUsageDimensionResult{}, nil, false
	}
	meter := ztapiMeteringSnapshot(info, usage)
	proof, ok := model.BuildZTAPIQianxingInlineSearchProof(snapshot.SourceModel, channel, upstreamPath, meter, counts, int64(candQuota), attemptReqID)
	if !ok {
		return relaycommon.ZTAPIUsageDimensionResult{}, relaycommon.ZTAPIUsageDimensionResult{}, nil, false
	}
	auditCheck := check
	auditCheck.Pending = false
	auditCheck.MissingDimensions = nil
	return chargeCheck, auditCheck, proof, true
}

func workbenchImagePendingReason(reserved, actual int64, attempt model.ZTAPIRequestAttempt, readErr error) string {
	if readErr != nil || attempt.HTTPStatus != http.StatusOK || !safeUpstreamRequestID(attempt.UpstreamRequestID) {
		return "dispatch_evidence_missing"
	}
	if actual > reserved {
		return "workbench_wallet_cap_exceeded"
	}
	return ""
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
