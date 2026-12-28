package controller

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const workbenchResumableStreamProtocol = service.ZTAPIWorkbenchStreamProtocolResumable
const workbenchResumeTokenHeader = "X-ZTAPI-Workbench-Resume-Token"
const workbenchSSEHeartbeat = ": heartbeat\n\n"

func workbenchMessagesResumeToken(row *model.ZTAPIRequestSettlement) string {
	return common.GenerateHMAC(fmt.Sprintf("workbench/messages/resume/v1/%d/%d/%s/%s", row.UserID, row.TokenID, row.WorkbenchTaskID, row.OperationID))
}

type workbenchResumableStream struct {
	mu                 sync.Mutex
	writer             gin.ResponseWriter
	httpCtx            context.Context
	exec               *service.ZTAPIWorkbenchResumableExecution
	hold               string
	terminal           string
	resumeToken        string
	pending            []byte
	receipt            []byte
	scanned            int
	lineStart          int
	total              int
	seq                int
	started            bool
	clientDisconnected bool
	storeFailed        bool
	trialDelivery      bool
	publishedBytes     int
	invalid            bool
	closed             bool
	done               bool
	lastWrite          time.Time
	stopPing           context.CancelFunc
	pingDone           chan struct{}
}

func newWorkbenchResumableStream(w gin.ResponseWriter, httpCtx context.Context, exec *service.ZTAPIWorkbenchResumableExecution, hold, terminal, resumeToken string) *workbenchResumableStream {
	return &workbenchResumableStream{
		writer:      w,
		httpCtx:     httpCtx,
		exec:        exec,
		hold:        hold,
		terminal:    terminal,
		resumeToken: resumeToken,
	}
}

func (s *workbenchResumableStream) size() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.total
}

func (s *workbenchResumableStream) startHeartbeat() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.startHeartbeatLocked()
}

func (s *workbenchResumableStream) startHeartbeatLocked() {
	if s.pingDone != nil || s.closed || s.clientDisconnected {
		return
	}
	ctx, cancel := context.WithCancel(s.httpCtx)
	s.stopPing, s.pingDone = cancel, make(chan struct{})
	done := s.pingDone
	interval := service.WorkbenchSubscribeHeartbeatInterval()
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.mu.Lock()
				if ctx.Err() != nil || s.closed || s.invalid || s.clientDisconnected {
					s.mu.Unlock()
					return
				}
				if time.Since(s.lastWrite) >= interval {
					// Bound a blocked downstream write without ending supplier execution.
					controller := http.NewResponseController(s.writer)
					bounded := controller.SetWriteDeadline(time.Now().Add(2*time.Second)) == nil
					s.writeDownstreamBestEffort([]byte(workbenchSSEHeartbeat))
					if bounded {
						_ = controller.SetWriteDeadline(time.Time{})
					}
				}
				s.mu.Unlock()
			}
		}
	}()
}

