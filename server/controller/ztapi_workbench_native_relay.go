package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

// RelayZTAPIWorkbench is an opt-in entry for an authenticated, distributed
// Responses route. The existing public router does not register this handler.
func RelayZTAPIWorkbench(c *gin.Context) {
	relayZTAPIWorkbench(c, "/v1/responses", types.RelayFormatOpenAIResponses, "response.completed")
}

func RelayZTAPIWorkbenchMessages(c *gin.Context) {
	relayZTAPIWorkbench(c, "/v1/messages", types.RelayFormatClaude, "message_stop")
}

func relayZTAPIWorkbench(c *gin.Context, path string, format types.RelayFormat, terminal string) {
	if c.Request.Method != http.MethodPost || c.Request.URL.Path != path || c.GetInt("id") < 1 || c.GetInt("token_id") < 1 ||
		len(c.Request.Header.Values("X-ZTAPI-Task")) != 1 || len(c.Request.Header.Values("X-ZTAPI-Hold")) != 1 {
		c.Status(http.StatusBadRequest)
		return
	}
	task, hold := c.GetHeader("X-ZTAPI-Task"), c.GetHeader("X-ZTAPI-Hold")
	if !workbenchReplayUUID.MatchString(task) || !workbenchReplayUUID.MatchString(hold) {
		c.Status(http.StatusBadRequest)
		return
	}
	if format == types.RelayFormatClaude {
		service.BindZTAPIWorkbenchMessagesHold(c, task, hold)
	} else {
		service.BindZTAPIWorkbenchRelayHold(c, task, hold)
	}
	if err := service.PreflightZTAPIWorkbenchRelay(c, format); err != nil {
		c.Status(err.StatusCode)
		return
	}
	httpCtx := c.Request.Context()
	outer := c.Writer
	buffer := &workbenchNativeResponse{ResponseWriter: outer, header: make(http.Header), status: http.StatusOK}
	optIn := c.Request.Header.Values(workbenchStreamHeader)
	c.Request.Header.Del(workbenchStreamHeader)
	c.Request.Header.Del(workbenchResumeTokenHeader)
	if format == types.RelayFormatClaude && len(optIn) > 1 {
		c.Status(http.StatusBadRequest)
		return
	}
	var resumableExec *service.ZTAPIWorkbenchResumableExecution
	if len(optIn) == 1 {
		switch {
		case optIn[0] == workbenchStreamProtocol:
			buffer.stream = newWorkbenchProvisionalStream(outer, httpCtx, hold, terminal)
		case optIn[0] == workbenchResumableStreamProtocol:
			var resumeToken string
			if format == types.RelayFormatClaude {
				if !service.ZTAPIWorkbenchMessagesStreamResumeEnabled() {
					c.Status(http.StatusServiceUnavailable)
					return
				}
				row, err := loadOwnedWorkbenchSettlement(httpCtx, c.GetInt("id"), c.GetInt("token_id"), task, hold, true)
				if err != nil || row.Dispatched || row.Status != model.ZTAPISettlementReserved {
					c.Status(http.StatusConflict)
					return
				}
				resumeToken = workbenchMessagesResumeToken(row)
				if proof := c.GetString(workbenchFusedTokenKey); proof != "" {
					resumeToken = proof
				}
			}
			var execCtx context.Context
			resumableExec, execCtx = service.StartZTAPIWorkbenchResumableExecution(httpCtx, c.GetInt("id"), c.GetInt("token_id"), task, hold)
			if resumableExec == nil {
				c.Status(http.StatusConflict)
				return
			}
			defer resumableExec.Finish()
			c.Request = c.Request.WithContext(execCtx)
			buffer.resumable = newWorkbenchResumableStream(outer, httpCtx, resumableExec, hold, terminal, resumeToken)
			defer buffer.resumable.stopHeartbeat()
		}
	}
	c.Writer = buffer
	c.Request = c.Request.WithContext(service.WithZTAPIWorkbenchUpstreamError(c.Request.Context()))
	defer func() { c.Writer = outer }()
	Relay(c, format)
	c.Writer = outer
	supplierStatus, metadata := service.ZTAPIWorkbenchUpstreamError(c.Request.Context())
	if supplierStatus != 0 {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 2*time.Second)
		err := model.RecordZTAPIWorkbenchUpstreamError(ctx, task, hold, c.GetInt("id"), c.GetInt("token_id"), supplierStatus, metadata)
		cancel()
		if err != nil {
			logger.LogError(c, "workbench upstream diagnostic write failed")
		}
	}
	settled := func() bool {
		var row model.ZTAPIRequestSettlement
		baseCtx := c.Request.Context()
		if buffer.resumable != nil {
			baseCtx = context.WithoutCancel(baseCtx)
		}
		ctx, cancel := context.WithTimeout(baseCtx, 3*time.Second)
		defer cancel()
		return model.DB != nil && model.DB.WithContext(ctx).Where("operation_id = ? AND workbench_task_id = ? AND user_id = ? AND token_id = ?",
			hold, task, c.GetInt("id"), c.GetInt("token_id")).Take(&row).Error == nil &&
			row.Status == model.ZTAPISettlementSettled && row.Dispatched && row.FinalAttempt == 1
	}
	if buffer.stream != nil {
		verified := buffer.stream.finish(settled)
		if verified || outer.Written() || httpCtx.Err() != nil {
			return // HTTP already started. An unverified stream intentionally ends without a terminal event.
		}
	}
	if buffer.resumable != nil {
		verified := buffer.resumable.finish(settled)
		failureStatus := supplierStatus
		if failureStatus == 0 {
			failureStatus = buffer.status
		}
		temporary := failureStatus == http.StatusOK || failureStatus == http.StatusRequestTimeout ||
			(failureStatus >= 500 && failureStatus <= 599)
		if temporary && !verified && c.GetString(workbenchFusedTokenKey) != "" && !buffer.resumable.invalid &&
			buffer.resumable.receipt == nil && !resumableExec.IsCancelled() && resumableExec.IsDispatched() {
			markWorkbenchFusedFault(c, task, hold, format == types.RelayFormatClaude)
		}
		if verified || outer.Written() || httpCtx.Err() != nil {
			return
		}
	}
	c.Header("Cache-Control", "no-store")
	if buffer.header.Get("X-ZTAPI-Workbench-Error") == "pilot-limit" {
		c.Header("X-ZTAPI-Workbench-Error", "pilot-limit")
		c.Status(http.StatusTooManyRequests)
		return
	}
	if buffer.status >= 400 && !buffer.overflow {
		if buffer.status == http.StatusServiceUnavailable && service.ZTAPIWorkbenchRouteReleased(c, hold) {
			c.Header("X-ZTAPI-Budget-Hold", hold)
			c.Header("X-ZTAPI-Workbench-Dispatched", "false")
			c.Header("X-ZTAPI-Workbench-Error", "route-unavailable")
		} else if workbenchSupplierRejected(supplierStatus) ||
			(workbenchSupplierRejected(buffer.status) && workbenchDispatchConfirmed(c, task, hold, format, resumableExec)) {
			c.Header("X-ZTAPI-Budget-Hold", hold)
			c.Header("X-ZTAPI-Workbench-Dispatched", "true")
			c.Header("X-ZTAPI-Workbench-Error", "upstream-rejected")
			c.Status(http.StatusServiceUnavailable)
			return
		}
		c.Status(buffer.status)
		return
	}
	if buffer.stream != nil || buffer.resumable != nil || buffer.overflow || !strings.HasPrefix(buffer.header.Get("Content-Type"), "text/event-stream") ||
		!workbenchBufferedTerminal(buffer.body.Bytes(), terminal) || !settled() {
		c.Status(http.StatusBadGateway)
		return
	}
	c.Header("X-ZTAPI-Budget-Hold", hold)
	c.Data(http.StatusOK, "text/event-stream", buffer.body.Bytes())
}

