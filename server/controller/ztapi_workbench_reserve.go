package controller

import (
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

type workbenchReserveRequest struct {
	Task        string `json:"task"`
	ParentTask  string `json:"parent_task,omitempty"`
	ParentLimit int64  `json:"parent_limit,omitempty"`
	Request     string `json:"request"`
	Model       string `json:"model"`
	Legs        []struct {
		Stage  string `json:"stage"`
		Wire   string `json:"wire,omitempty"`
		Bytes  int    `json:"bytes,omitempty"`
		Output int    `json:"output,omitempty"`
	} `json:"legs"`
}

func workbenchNativeKey(c *gin.Context) *model.Token {
	key, err := model.GetTokenByIds(c.GetInt("token_id"), c.GetInt("id"))
	if err != nil {
		c.Status(http.StatusUnauthorized)
		return nil
	}
	now := time.Now()
	if key.UnlimitedQuota || !key.ModelLimitsEnabled || key.ExpiredTime <= now.Unix() || key.ExpiredTime > now.Add(190*time.Minute).Unix() ||
		(key.Status != common.TokenStatusEnabled && !(key.Status == common.TokenStatusExhausted && key.RemainQuota == 0)) {
		c.Status(http.StatusForbidden)
		return nil
	}
	return key
}

func ReserveZTAPIWorkbench(limit int64) gin.HandlerFunc {
	return reserveZTAPIWorkbench(limit, false)
}

func ReserveZTAPIWorkbenchMessages(limit int64) gin.HandlerFunc {
	return reserveZTAPIWorkbench(limit, true)
}

func rejectWorkbenchReserve(c *gin.Context, messages bool, field, code string) {
	if messages {
		c.Status(http.StatusBadRequest)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"field": field, "code": code}})
}

func writeWorkbenchReserveError(c *gin.Context, messages bool, err error, field, code string) {
	if !messages && errors.Is(err, model.ErrZTAPISettlementInvalid) {
		var rejected *service.ZTAPIWorkbenchWireRejection
		if errors.As(err, &rejected) {
			field, code = rejected.Details()
		}
		rejectWorkbenchReserve(c, false, field, code)
		return
	}
	writeWorkbenchReplayError(c, err)
}