func (s *workbenchResumableStream) stopHeartbeat() {
	s.mu.Lock()
	cancel, done := s.stopPing, s.pingDone
	s.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

func (s *workbenchResumableStream) consume(data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.invalid || len(data) > workbenchResponseLimit-s.total {
		s.invalid = true
		return errWorkbenchStream
	}
	s.total += len(data)
	s.pending = append(s.pending, data...)
	for s.scanned < len(s.pending) {
		next := bytes.IndexByte(s.pending[s.scanned:], '\n')
		if next < 0 {
			s.scanned = len(s.pending)
			break
		}
		end := s.scanned + next
		line := bytes.TrimSuffix(s.pending[s.lineStart:end], []byte("\r"))
		s.lineStart, s.scanned = end+1, end+1
		if len(line) != 0 {
			continue
		}
		if err := s.frame(s.pending[:end+1]); err != nil {
			s.invalid = true
			return err
		}
		s.pending = s.pending[end+1:]
		s.scanned, s.lineStart = 0, 0
	}
	if len(s.pending) == 0 {
		s.pending = nil
	}
	return nil
}

func (s *workbenchResumableStream) frame(raw []byte) error {
	var event string
	var data []byte
	for _, line := range bytes.Split(raw, []byte("\n")) {
		line = bytes.TrimSuffix(line, []byte("\r"))
		if len(line) == 0 || line[0] == ':' {
			continue
		}
		field, value, ok := bytes.Cut(line, []byte(":"))
		if !ok {
			return errWorkbenchStream
		}
		value = bytes.TrimPrefix(value, []byte(" "))
		switch string(field) {
		case "event":
			if event != "" || !workbenchEventName(string(value)) {
				return errWorkbenchStream
			}
			event = string(value)
		case "data":
			if data != nil {
				data = append(data, '\n')
			}
			data = append(data, value...)
		default:
			return errWorkbenchStream
		}
	}
	if event == "" && len(data) == 0 {
		return nil // Never commit HTTP 200 on a keepalive before supplier admission.
	}
	if event == "" && string(data) == "[DONE]" && s.receipt != nil && !s.done {
		s.done = true
		return nil
	}
	var envelope struct {
		Type     string          `json:"type"`
		Response json.RawMessage `json:"response"`
	}
	if event == "" || s.receipt != nil || common.Unmarshal(data, &envelope) != nil || envelope.Type != event {
		return errWorkbenchStream
	}
	terminal, valid := workbenchStreamTerminal(event, s.terminal, envelope.Response)
	if !valid {
		return errWorkbenchStream
	}
	if terminal {
		// Hold back the terminal event until MySQL settlement is confirmed in finish().
		s.receipt = append([]byte(nil), raw...)
		return nil
	}
	return s.publishFrame(raw, false)
}

func (s *workbenchResumableStream) publishFrame(raw []byte, terminal bool) error {
	s.seq++
	if s.seq > service.ZTAPIWorkbenchStreamMaxFrames {
		return errWorkbenchStream
	}
	frame := service.WorkbenchStreamFrame{
		Seq:      s.seq,
		Raw:      string(raw),
		Terminal: terminal,
	}
	if frame.WireSize() > workbenchResponseLimit-s.publishedBytes {
		return errWorkbenchStream
	}
	s.publishedBytes += frame.WireSize()
	if !s.storeFailed {
		store := service.ActiveWorkbenchStreamStore()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		err := store.AppendFrame(ctx, s.hold, frame, service.ZTAPIWorkbenchStreamTTL)
		cancel()
		if errors.Is(err, service.ErrWorkbenchStreamOverflow) {
			return errWorkbenchStream
		}
		if err != nil {
			// Cache eviction or transient Redis blip must not abort upstream
			// settlement; subscribers will fall back to MySQL settlement state.
			s.storeFailed = true
		} else {
			service.NotifyWorkbenchStreamSubscribers(s.hold)
		}
	}
	if !terminal {
		s.startHeartbeatLocked() // A validated model event is also proof of admission.
	}
	s.writeDownstreamBestEffort(frame.FormatSSE())
	return nil
}

func (s *workbenchResumableStream) writeDownstreamBestEffort(formatted []byte) {
	if s.clientDisconnected || s.httpCtx.Err() != nil {
		s.clientDisconnected = true
		return
	}
	if !s.started {
		h := s.writer.Header()
		h.Del("Content-Length")
		h.Set("Content-Type", "text/event-stream")
		h.Set("Cache-Control", "no-store")
		h.Set("X-Accel-Buffering", "no")
		h.Set("X-ZTAPI-Budget-Hold", s.hold)
		h.Set(workbenchStreamHeader, workbenchResumableStreamProtocol)
		if s.resumeToken != "" {
			h.Set(workbenchResumeTokenHeader, s.resumeToken)
		}
		s.writer.WriteHeader(http.StatusOK)
		s.started = true
	}
	if n, err := s.writer.Write(formatted); err != nil || n != len(formatted) {
		s.clientDisconnected = true
		return
	}
	if !s.trialDelivery {
		s.writer.Flush()
	} else if !flushWorkbenchWrite(s.writer) {
		s.clientDisconnected = true
		return
	}
	s.lastWrite = time.Now()
}

// A committed charge is not proof of delivery. Keep the HTTP disposition
// separate from the two paths that can actually deliver the terminal.
type workbenchDelivery struct {
	verified bool
	written  bool
	cached   bool
}

func (s *workbenchResumableStream) finish(settled func() bool, trial bool) workbenchDelivery {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return workbenchDelivery{}
	}
	s.closed = true
	s.trialDelivery = trial

	store := service.ActiveWorkbenchStreamStore()
	markEnd := func(state string) {
		if s.exec != nil && s.exec.IsDispatched() {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = store.FinishStream(ctx, s.hold, state, service.ZTAPIWorkbenchStreamTTL)
			cancel()
			service.NotifyWorkbenchStreamSubscribers(s.hold)
		}
	}

	if s.invalid || s.receipt == nil || len(bytes.TrimSpace(s.pending)) != 0 || !settled() {
		state := service.WorkbenchStreamStateFailed
		if s.exec != nil && s.exec.IsCancelled() {
			state = service.WorkbenchStreamStateCancelled
		}
		markEnd(state)
		return workbenchDelivery{}
	}
	if err := s.publishFrame(s.receipt, true); err != nil {
		markEnd(service.WorkbenchStreamStateFailed)
		return workbenchDelivery{}
	}
	if s.trialDelivery && s.storeFailed {
		// A partial stream must not advertise a replayable terminal.
		markEnd(service.WorkbenchStreamStateFailed)
	} else {
		markEnd(service.WorkbenchStreamStateCompleted)
	}
	return workbenchDelivery{
		verified: true,
		written:  !s.clientDisconnected && s.httpCtx.Err() == nil,
		cached:   !s.storeFailed,
	}
}