func workbenchSupplierRejected(status int) bool {
	return status == http.StatusUnauthorized || status == http.StatusPaymentRequired || status == http.StatusForbidden
}

// A relay-local refusal alone is not evidence of an upstream attempt.
func workbenchDispatchConfirmed(c *gin.Context, task, hold string, format types.RelayFormat, exec *service.ZTAPIWorkbenchResumableExecution) bool {
	if exec != nil && exec.IsDispatched() {
		return true
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
	defer cancel()
	row, err := loadOwnedWorkbenchSettlement(ctx, c.GetInt("id"), c.GetInt("token_id"), task, hold, format == types.RelayFormatClaude)
	return err == nil && row.Dispatched
}

func workbenchBufferedTerminal(body []byte, expected string) bool {
	if bytes.Contains(body, []byte("event: "+expected+"\n")) {
		return true
	}
	for _, frame := range bytes.Split(body, []byte("\n\n")) {
		raw, ok := bytes.CutPrefix(frame, []byte("event: response.incomplete\ndata: "))
		if !ok {
			continue
		}
		var event struct {
			Type     string          `json:"type"`
			Response json.RawMessage `json:"response"`
		}
		if json.Unmarshal(raw, &event) == nil && event.Type == "response.incomplete" {
			terminal, _ := workbenchStreamTerminal(event.Type, expected, event.Response)
			return terminal
		}
	}
	return false
}

type workbenchNativeResponse struct {
	gin.ResponseWriter
	header    http.Header
	body      bytes.Buffer
	status    int
	written   bool
	overflow  bool
	stream    *workbenchProvisionalStream
	resumable *workbenchResumableStream
}

func (w *workbenchNativeResponse) Header() http.Header { return w.header }
func (w *workbenchNativeResponse) Status() int         { return w.status }
func (w *workbenchNativeResponse) Written() bool       { return w.written }
func (w *workbenchNativeResponse) Size() int {
	if !w.written {
		return -1
	}
	if w.stream != nil {
		return w.stream.size() + w.body.Len()
	}
	if w.resumable != nil {
		return w.resumable.size() + w.body.Len()
	}
	return w.body.Len()
}
func (w *workbenchNativeResponse) WriteHeader(status int) {
	if !w.written && status > 0 {
		w.status = status
	}
}
func (w *workbenchNativeResponse) WriteHeaderNow() { w.written = true }
func (w *workbenchNativeResponse) Flush()          { w.WriteHeaderNow() }

func (w *workbenchNativeResponse) OwnsSSEHeartbeat() bool { return w.resumable != nil }

func (w *workbenchNativeResponse) StartAdmittedSSEHeartbeat() {
	if w.resumable != nil {
		w.resumable.startHeartbeat()
	}
}

func (w *workbenchNativeResponse) Write(p []byte) (int, error) {
	w.WriteHeaderNow()
	if w.stream != nil && w.status == http.StatusOK {
		if kind, _, err := mime.ParseMediaType(w.header.Get("Content-Type")); err == nil && kind == "text/event-stream" {
			if err := w.stream.consume(p); err != nil {
				return 0, err
			}
			return len(p), nil
		}
	}
	if w.resumable != nil && w.status == http.StatusOK {
		if kind, _, err := mime.ParseMediaType(w.header.Get("Content-Type")); err == nil && kind == "text/event-stream" {
			if err := w.resumable.consume(p); err != nil {
				return 0, err
			}
			return len(p), nil
		}
	}
	if w.overflow || len(p) > workbenchResponseLimit-w.body.Len() {
		w.overflow = true
		return 0, errors.New("workbench response exceeds buffer limit")
	}
	return w.body.Write(p)
}
func (w *workbenchNativeResponse) WriteString(s string) (int, error) { return w.Write([]byte(s)) }