func reserveZTAPIWorkbench(limit int64, messages bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		key := workbenchNativeKey(c)
		if key == nil {
			return
		}
		var req workbenchReserveRequest
		const textReserveLimit = 6*service.ZTAPIWorkbenchMaxWire + 8192
		execution, pinned := model.ZTAPIWorkbenchExecutionFromContext(c.Request.Context())
		format, bodyLimit := types.RelayFormat(types.RelayFormatOpenAIResponses), int64(textReserveLimit)
		if messages {
			format = types.RelayFormatClaude
		}
		if pinned && execution.UsesInlineImages() {
			bodyLimit = service.ZTAPIWorkbenchMaxImageReserveBody
		}
		if wireLimit := execution.RC39VisionWireLimit(); wireLimit > 0 {
			bodyLimit = int64(6*wireLimit + 8192)
		}
		raw, ok := readWorkbenchStreamReplay(c, &req, bodyLimit)
		if !ok {
			if !messages && c.Writer.Status() == http.StatusBadRequest && !c.Writer.Written() {
				rejectWorkbenchReserve(c, false, "reserve", "invalid_json")
			}
			return
		}
		switch {
		case !workbenchReplayUUID.MatchString(req.Task):
			rejectWorkbenchReserve(c, messages, "task", "invalid_identifier")
			return
		case !workbenchReplayUUID.MatchString(req.Request):
			rejectWorkbenchReserve(c, messages, "request", "invalid_identifier")
			return
		case len(req.Legs) < 1 || len(req.Legs) > 2:
			rejectWorkbenchReserve(c, messages, "legs", "invalid_count")
			return
		}
		var parentScope model.ZTAPIWorkbenchParentScope
		if req.ParentTask != "" || req.ParentLimit != 0 {
			if !workbenchReplayUUID.MatchString(req.ParentTask) {
				rejectWorkbenchReserve(c, messages, "parent_task", "invalid_identifier")
				return
			}
			if req.ParentLimit < 1 || req.ParentLimit > model.MaxBalanceLedgerQuota {
				rejectWorkbenchReserve(c, messages, "parent_limit", "out_of_range")
				return
			}
			parentScope = model.ZTAPIWorkbenchParentScope{ID: req.ParentTask, LimitQuota: min(req.ParentLimit, limit)}
		}
		if err := model.CheckZTAPIClientTrial(key.UserId, key.WorkbenchOnly && !messages, req.Model, true); err != nil {
			writeWorkbenchReplayError(c, err)
			return
		}
		if req.Model != key.ModelLimits {
			c.Status(http.StatusForbidden)
			return
		}
		snapshot, err := middleware.LoadZTAPIWorkbenchPublication(c, req.Model)
		if err != nil {
			c.Status(http.StatusConflict)
			return
		}
		if messages {
			policy := service.ZTAPIWorkbenchPilotPolicies(c)
			valid := len(policy) == 1 && policy[0].PublicModel != "" && policy[0].PublicModel == req.Model
			if service.IsZTAPIWorkbenchOpusBeta(c) {
				valid = len(policy) == 0 && req.Model == model.ZTAPIWorkbenchOpusBetaModel
			} else if len(policy) == 0 {
				valid = service.ZTAPIWorkbenchNativeClaudeMessages(c.Request.Context(), snapshot) ||
					service.ZTAPIWorkbenchBridgedClaudeMessages(c.Request.Context(), snapshot)
			}
			if !valid || len(req.Legs) != 1 {
				c.Status(http.StatusForbidden)
				return
			}
		}
		price, err := common.Marshal(snapshot)
		if err != nil {
			c.Status(http.StatusInternalServerError)
			return
		}
		legs := make([]model.ZTAPIWorkbenchLeg, 0, len(req.Legs))
		imageCap, imagesEnabled := service.ZTAPIWorkbenchImageCapabilityForContext(c.Request.Context(), snapshot, format)
		if execution.ImageProbeBodySHA256 != "" {
			policy := service.ZTAPIWorkbenchPilotPolicies(c)
			if len(policy) != 1 || !policy[0].Native || policy[0].ProbeBodySHA256 != execution.ImageProbeBodySHA256 {
				c.Status(http.StatusForbidden)
				return
			}
		}
		imageLeg := false
		for i, leg := range req.Legs {
			bytes, output, hash := leg.Bytes, leg.Output, ""
			var native model.ZTAPIWorkbenchNativeBounds
			var quota int64
			if leg.Wire != "" && bytes == 0 && output == 0 {
				if messages {
					output, err = service.ZTAPIWorkbenchPinnedMessagesWireOutput(c, []byte(leg.Wire), snapshot)
				} else {
					output, err = service.ZTAPIWorkbenchPinnedResponsesWireOutput(c, []byte(leg.Wire), snapshot)
				}
				if err != nil && imagesEnabled && len(req.Legs) == 1 && (leg.Stage == "main" || leg.Stage == "child") {
					var authorized service.ZTAPIWorkbenchImageAuthorization
					authorized, err = service.ZTAPIWorkbenchAuthorizeImageWire([]byte(leg.Wire), snapshot, format, imageCap)
					if err == nil && execution.ImageProbeBodySHA256 != "" && (authorized.ImageCount != 1 || !execution.IsRC39VisionHD() && authorized.ImageDecodedBytes > 4096) {
						err = model.ErrZTAPISettlementInvalid
					}
					if err == nil && authorized.HasMessagesThinking && !service.ZTAPIWorkbenchMessagesThinkingAllowed(c, snapshot) {
						err = model.ErrZTAPISettlementInvalid
					}
					if err == nil {
						native, quota, imageLeg = authorized.ZTAPIWorkbenchNativeBounds, authorized.ReservedQuota, true
					}
				}
				if err != nil {
					writeWorkbenchReserveError(c, messages, err, "wire", "invalid_request")
					return
				}
				if !imageLeg {
					bytes, hash = len(leg.Wire), common.HashZTAPIKey(leg.Wire)
				}
			} else if messages || leg.Wire != "" || leg.Stage != "continuation" {
				rejectWorkbenchReserve(c, messages, "legs", "invalid_shape")
				return
			}
			if native.ImageInputTokens == 0 {
				if bytes < 1 || bytes > service.ZTAPIWorkbenchMaxWire {
					rejectWorkbenchReserve(c, messages, "wire", "out_of_range")
					return
				}
				outbound := min(service.ZTAPIWorkbenchMaxWire, 2*bytes+512)
				quota, err = service.ZTAPIWorkbenchQuote(snapshot, outbound, output)
				if err != nil {
					writeWorkbenchReserveError(c, messages, err, "quote", "invalid_request")
					return
				}
				native = model.ZTAPIWorkbenchNativeBounds{BodySHA256: hash, OutboundBytes: outbound, MaxOutput: output}
			}
			name := fmt.Sprintf("workbench-native-v1/%d/%s/%s/%d", key.UserId, req.Task, req.Request, i)
			hold := uuid.NewSHA1(uuid.NameSpaceOID, []byte(name)).String()
			native.Messages = messages
			legs = append(legs, model.ZTAPIWorkbenchLeg{Stage: leg.Stage,
				Native: &native,
				Settlement: model.ZTAPIRequestSettlement{OperationID: hold, RequestID: hold, UserID: key.UserId, TokenID: key.Id,
					PublicModel: req.Model, PriceSnapshotJSON: string(price), ReservedQuota: quota},
			})
		}
		if !imageLeg && len(raw) > textReserveLimit {
			c.Status(http.StatusRequestEntityTooLarge)
			return
		}
		rows, err := model.BeginZTAPIWorkbenchBatchWithParent(parentScope, req.Task, limit, legs, service.ZTAPIWorkbenchPilotPolicies(c)...)
		if err != nil {
			if errors.Is(err, model.ErrBalanceLedgerNegativeBalance) {
				c.Header("X-ZTAPI-Workbench-Error", "wallet-insufficient")
				c.Status(http.StatusPaymentRequired)
			} else if errors.Is(err, model.ErrInsufficientTokenQuota) {
				c.Header("X-ZTAPI-Workbench-Budget-Reason", "key-limit")
				if messages {
					c.Header("X-ZTAPI-Workbench-Error", "wallet-insufficient") // Legacy Messages key rotation.
				}
				c.Status(http.StatusPaymentRequired)
			} else if errors.Is(err, model.ErrZTAPIWorkbenchParentLimit) || errors.Is(err, model.ErrZTAPIWorkbenchParentBudget) {
				c.Header("X-ZTAPI-Workbench-Error", "task-limit")
				c.Header("X-ZTAPI-Workbench-Budget-Reason", "parent-limit")
				c.Status(http.StatusPaymentRequired)
			} else if errors.Is(err, model.ErrZTAPIWorkbenchTaskLimit) || errors.Is(err, model.ErrZTAPIWorkbenchBudget) {
				c.Header("X-ZTAPI-Workbench-Error", "task-limit")
				c.Status(http.StatusPaymentRequired)
			} else if execution.IsRC39VisionMetering() && errors.Is(err, model.ErrZTAPIWorkbenchPilotLimit) {
				c.Header("X-ZTAPI-Workbench-Error", "pilot-limit")
				c.Status(http.StatusConflict)
			} else if !messages && key.Status == common.TokenStatusExhausted {
				c.Status(http.StatusPaymentRequired)
			} else {
				writeWorkbenchReserveError(c, messages, err, "legs", "invalid_reservation")
			}
			return
		}
		holds := make([]gin.H, 0, len(rows))
		for _, row := range rows {
			holds = append(holds, gin.H{"id": row.OperationID, "stage": row.WorkbenchStage})
		}
		c.Header("Cache-Control", "no-store")
		if messages && service.ZTAPIWorkbenchMessagesStreamResumeEnabled() && len(rows) == 1 && rows[0].WorkbenchMessages {
			c.Header(workbenchResumeTokenHeader, workbenchMessagesResumeToken(&rows[0]))
		}
		c.JSON(http.StatusOK, gin.H{"holds": holds})
	}
}

func ReleaseZTAPIWorkbench(c *gin.Context) {
	key := workbenchNativeKey(c)
	if key == nil {
		return
	}
	var req struct {
		Task string `json:"task"`
		Hold string `json:"hold"`
	}
	if _, ok := readWorkbenchStreamReplay(c, &req, 8192); !ok {
		return
	}
	if !workbenchReplayUUID.MatchString(req.Task) || !workbenchReplayUUID.MatchString(req.Hold) {
		c.Status(http.StatusBadRequest)
		return
	}
	var row model.ZTAPIRequestSettlement
	if err := model.DB.Where("operation_id = ? AND workbench_task_id = ? AND user_id = ? AND token_id = ? AND workbench_outbound_max > 0", req.Hold, req.Task, key.UserId, key.Id).Take(&row).Error; err != nil {
		c.Status(http.StatusConflict)
		return
	}
	if _, err := model.ReleaseZTAPIRequestSettlement(req.Hold); err != nil {
		writeWorkbenchReplayError(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"released": true})
}