type workbenchStreamBinding struct {
	Task        string `json:"task"`
	Hold        string `json:"hold"`
	ResumeToken string `json:"resume_token"`
}

type workbenchSubscribeRequest struct {
	workbenchStreamBinding
	AfterSeq int `json:"after_seq"`
}

func loadOwnedWorkbenchSettlement(ctx context.Context, userID, tokenID int, task, hold string, messages bool) (*model.ZTAPIRequestSettlement, error) {
	if model.DB == nil {
		return nil, errors.New("database unavailable")
	}
	var row model.ZTAPIRequestSettlement
	err := model.DB.WithContext(ctx).Where(
		"operation_id = ? AND workbench_task_id = ? AND user_id = ? AND token_id = ? AND workbench_outbound_max > 0 AND workbench_messages = ?",
		hold, task, userID, tokenID, messages,
	).Take(&row).Error
	if err != nil {
		return nil, err
	}
	return &row, nil
}

func (b workbenchStreamBinding) authorizedSettlement(c *gin.Context, key *model.Token, messages, allowFence bool) (*model.ZTAPIRequestSettlement, bool) {
	if !workbenchReplayUUID.MatchString(b.Task) || !workbenchReplayUUID.MatchString(b.Hold) || (!messages && b.ResumeToken != "") {
		c.Status(http.StatusBadRequest)
		return nil, false
	}
	row, err := loadOwnedWorkbenchSettlement(c.Request.Context(), key.UserId, key.Id, b.Task, b.Hold, messages)
	fused := c.GetHeader(WorkbenchFusedHeader) == WorkbenchFusedCapability
	version, versionOK := fusedSingleHeader(c, WorkbenchFusedHeader, true)
	proof, proofOK := fusedSingleHeader(c, "X-ZTAPI-Workbench-Proof", true)
	if err != nil && allowFence && c.GetBool(WorkbenchFusedControlFenceKey) && versionOK && version == WorkbenchFusedCapability &&
		proofOK && validWorkbenchFusedProof(proof) && b.Hold[14] == '5' && bytes.IndexByte([]byte("89ab"), b.Hold[19]) >= 0 &&
		(!messages || subtle.ConstantTimeCompare([]byte(b.ResumeToken), []byte(proof)) == 1) &&
		c.Request.URL.RawQuery == "" && !c.Request.URL.ForceQuery {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			c.Status(http.StatusServiceUnavailable)
			return nil, false
		}
		fenced, fenceErr := model.FenceZTAPIWorkbenchUndispatched(c.Request.Context(), key, b.Task, b.Hold, proof, messages)
		if fenceErr != nil {
			c.Status(http.StatusServiceUnavailable)
			return nil, false
		}
		if fenced {
			return nil, true
		}
		// Admission may have won while the control request inserted the fence.
		row, err = loadOwnedWorkbenchSettlement(c.Request.Context(), key.UserId, key.Id, b.Task, b.Hold, messages)
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			c.Status(http.StatusServiceUnavailable)
			return nil, false
		}
	}
	if err != nil || fused && !workbenchFusedProofMatches(c, row, c.GetHeader("X-ZTAPI-Workbench-Proof")) ||
		!fused && messages && (len(b.ResumeToken) != 64 || common.CryptoSecret == "" ||
			subtle.ConstantTimeCompare([]byte(b.ResumeToken), []byte(workbenchMessagesResumeToken(row))) != 1) {
		c.Status(http.StatusNotFound)
		return nil, false
	}
	return row, false
}

