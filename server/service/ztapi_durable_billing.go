package service

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"slices"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

type ztapiDurableBilling struct {
	trialResultGrantID      int
	qianxingReceiptAttempts map[int]bool
	mu                      sync.Mutex
	row                     *model.ZTAPIRequestSettlement
	info                    *relaycommon.RelayInfo
	usageJSON               string
	dimensionsJSON          string
	attempt                 *model.ZTAPIRequestAttempt
	safetyOutcome           bool
	pilot                   model.ZTAPIWorkbenchPilotPolicy
	opusBeta                bool
	workbenchNativeSonnet   bool
	workbenchBridgedClaude  bool
	workbenchNativeDeepSeek bool
	workbenchExecution      model.ZTAPIWorkbenchExecution
	workbenchDeepSeekInput  json.RawMessage
	workbenchMessagesReplay [32]byte
	workbenchGeneration     workbenchGenerationControl
	workbenchImage          *workbenchImageDispatch
	workbenchSSEReceipt     *workbenchSSEReceipt
}

func newZTAPIDurableBilling(info *relaycommon.RelayInfo, amount int) (*ztapiDurableBilling, *types.NewAPIError) {
	if info == nil || info.ZTAPIPublicationSnapshot == nil {
		return nil, types.NewError(model.ErrZTAPISettlementInvalid, types.ErrorCodeInvalidRequest)
	}
	if info.UserSetting.BillingPreference == "subscription_only" {
		return nil, types.NewErrorWithStatusCode(errors.New("This model currently supports wallet billing only"), types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	if info.RequestId == "" {
		info.RequestId = common.GetUUID()
	}
	operationID := common.GetUUID()
	var row *model.ZTAPIRequestSettlement
	var err error
	if info.ZTAPIPublicationSnapshot.Modality == "image" {
		imageSaleQuote, imageSaleInputSHA256 := info.GetZTAPIImageSaleQuote()
		selectorJSON, selectorErr := ztapiImageReservationSelector(info.Request, info)
		if selectorErr != nil {
			return nil, types.NewErrorWithStatusCode(selectorErr, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		selector, canonicalSelector, selectorErr := canonicalZTAPIMediaSelector(selectorJSON)
		if selectorErr != nil || canonicalSelector != selectorJSON || info.ZTAPIPublicationSnapshot.ImageProtocolContract == nil {
			return nil, types.NewErrorWithStatusCode(model.ErrZTAPISettlementInvalid, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		protocol, protocolJSON, protocolErr := types.SealZTAPIImageProtocolContract(info.ZTAPIPublicationSnapshot.ImageProtocolContract.Clone())
		if protocolErr != nil || protocol.EvidenceHash != info.ZTAPIPublicationSnapshot.ImageProtocolContract.EvidenceHash {
			return nil, types.NewErrorWithStatusCode(model.ErrZTAPISettlementInvalid, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		quotaPerUnit, quotaErr := canonicalZTAPIQuotaPerUnit(common.QuotaPerUnit)
		if quotaErr != nil {
			return nil, types.NewErrorWithStatusCode(quotaErr, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		quotaPerUnitDecimal, quotaErr := parseCanonicalZTAPIQuotaPerUnit(quotaPerUnit)
		if quotaErr != nil {
			return nil, types.NewErrorWithStatusCode(quotaErr, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		maximumDimensions, maximumQuota, deriveErr := deriveZTAPIImageMaximumReservation(
			info.ZTAPIPublicationSnapshot.MediaPriceContractJSON, protocol, selector, quotaPerUnitDecimal,
		)
		if info.ZTAPIPublicationSnapshot.ImageSaleContractJSON != "" && deriveErr == nil {
			maximumDimensions, maximumQuota, deriveErr = deriveZTAPIImageSaleReservation(info.ZTAPIPublicationSnapshot.ImageSaleContractJSON, protocol, selector, imageSaleQuote, quotaPerUnitDecimal)
		}
		if deriveErr != nil {
			return nil, types.NewErrorWithStatusCode(deriveErr, types.ErrorCodeInvalidRequest, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		snapshot, marshalErr := common.Marshal(info.ZTAPIPublicationSnapshot)
		if marshalErr != nil {
			return nil, types.NewError(marshalErr, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
		}
		row, err = BeginZTAPIMediaReservation(ZTAPIMediaReservationInput{
			OperationID: operationID, RequestID: info.RequestId, UserID: info.UserId, TokenID: info.TokenId,
			PublicModel: info.OriginModelName, PriceSnapshotJSON: string(snapshot), SelectorJSON: canonicalSelector,
			ProtocolContractJSON: protocolJSON, ProtocolEvidenceHash: protocol.EvidenceHash, QuotaPerUnit: quotaPerUnit,
			MaximumDimensions: maximumDimensions, MaximumQuota: maximumQuota,
			ImageSaleQuote:       imageSaleQuote,
			ImageSaleInputSHA256: imageSaleInputSHA256,
		})
	} else {
		snapshot, marshalErr := common.Marshal(info.ZTAPIPublicationSnapshot)
		if marshalErr != nil {
			return nil, types.NewError(marshalErr, types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
		}
		row, err = model.BeginZTAPIRequestSettlement(model.ZTAPIRequestSettlement{OperationID: operationID, RequestID: info.RequestId, UserID: info.UserId, TokenID: info.TokenId, TokenUnlimited: info.TokenUnlimited, PublicModel: info.OriginModelName, PriceSnapshotJSON: string(snapshot), ReservedQuota: int64(amount)})
	}
	if err != nil {
		if errors.Is(err, model.ErrInsufficientTokenQuota) || errors.Is(err, model.ErrInsufficientUserQuota) || errors.Is(err, model.ErrBalanceLedgerNegativeBalance) {
			return nil, types.NewErrorWithStatusCode(errors.New("Insufficient wallet or API key quota"), types.ErrorCodePreConsumeTokenQuotaFailed, http.StatusForbidden, types.ErrOptionWithSkipRetry())
		}
		common.SysError(fmt.Sprintf("ZTAPI reservation failed request_id=%s: %v", info.RequestId, err))
		return nil, types.NewErrorWithStatusCode(errors.New("Billing is temporarily unavailable. Please retry later."), types.ErrorCodeQueryDataError, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
	}
	info.FinalPreConsumedQuota = int(row.ReservedQuota)
	info.BillingSource = BillingSourceWallet
	return &ztapiDurableBilling{row: row, info: info}, nil
}

func ztapiImageReservationSelector(request any, info *relaycommon.RelayInfo) (string, error) {
	image, ok := request.(*dto.ImageRequest)
	if !ok || image == nil || image.N == nil || *image.N == 0 || image.Size == "" || image.Quality == "" || image.ResponseFormat == "" {
		return "", model.ErrZTAPISettlementInvalid
	}
	selector := map[string]any{
		"modality": "image", "n": *image.N, "quality": image.Quality,
		"response_format": image.ResponseFormat, "size": image.Size,
	}
	if info != nil && (info.RelayMode == relayconstant.RelayModeImagesEdits || strings.HasPrefix(info.RequestURLPath, "/v1/images/edits")) {
		selector["image_operation"] = "edit"
	}
	raw, err := common.Marshal(selector)
	if err != nil {
		return "", err
	}
	_, canonical, err := canonicalZTAPIMediaSelector(string(raw))
	return canonical, err
}

func (s *ztapiDurableBilling) GetPreConsumedQuota() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return int(s.row.ReservedQuota)
}
func (s *ztapiDurableBilling) NeedsRefund() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.row.Status == model.ZTAPISettlementReserved
}
func (s *ztapiDurableBilling) Reserve(target int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	row, err := model.ReserveZTAPIRequestSettlement(s.row.OperationID, int64(target))
	if err != nil {
		return err
	}
	s.row = row
	s.info.FinalPreConsumedQuota = int(row.ReservedQuota)
	return nil
}

func (s *ztapiDurableBilling) Settle(actual int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// A bare quota amount is not enough evidence to finalize managed funds.
	if s.usageJSON == "" || s.dimensionsJSON == "" {
		return model.ErrZTAPISettlementPending
	}
	row, err := model.FinalizeZTAPIRequestSettlement(s.row.OperationID, int64(actual), s.usageJSON, s.dimensionsJSON)
	if err != nil {
		return err
	}
	s.row = row
	return nil
}

func (s *ztapiDurableBilling) Refund(c *gin.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.row.Status == model.ZTAPISettlementSettled || s.row.Status == model.ZTAPISettlementReleased || s.row.Status == model.ZTAPISettlementPending {
		return nil
	}
	if s.row.WorkbenchTaskID != "" {
		if !s.row.Dispatched {
			// Only the explicit pre-send path can prove an adopted hold was unused.
			return nil
		}
		row, err := model.PendZTAPIRequestSettlement(s.row.OperationID, "{}", model.ZTAPIMissingUpstreamBillingUnconfirmed)
		if err == nil {
			s.row = row
		}
		return err
	}
	var row *model.ZTAPIRequestSettlement
	var err error
	if s.row.Dispatched {
		// A dispatched request may already have cost us money upstream, so the
		// reservation is only returned when the recorded attempts prove the
		// supplier rejected it before running anything. Otherwise it parks for
		// review rather than guessing with the customer wallet.
		released := false
		if s.safetyOutcome {
			// A safety block may have been billed after the model ran. Mark it
			// before parking, so the background sweep never releases it either.
			if markErr := model.MarkZTAPIRequestSafetyOutcome(s.row.OperationID); markErr != nil {
				common.SysError("failed to mark safety outcome on settlement " + s.row.OperationID + ": " + markErr.Error())
			}
		} else {
			row, err = model.ReleaseZTAPIDispatchedRejectedSettlement(s.row.OperationID)
			released = err == nil
			if errors.Is(err, model.ErrZTAPISettlementPending) {
				err = nil
			}
		}
		if !released && err == nil {
			check := ztapiFrozenUsageDimensions(c, s.info, nil, s.row.PriceSnapshotJSON)
			raw, marshalErr := marshalZTAPIBillingUsageWithDimensions(s.info, (*dto.Usage)(nil), &check, []string{"upstream_billing_unconfirmed"})
			if marshalErr != nil {
				return marshalErr
			}
			row, err = model.PendZTAPIRequestSettlement(s.row.OperationID, string(raw), model.ZTAPIMissingUpstreamBillingUnconfirmed)
		}
	} else {
		row, err = model.ReleaseZTAPIRequestSettlement(s.row.OperationID)
	}
	if err != nil {
		return err
	}
	s.row = row
	return nil
}

const workbenchUnusedRouteHoldKey = "ztapi-workbench-unused-route-hold"

// ReleaseZTAPIWorkbenchRouteUnavailable only runs at deterministic failure
// points before the HTTP send. A stale local snapshot cannot prove non-dispatch.
func ReleaseZTAPIWorkbenchRouteUnavailable(c *gin.Context, info *relaycommon.RelayInfo) {
	if info == nil {
		return
	}
	s, ok := info.Billing.(*ztapiDurableBilling)
	if !ok || !IsZTAPIWorkbenchRelay(c) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.attempt != nil || s.row == nil || s.row.Dispatched || s.row.Status != model.ZTAPISettlementReserved {
		return
	}
	bound, _ := c.Get(workbenchRelayHoldKey)
	hold, ok := bound.(workbenchRelayHold)
	if !ok || s.row.OperationID != hold.hold || s.row.WorkbenchTaskID != hold.task || s.row.UserID != info.UserId || s.row.TokenID != info.TokenId {
		return
	}
	row, err := model.ReleaseZTAPIWorkbenchBeforeAttempt(hold.hold, hold.task, info.UserId, info.TokenId, s.row.WorkbenchBodySHA256)
	if err != nil {
		if !errors.Is(err, model.ErrZTAPISettlementConflict) {
			common.SysError("workbench predispatch release was not confirmed")
		}
		return
	}
	s.row = row
	c.Set(workbenchUnusedRouteHoldKey, hold.hold)
}

func ZTAPIWorkbenchRouteReleased(c *gin.Context, hold string) bool {
	return hold != "" && c.GetString(workbenchUnusedRouteHoldKey) == hold
}

func MarkZTAPIBillingDispatched(info *relaycommon.RelayInfo) error {
	if info == nil {
		return nil
	}
	s, ok := info.Billing.(*ztapiDurableBilling)
	if !ok {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.workbenchImage != nil {
		return model.ErrZTAPISettlementConflict
	}
	if err := model.MarkZTAPIRequestDispatched(s.row.OperationID); err != nil {
		return err
	}
	s.row.Dispatched = true
	return nil
}

func BeginZTAPIBillingAttempt(info *relaycommon.RelayInfo, path string) error {
	if info == nil {
		return nil
	}
	s, ok := info.Billing.(*ztapiDurableBilling)
	if info.ChannelMeta != nil {
		src := ""
		if snap := info.ZTAPIPublicationSnapshot; snap != nil {
			src = snap.SourceModel
		}
		if model.XcloudSampleRouteMatches(src, info.ChannelId) || model.XcloudSampleRouteMatches(info.UpstreamModelName, info.ChannelId) || model.XcloudSampleRouteMatches(info.OriginModelName, info.ChannelId) {
			public, _, _, identityErr := model.ZTAPIXcloudPublicIdentity20261128(src)
			if !ok || s == nil || s.row == nil || identityErr != nil || !model.XcloudSampleRouteMatches(src, info.ChannelId) || s.row.PublicModel != public || (info.UpstreamModelName != "" && info.UpstreamModelName != src) {
				return model.ErrXcloudSampleRouteUnavailable
			}
		}
	}
	if !ok {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	credential := fmt.Sprintf("%x", sha256.Sum256([]byte(info.ApiKey)))
	var attempt *model.ZTAPIRequestAttempt
	var err error
	if s.row.WorkbenchTaskID != "" {
		if s.workbenchImage != nil {
			if s.workbenchImage.approvedPath == "" || s.workbenchImage.approvedPath != path {
				return model.ErrZTAPISettlementConflict
			}
			s.workbenchImage.approvedPath = ""
		}
		if info.ZTAPIPublicationSnapshot == nil || !slices.Contains(info.ZTAPIPublicationSnapshot.AllowedChannelIDs, info.ChannelId) ||
			s.workbenchExecution.PinnedChannelID > 0 && s.workbenchExecution.PinnedChannelID != info.ChannelId {
			return model.ErrZTAPISettlementConflict
		}
		if s.opusBeta {
			if s.pilot.BatchID != "" {
				return model.ErrZTAPISettlementConflict
			}
			attempt, err = model.ClaimZTAPIWorkbenchOpusBetaAttempt(s.row.WorkbenchTaskID, s.row.UserID, s.row.TokenID, s.row.OperationID, info.ChannelId, credential, path)
		} else if s.workbenchBridgedClaude && s.pilot.BatchID == "" {
			attempt, err = model.ClaimZTAPIWorkbenchPinnedAttempt(s.row.WorkbenchTaskID, s.row.UserID, s.row.TokenID, s.row.OperationID, info.ChannelId, credential, path, s.row.PublicModel)
		} else if s.workbenchNativeSonnet && s.pilot.BatchID == "" {
			if s.row.PublicModel == model.ZTAPIWorkbenchNativeSonnetModel {
				attempt, err = model.ClaimZTAPIWorkbenchNativeSonnetAttempt(s.row.WorkbenchTaskID, s.row.UserID, s.row.TokenID, s.row.OperationID, info.ChannelId, credential, path)
			} else {
				attempt, err = model.ClaimZTAPIWorkbenchPinnedAttempt(s.row.WorkbenchTaskID, s.row.UserID, s.row.TokenID, s.row.OperationID, info.ChannelId, credential, path, s.row.PublicModel)
			}
		} else {
			var policy []model.ZTAPIWorkbenchPilotPolicy
			if s.pilot.BatchID != "" {
				policy = []model.ZTAPIWorkbenchPilotPolicy{s.pilot}
			}
			if s.workbenchNativeDeepSeek {
				if info.ChannelMeta == nil || info.ChannelType != constant.ChannelTypeOpenAI ||
					info.UpstreamModelName != s.workbenchExecution.UpstreamModel {
					return model.ErrZTAPISettlementConflict
				}
				if s.row.PublicModel == model.ZTAPIWorkbenchDeepSeekModel && s.pilot.BatchID != "" {
					attempt, err = model.ClaimZTAPIWorkbenchDeepSeekAttempt(s.row.WorkbenchTaskID, s.row.UserID, s.row.TokenID, s.row.OperationID, info.ChannelId, credential, path, policy...)
				} else if s.pilot.BatchID == "" {
					attempt, err = model.ClaimZTAPIWorkbenchPinnedAttempt(s.row.WorkbenchTaskID, s.row.UserID, s.row.TokenID, s.row.OperationID, info.ChannelId, credential, path, s.row.PublicModel)
				} else {
					attempt, err = model.ClaimZTAPIWorkbenchDeepSeekAttempt(s.row.WorkbenchTaskID, s.row.UserID, s.row.TokenID, s.row.OperationID, info.ChannelId, credential, path, policy...)
				}
			} else if s.pilot.BatchID == "" && s.workbenchExecution.Role == "project" {
				attempt, err = model.ClaimZTAPIWorkbenchPinnedAttempt(s.row.WorkbenchTaskID, s.row.UserID, s.row.TokenID, s.row.OperationID, info.ChannelId, credential, path, s.row.PublicModel)
			} else {
				attempt, err = model.ClaimZTAPIWorkbenchNativeAttempt(s.row.WorkbenchTaskID, s.row.UserID, s.row.TokenID, s.row.OperationID, info.ChannelId, credential, path, policy...)
			}
		}
	} else {
		attempt, err = model.BeginZTAPIRequestAttempt(s.row.OperationID, info.ChannelId, credential, path)
	}
	if err != nil {
		return err
	}
	if s.row.WorkbenchTaskID != "" && s.workbenchImage != nil {
		// The dispatch claim consumed approvedPath; keep the claimed path for settlement.
		s.workbenchImage.dispatchedPath = path
	}
	s.attempt = attempt
	s.row.Dispatched = true
	return nil
}

func ObserveZTAPIBillingResponse(info *relaycommon.RelayInfo, response *http.Response) error {
	if info == nil || response == nil {
		return nil
	}
	s, ok := info.Billing.(*ztapiDurableBilling)
	if !ok {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.attempt == nil {
		return model.ErrZTAPISettlementInvalid
	}
	xcloudID := ""
	if model.XcloudSampleRouteMatches(s.row.PublicModel, s.attempt.ChannelID) {
		if ids := response.Header.Values(common.RequestIdKey); len(ids) == 1 && ids[0] != "" {
			if err := model.RecordXcloudSampleWireID(model.DB, s.row.ID, s.attempt.ChannelID, s.attempt.CredentialVersion, ids[0]); err != nil {
				common.SysError("Xcloud supplier receipt ID could not be linked to monitored settlement")
			} else if req := response.Request; s.row.WorkbenchTaskID != "" && s.attempt.Attempt == 1 && req != nil && req.URL != nil && req.URL.User == nil && req.URL.EscapedPath() == s.attempt.Protocol {
				xcloudID = ztapiXcloudWorkbenchRequestID(req.Method, req.URL.Scheme, req.URL.Host, req.URL.EscapedPath(), ids)
				if key := billingResponseCredential(info); !safeUpstreamRequestID(xcloudID) || (key != "" && strings.Contains(xcloudID, key)) {
					xcloudID = ""
				}
			}
		}
	}
	id, invalidReceipt := ztapiQianxingBillingRequestID(response, s.attempt.ChannelID, s.attempt.Protocol, billingResponseCredential(info))
	if invalidReceipt {
		return model.ErrZTAPISettlementInvalid
	}
	qianxingID := id != ""
	if id == "" && xcloudID != "" {
		id = xcloudID
	}
	headerPresent := false
	contract := info.ZTAPIPublicationSnapshot
	bodyFieldOwnsRequestID := contract != nil && contract.ImageProtocolContract != nil &&
		contract.ImageProtocolContract.RequestIDSource == types.ZTAPIResponseIDSourceBodyField
	if id == "" && !bodyFieldOwnsRequestID {
		for _, name := range []string{"x-request-id", "request-id", "x-goog-request-id", "x-amzn-requestid"} {
			if values := response.Header.Values(name); len(values) != 0 {
				headerPresent = true
				if s.row.WorkbenchTaskID != "" && (len(values) != 1 || !safeUpstreamRequestID(values[0])) {
					return model.ErrZTAPISettlementInvalid
				}
			}
			if v := response.Header.Get(name); v != "" {
				id = v
				break
			}
		}
		if req := response.Request; id == "" && s.row.WorkbenchTaskID != "" && req != nil && req.URL != nil && req.URL.User == nil {
			u := req.URL
			alias := ztapiXcloudWorkbenchRequestID(req.Method, u.Scheme, u.Host, u.EscapedPath(), response.Header.Values(common.RequestIdKey))
			if s.attempt.Protocol != "/v1/messages" && safeUpstreamRequestID(alias) {
				id = alias
			}
		}
	}
	if err := s.recordBillingResponse(response.StatusCode, id, qianxingID || xcloudID != ""); err != nil {
		return err
	}
	if s.row.WorkbenchTaskID != "" && s.attempt.Attempt == 1 && !bodyFieldOwnsRequestID && !headerPresent && id == "" &&
		info.IsStream && response.StatusCode == http.StatusOK {
		s.workbenchSSEReceipt = &workbenchSSEReceipt{invalid: true}
		mediaType, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
		switch s.attempt.Protocol {
		case model.ZTAPIWorkbenchMessagesPath, model.ZTAPIWorkbenchChatPath, model.ZTAPIWorkbenchHubChatPath, "/v1/responses", model.ZTAPIWorkbenchHubResponsesPath:
			if err == nil && mediaType == "text/event-stream" && response.Body != nil {
				credential := ""
				if info.ChannelMeta != nil {
					credential = info.ApiKey
				}
				s.workbenchSSEReceipt = &workbenchSSEReceipt{
					ReadCloser: response.Body, reader: bufio.NewReader(response.Body), path: s.attempt.Protocol, credential: credential,
				}
				response.Body = s.workbenchSSEReceipt
			}
		}
	}
	return nil
}

func billingResponseCredential(info *relaycommon.RelayInfo) string {
	if info.ChannelMeta == nil {
		return ""
	}
	return info.ApiKey
}

// A health observation must not overwrite the supplier's statement wire ID.
func (s *ztapiDurableBilling) recordBillingResponse(status int, id string, qianxingID bool) error {
	if err := model.RecordZTAPIRequestAttemptResponse(s.row.OperationID, s.attempt.Attempt, s.attempt.ChannelID, status, id); err != nil {
		return err
	}
	if qianxingID {
		if s.qianxingReceiptAttempts == nil {
			s.qianxingReceiptAttempts = make(map[int]bool, 1)
		}
		s.qianxingReceiptAttempts[s.attempt.Attempt] = true
	}
	return nil
}

func ReleaseZTAPIBillingBeforeHTTPSend(info *relaycommon.RelayInfo) error {
	if info == nil {
		return nil
	}
	s, ok := info.Billing.(*ztapiDurableBilling)
	if !ok {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.attempt == nil {
		return nil
	}
	row, err := model.ReleaseZTAPILocalUnsentFirstAttempt(s.row.OperationID, s.attempt.Attempt, s.attempt.ChannelID)
	if errors.Is(err, model.ErrZTAPISettlementPending) {
		return nil
	}
	if err != nil {
		return err
	}
	s.row = row
	return nil
}

func pendZTAPIBilling(info *relaycommon.RelayInfo, usage any, missing []string, checks ...relaycommon.ZTAPIUsageDimensionResult) error {
	s, ok := info.Billing.(*ztapiDurableBilling)
	if !ok {
		return model.ErrZTAPISettlementInvalid
	}
	var check relaycommon.ZTAPIUsageDimensionResult
	if len(checks) > 0 {
		check = checks[0]
	} else {
		s.mu.Lock()
		frozenJSON := s.row.PriceSnapshotJSON
		s.mu.Unlock()
		textUsage, _ := usage.(*dto.Usage)
		if value, ok := usage.(dto.Usage); ok {
			textUsage = &value
		}
		check = ztapiFrozenUsageDimensions(nil, info, textUsage, frozenJSON)
	}
	missing = sanitizeZTAPIBillingEvidenceReasons(missing)
	raw, err := marshalZTAPIBillingUsageWithDimensions(info, usage, &check, missing)
	if err != nil {
		return err
	}
	reasons, err := common.Marshal(missing)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	row, err := model.PendZTAPIRequestSettlement(s.row.OperationID, string(raw), string(reasons))
	if err != nil {
		return err
	}
	s.row = row
	return nil
}

func FinalizeZTAPIImageBilling(info *relaycommon.RelayInfo, evidence relaycommon.ZTAPIMediaUsageEvidence) error {
	s, ok := info.Billing.(*ztapiDurableBilling)
	if !ok {
		return model.ErrZTAPISettlementInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.attempt == nil {
		return model.ErrZTAPISettlementInvalid
	}
	if err := model.RecordZTAPIRequestAttemptResponse(s.row.OperationID, s.attempt.Attempt, s.attempt.ChannelID, http.StatusOK, evidence.UpstreamRequestID); err != nil {
		return err
	}
	row, err := FinalizeZTAPIImageSettlement(s.row.OperationID, evidence, s.attempt.Attempt)
	if err != nil {
		return err
	}
	s.row = row
	s.usageJSON = row.UsageJSON
	s.dimensionsJSON = row.ChargeDimensionsJSON
	// Make a successful image charge visible to the caller immediately. The
	// durable outbox remains pending if log delivery fails and the maintenance
	// worker will retry it without duplicating the consumption record.
	if _, err = model.ProcessPendingZTAPISettlementLogs(1); err != nil {
		common.SysError("managed image billing log delivery deferred: " + err.Error())
	}
	return nil
}

func PendZTAPIImageBilling(info *relaycommon.RelayInfo, evidence relaycommon.ZTAPIMediaUsageEvidence, reason string) error {
	s, ok := info.Billing.(*ztapiDurableBilling)
	if !ok {
		return model.ErrZTAPISettlementInvalid
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.attempt == nil {
		return model.ErrZTAPISettlementInvalid
	}
	upstreamRequestID := evidence.UpstreamRequestID
	if validated, _ := info.GetZTAPIImageSettlementEvidence(); validated != nil {
		upstreamRequestID = validated.UpstreamRequestID
	}
	lineage := model.ZTAPIPendingSettlementLineage{
		FinalAttempt: s.attempt.Attempt, ChannelID: s.attempt.ChannelID, UpstreamRequestID: upstreamRequestID,
	}
	row, err := pendZTAPIImageSettlement(s.row.OperationID, evidence, reason, &lineage)
	if row != nil {
		s.row = row
	}
	return err
}

// MarkZTAPIBillingSafetyOutcome tells the billing session that the request
// ended in a content-safety block or refusal. Call it before finishing billing.
func MarkZTAPIBillingSafetyOutcome(info *relaycommon.RelayInfo) {
	if info == nil {
		return
	}
	s, ok := info.Billing.(*ztapiDurableBilling)
	if !ok {
		return
	}
	s.mu.Lock()
	s.safetyOutcome = true
	s.mu.Unlock()
}

func IsZTAPIDurableBilling(info *relaycommon.RelayInfo) bool {
	if info == nil {
		return false
	}
	_, ok := info.Billing.(*ztapiDurableBilling)
	return ok
}

// Finalizing the HTTP request also hands unfinished dispatched holds to the
// durable queue. It never interprets an HTTP failure as supplier non-billing.
func FinishZTAPIBilling(c *gin.Context, info *relaycommon.RelayInfo) error {
	if info == nil {
		return nil
	}
	s, ok := info.Billing.(*ztapiDurableBilling)
	if !ok {
		return nil
	}
	return s.Refund(c)
}