func writeWorkbenchFramesExpired(c *gin.Context, row *model.ZTAPIRequestSettlement) {
	c.Header("Cache-Control", "no-store")
	c.Header("X-ZTAPI-Budget-Hold", row.OperationID)
	c.Header("X-ZTAPI-Workbench-Settlement", row.Status)
	if row.Dispatched {
		c.Header("X-ZTAPI-Workbench-Dispatched", "true")
	} else {
		c.Header("X-ZTAPI-Workbench-Dispatched", "false")
	}
	c.Header("X-ZTAPI-Workbench-Frames", "expired")
	if c.GetHeader(WorkbenchFusedHeader) == WorkbenchFusedCapability && row.Status == model.ZTAPISettlementPending &&
		row.Dispatched && row.MissingDimensionsJSON == model.ZTAPIMissingUpstreamBillingUnconfirmed {
		if model.ZTAPIWorkbenchRecoveryEligible(c.Request.Context(), *row) {
			c.Header("X-ZTAPI-Workbench-Recovery", "pending-ended")
			c.Header("X-ZTAPI-Workbench-Reserved-Quota", strconv.FormatInt(row.ReservedQuota, 10))
		}
	}
	c.JSON(http.StatusGone, gin.H{
		"status":         row.Status,
		"dispatched":     row.Dispatched,
		"frames_expired": true,
		"charged_quota":  row.ChargedQuota,
		"reserved_quota": row.ReservedQuota,
	})
}

// Subscribe replays cached frames or reports the authoritative disposition.
// The only write is an authenticated single-v1 fence for an absent hold.
func SubscribeZTAPIWorkbenchResponses(c *gin.Context) {
	subscribeZTAPIWorkbenchStream(c, false)
}

func SubscribeZTAPIWorkbenchMessages(c *gin.Context) {
	subscribeZTAPIWorkbenchStream(c, true)
}

func subscribeZTAPIWorkbenchStream(c *gin.Context, messages bool) {
	key := workbenchNativeKey(c)
	if key == nil {
		return
	}
	var req workbenchSubscribeRequest
	if _, ok := readWorkbenchStreamReplay(c, &req, 8192); !ok {
		return
	}
	if req.AfterSeq < 0 || req.AfterSeq > service.ZTAPIWorkbenchStreamMaxFrames {
		c.Status(http.StatusBadRequest)
		return
	}
	row, fenced := req.authorizedSettlement(c, key, messages, req.AfterSeq == 0)
	if fenced || row != nil && row.Status == model.ZTAPISettlementReleased {
		writeWorkbenchReleased(c, req.Hold)
		return
	}
	if row == nil {
		return
	}

	store := service.ActiveWorkbenchStreamStore()
	snap, err := store.ReadAfter(c.Request.Context(), req.Hold, req.AfterSeq)
	if err != nil {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	for !snap.Exists && service.HasActiveWorkbenchResumableExecution(req.Hold) {
		if !service.WaitWorkbenchStreamChange(c.Request.Context(), req.Hold, 50*time.Millisecond) {
			return
		}
		snap, err = store.ReadAfter(c.Request.Context(), req.Hold, req.AfterSeq)
		if err != nil {
			c.Status(http.StatusServiceUnavailable)
			return
		}
	}
	if !snap.Exists {
		if latest, latestErr := loadOwnedWorkbenchSettlement(c.Request.Context(), key.UserId, key.Id, req.Task, req.Hold, messages); latestErr == nil {
			row = latest
		}
		if row.Status == model.ZTAPISettlementReleased || !row.Dispatched {
			c.Header("Cache-Control", "no-store")
			c.Header("X-ZTAPI-Budget-Hold", row.OperationID)
			c.Header("X-ZTAPI-Workbench-Settlement", row.Status)
			c.Header("X-ZTAPI-Workbench-Dispatched", "false")
			c.JSON(http.StatusConflict, gin.H{"status": row.Status, "dispatched": false})
			return
		}
		writeWorkbenchFramesExpired(c, row)
		return
	}
	if snap.Evicted {
		if latest, latestErr := loadOwnedWorkbenchSettlement(c.Request.Context(), key.UserId, key.Id, req.Task, req.Hold, messages); latestErr == nil {
			row = latest
		}
		writeWorkbenchFramesExpired(c, row)
		return
	}
	if snap.State == service.WorkbenchStreamStateFailed {
		latest, latestErr := loadOwnedWorkbenchSettlement(c.Request.Context(), key.UserId, key.Id, req.Task, req.Hold, messages)
		if latestErr != nil || !latest.Dispatched {
			// Do not publish an unverified disposition or replay failed frames.
			c.Status(http.StatusServiceUnavailable)
			return
		}
		writeWorkbenchFramesExpired(c, latest)
		return
	}

	h := c.Writer.Header()
	h.Del("Content-Length")
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	h.Set("X-ZTAPI-Budget-Hold", req.Hold)
	h.Set(workbenchStreamHeader, workbenchResumableStreamProtocol)
	c.Writer.WriteHeader(http.StatusOK)
	c.Writer.Flush()

	cursor := req.AfterSeq
	lastWrite := time.Now()
	writeFrames := func(frames []service.WorkbenchStreamFrame) (reachedTerminal bool, writeOK bool) {
		for _, frame := range frames {
			if frame.Seq != cursor+1 {
				return false, false
			}
			payload := frame.FormatSSE()
			if n, wErr := c.Writer.Write(payload); wErr != nil || n != len(payload) {
				return false, false
			}
			c.Writer.Flush()
			lastWrite = time.Now()
			cursor = frame.Seq
			if frame.Terminal {
				return true, true
			}
		}
		return false, true
	}

	if terminal, ok := writeFrames(snap.Frames); !ok || terminal || snap.State != service.WorkbenchStreamStateRunning {
		return
	}

	interval := service.WorkbenchSubscribeHeartbeatInterval()
	ctx := c.Request.Context()
	for {
		if remaining := time.Until(lastWrite.Add(interval)); remaining <= 0 {
			if ctx.Err() != nil {
				return
			}
			if n, wErr := c.Writer.WriteString(workbenchSSEHeartbeat); wErr != nil || n != len(workbenchSSEHeartbeat) {
				return
			}
			c.Writer.Flush()
			lastWrite = time.Now()
		} else if !service.WaitWorkbenchStreamChange(ctx, req.Hold, min(100*time.Millisecond, remaining)) {
			return
		}

		next, readErr := store.ReadAfter(ctx, req.Hold, cursor)
		if readErr != nil || !next.Exists || next.Evicted || next.State == service.WorkbenchStreamStateFailed {
			// An already committed SSE response cannot change to HTTP 410.
			// End it without a success terminal; the next subscribe returns 410.
			return
		}
		if terminal, ok := writeFrames(next.Frames); !ok || terminal || next.State != service.WorkbenchStreamStateRunning {
			return
		}
	}
}

func writeWorkbenchReleased(c *gin.Context, hold string) {
	c.Header("Cache-Control", "no-store")
	c.Header("X-ZTAPI-Budget-Hold", hold)
	c.Header("X-ZTAPI-Workbench-Settlement", model.ZTAPISettlementReleased)
	c.Header("X-ZTAPI-Workbench-Dispatched", "false")
	c.JSON(http.StatusConflict, gin.H{"status": model.ZTAPISettlementReleased, "dispatched": false})
}

func CancelZTAPIWorkbenchResponses(c *gin.Context) {
	cancelZTAPIWorkbenchStream(c, false)
}

func CancelZTAPIWorkbenchMessages(c *gin.Context) {
	cancelZTAPIWorkbenchStream(c, true)
}

func cancelZTAPIWorkbenchStream(c *gin.Context, messages bool) {
	key := workbenchNativeKey(c)
	if key == nil {
		return
	}
	var req workbenchStreamBinding
	if _, ok := readWorkbenchStreamReplay(c, &req, 8192); !ok {
		return
	}
	row, fenced := req.authorizedSettlement(c, key, messages, true)
	if fenced {
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusOK, gin.H{"cancelled": true, "cancel_state": "stopped",
			"status": model.ZTAPISettlementReleased, "dispatched": false})
		return
	}
	if row == nil {
		return
	}
	cancelErr := service.CancelZTAPIWorkbenchResumableHold(c.Request.Context(), key.UserId, key.Id, req.Task, req.Hold)
	if !row.Dispatched && row.Status == model.ZTAPISettlementReserved && !service.IsWorkbenchResumableDispatched(req.Hold) {
		if released, relErr := model.ReleaseZTAPIRequestSettlement(req.Hold); relErr == nil && released != nil {
			row = released
		}
	}
	if latest, latestErr := loadOwnedWorkbenchSettlement(c.Request.Context(), key.UserId, key.Id, req.Task, req.Hold, messages); latestErr == nil {
		row = latest
	}
	isTerminal := row.Status == model.ZTAPISettlementSettled || row.Status == model.ZTAPISettlementReleased
	c.Header("Cache-Control", "no-store")
	if cancelErr != nil && !isTerminal {
		c.JSON(http.StatusServiceUnavailable, gin.H{
			"cancelled":    false,
			"cancel_state": "unconfirmed",
			"status":       row.Status,
			"dispatched":   row.Dispatched,
		})
		return
	}
	cancelState := "cancel_requested"
	if isTerminal {
		cancelState = "stopped"
	}
	c.JSON(http.StatusOK, gin.H{
		"cancelled":    true,
		"cancel_state": cancelState,
		"status":       row.Status,
		"dispatched":   row.Dispatched,
	})
}
