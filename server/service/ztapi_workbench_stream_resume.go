package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-redis/redis/v8"
)

const (
	ZTAPIWorkbenchStreamProtocolResumable = "resumable-v1"
	ZTAPIWorkbenchStreamResumeCapability  = "readonly-v1"

	ZTAPIWorkbenchStreamTTL         = 300 * time.Second
	ZTAPIWorkbenchStreamMaxLifetime = 600 * time.Second
	ZTAPIWorkbenchStreamMaxFrames   = 65536
	ZTAPIWorkbenchStreamMaxBytes    = 16 * 1024 * 1024

	WorkbenchStreamStateRunning   = "running"
	WorkbenchStreamStateCompleted = "completed"
	WorkbenchStreamStateFailed    = "failed"
	WorkbenchStreamStateCancelled = "cancelled"
)

var (
	ErrWorkbenchStreamOverflow = errors.New("workbench resumable stream exceeded frame or byte bound")
	ErrWorkbenchStreamEvicted  = errors.New("workbench resumable stream frames evicted or non-contiguous")
)

func ZTAPIWorkbenchMessagesStreamResumeEnabled() bool {
	return common.CryptoSecret != "" && os.Getenv("ZTAPI_WORKBENCH_DISABLE_STREAM_RESUME") != "true"
}

type WorkbenchStreamFrame struct {
	Seq      int    `json:"seq"`
	Raw      string `json:"raw"`
	Terminal bool   `json:"terminal,omitempty"`
}

func (f WorkbenchStreamFrame) FormatSSE() []byte {
	return []byte(fmt.Sprintf("id: %d\n%s", f.Seq, f.Raw))
}

func (f WorkbenchStreamFrame) WireSize() int { return len(f.Raw) + 5 + len(strconv.Itoa(f.Seq)) }

type WorkbenchStreamSnapshot struct {
	Exists        bool
	State         string
	MaxSeq        int
	Frames        []WorkbenchStreamFrame
	Evicted       bool
	CancelFlagged bool
}

type WorkbenchStreamStore interface {
	InitStream(ctx context.Context, hold string, ttl time.Duration) error
	AppendFrame(ctx context.Context, hold string, frame WorkbenchStreamFrame, ttl time.Duration) error
	FinishStream(ctx context.Context, hold string, state string, ttl time.Duration) error
	ReadAfter(ctx context.Context, hold string, afterSeq int) (WorkbenchStreamSnapshot, error)
	RequestCancel(ctx context.Context, hold string, ttl time.Duration) error
	IsCancelRequested(ctx context.Context, hold string) (bool, error)
}

type memoryStreamRecord struct {
	state         string
	maxSeq        int
	totalBytes    int
	evicted       bool
	cancelFlagged bool
	frames        []WorkbenchStreamFrame
	expiresAt     time.Time
}

type MemoryWorkbenchStreamStore struct {
	mu      sync.Mutex
	now     func() time.Time
	records map[string]*memoryStreamRecord
}

func NewMemoryWorkbenchStreamStore(nowFn ...func() time.Time) *MemoryWorkbenchStreamStore {
	clock := time.Now
	if len(nowFn) > 0 && nowFn[0] != nil {
		clock = nowFn[0]
	}
	return &MemoryWorkbenchStreamStore{
		now:     clock,
		records: make(map[string]*memoryStreamRecord),
	}
}

func (m *MemoryWorkbenchStreamStore) getLiveLocked(hold string, now time.Time) *memoryStreamRecord {
	rec, ok := m.records[hold]
	if !ok {
		return nil
	}
	if !rec.expiresAt.IsZero() && !now.Before(rec.expiresAt) {
		delete(m.records, hold)
		return nil
	}
	return rec
}

func (m *MemoryWorkbenchStreamStore) EvictHold(hold string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.records, hold)
}

func (m *MemoryWorkbenchStreamStore) EvictFramesOnly(hold string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if rec := m.records[hold]; rec != nil {
		rec.frames = nil
		rec.evicted = true
	}
}

func (m *MemoryWorkbenchStreamStore) InitStream(_ context.Context, hold string, ttl time.Duration) error {
	if hold == "" || ttl <= 0 {
		return errors.New("invalid stream init parameters")
	}
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	cancel := false
	if existing := m.getLiveLocked(hold, now); existing != nil {
		cancel = existing.cancelFlagged
	}
	m.records[hold] = &memoryStreamRecord{
		state:         WorkbenchStreamStateRunning,
		cancelFlagged: cancel,
		expiresAt:     now.Add(ttl),
	}
	return nil
}

func (m *MemoryWorkbenchStreamStore) AppendFrame(_ context.Context, hold string, frame WorkbenchStreamFrame, ttl time.Duration) error {
	if hold == "" || frame.Seq < 1 || len(frame.Raw) == 0 || ttl <= 0 {
		return errors.New("invalid stream frame")
	}
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	rec := m.getLiveLocked(hold, now)
	if rec == nil || rec.evicted || frame.Seq != rec.maxSeq+1 {
		if rec != nil {
			rec.evicted = true
			rec.frames = nil
		}
		return ErrWorkbenchStreamEvicted
	}
	if frame.Seq > ZTAPIWorkbenchStreamMaxFrames || frame.WireSize() > ZTAPIWorkbenchStreamMaxBytes-rec.totalBytes {
		return ErrWorkbenchStreamOverflow
	}
	rec.frames = append(rec.frames, frame)
	rec.maxSeq = frame.Seq
	rec.totalBytes += frame.WireSize()
	if frame.Terminal {
		rec.state = WorkbenchStreamStateCompleted
	}
	rec.expiresAt = now.Add(ttl)
	return nil
}

func (m *MemoryWorkbenchStreamStore) FinishStream(_ context.Context, hold string, state string, ttl time.Duration) error {
	if hold == "" || ttl <= 0 {
		return nil
	}
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	rec := m.getLiveLocked(hold, now)
	if rec == nil {
		return nil
	}
	if rec.state == WorkbenchStreamStateCompleted && state != WorkbenchStreamStateCompleted {
		return nil
	}
	rec.state = state
	rec.expiresAt = now.Add(ttl)
	return nil
}

func (m *MemoryWorkbenchStreamStore) ReadAfter(_ context.Context, hold string, afterSeq int) (WorkbenchStreamSnapshot, error) {
	if hold == "" || afterSeq < 0 {
		return WorkbenchStreamSnapshot{}, errors.New("invalid subscribe cursor")
	}
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	rec := m.getLiveLocked(hold, now)
	if rec == nil {
		return WorkbenchStreamSnapshot{}, nil
	}
	snap := WorkbenchStreamSnapshot{
		Exists:        true,
		State:         rec.state,
		MaxSeq:        rec.maxSeq,
		Evicted:       rec.evicted,
		CancelFlagged: rec.cancelFlagged,
	}
	if rec.evicted || afterSeq > rec.maxSeq {
		if afterSeq > rec.maxSeq {
			snap.Evicted = true
		}
		return snap, nil
	}
	if afterSeq == rec.maxSeq {
		return snap, nil
	}
	if len(rec.frames) != rec.maxSeq {
		snap.Evicted = true
		return snap, nil
	}
	out := make([]WorkbenchStreamFrame, 0, rec.maxSeq-afterSeq)
	for i := afterSeq; i < len(rec.frames); i++ {
		wantSeq := i + 1
		if rec.frames[i].Seq != wantSeq {
			snap.Evicted = true
			snap.Frames = nil
			return snap, nil
		}
		out = append(out, rec.frames[i])
	}
	snap.Frames = out
	return snap, nil
}

func (m *MemoryWorkbenchStreamStore) RequestCancel(_ context.Context, hold string, ttl time.Duration) error {
	if hold == "" || ttl <= 0 {
		return errors.New("invalid cancel target")
	}
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	rec := m.getLiveLocked(hold, now)
	if rec == nil {
		m.records[hold] = &memoryStreamRecord{
			state:         WorkbenchStreamStateCancelled,
			cancelFlagged: true,
			expiresAt:     now.Add(ttl),
		}
		return nil
	}
	rec.cancelFlagged = true
	if rec.state == WorkbenchStreamStateRunning {
		rec.state = WorkbenchStreamStateCancelled
	}
	rec.expiresAt = now.Add(ttl)
	return nil
}

func (m *MemoryWorkbenchStreamStore) IsCancelRequested(_ context.Context, hold string) (bool, error) {
	now := m.now()
	m.mu.Lock()
	defer m.mu.Unlock()
	rec := m.getLiveLocked(hold, now)
	return rec != nil && rec.cancelFlagged, nil
}

type RedisWorkbenchStreamStore struct {
	rdb *redis.Client
}

func NewRedisWorkbenchStreamStore(rdb *redis.Client) *RedisWorkbenchStreamStore {
	return &RedisWorkbenchStreamStore{rdb: rdb}
}

func workbenchStreamRedisKeys(hold string) (metaKey, framesKey string) {
	// Shared hash tag keeps TxPipeline single-slot safe on Redis Cluster.
	prefix := "ztapi:wb:stream:v1:{" + hold + "}"
	return prefix + ":meta", prefix + ":frames"
}

func (s *RedisWorkbenchStreamStore) InitStream(ctx context.Context, hold string, ttl time.Duration) error {
	if s == nil || s.rdb == nil || hold == "" || ttl <= 0 {
		return errors.New("redis workbench stream store unavailable")
	}
	metaKey, framesKey := workbenchStreamRedisKeys(hold)
	pipe := s.rdb.TxPipeline()
	pipe.Del(ctx, framesKey)
	pipe.HSet(ctx, metaKey, "state", WorkbenchStreamStateRunning, "max_seq", 0, "bytes", 0, "evicted", 0)
	pipe.PExpire(ctx, metaKey, ttl)
	_, err := pipe.Exec(ctx)
	return err
}

func (s *RedisWorkbenchStreamStore) AppendFrame(ctx context.Context, hold string, frame WorkbenchStreamFrame, ttl time.Duration) error {
	if s == nil || s.rdb == nil || hold == "" || frame.Seq < 1 || len(frame.Raw) == 0 || ttl <= 0 {
		return errors.New("invalid redis stream frame")
	}
	if frame.Seq > ZTAPIWorkbenchStreamMaxFrames || frame.WireSize() > ZTAPIWorkbenchStreamMaxBytes {
		return ErrWorkbenchStreamOverflow
	}
	encoded, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	metaKey, framesKey := workbenchStreamRedisKeys(hold)
	pipe := s.rdb.TxPipeline()
	rpush := pipe.RPush(ctx, framesKey, string(encoded))
	bytesCmd := pipe.HIncrBy(ctx, metaKey, "bytes", int64(frame.WireSize()))
	if frame.Terminal {
		pipe.HSet(ctx, metaKey, "max_seq", frame.Seq, "state", WorkbenchStreamStateCompleted)
	} else {
		pipe.HSet(ctx, metaKey, "max_seq", frame.Seq)
	}
	pipe.PExpire(ctx, framesKey, ttl)
	pipe.PExpire(ctx, metaKey, ttl)
	if _, err := pipe.Exec(ctx); err != nil {
		return err
	}
	if bytesCmd.Val() > ZTAPIWorkbenchStreamMaxBytes {
		clean := s.rdb.TxPipeline()
		clean.Del(ctx, framesKey)
		clean.HSet(ctx, metaKey, "evicted", 1, "state", WorkbenchStreamStateFailed)
		clean.PExpire(ctx, metaKey, ttl)
		_, _ = clean.Exec(ctx)
		return ErrWorkbenchStreamOverflow
	}
	if rpush.Val() != int64(frame.Seq) {
		clean := s.rdb.TxPipeline()
		clean.Del(ctx, framesKey)
		clean.HSet(ctx, metaKey, "evicted", 1)
		clean.PExpire(ctx, metaKey, ttl)
		_, _ = clean.Exec(ctx)
		return ErrWorkbenchStreamEvicted
	}
	return nil
}

func (s *RedisWorkbenchStreamStore) FinishStream(ctx context.Context, hold string, state string, ttl time.Duration) error {
	if s == nil || s.rdb == nil || hold == "" || ttl <= 0 {
		return nil
	}
	metaKey, framesKey := workbenchStreamRedisKeys(hold)
	vals, err := s.rdb.HMGet(ctx, metaKey, "state").Result()
	if err != nil || len(vals) == 0 || vals[0] == nil {
		return err
	}
	if current, _ := vals[0].(string); current == WorkbenchStreamStateCompleted && state != WorkbenchStreamStateCompleted {
		return nil
	}
	pipe := s.rdb.TxPipeline()
	pipe.HSet(ctx, metaKey, "state", state)
	pipe.PExpire(ctx, metaKey, ttl)
	pipe.PExpire(ctx, framesKey, ttl)
	_, err = pipe.Exec(ctx)
	return err
}

func (s *RedisWorkbenchStreamStore) ReadAfter(ctx context.Context, hold string, afterSeq int) (WorkbenchStreamSnapshot, error) {
	if s == nil || s.rdb == nil || hold == "" || afterSeq < 0 {
		return WorkbenchStreamSnapshot{}, errors.New("invalid redis subscribe cursor")
	}
	metaKey, framesKey := workbenchStreamRedisKeys(hold)
	pipe := s.rdb.TxPipeline()
	metaCmd := pipe.HMGet(ctx, metaKey, "state", "max_seq", "evicted", "cancel")
	rangeCmd := pipe.LRange(ctx, framesKey, int64(afterSeq), -1)
	if _, err := pipe.Exec(ctx); err != nil && !errors.Is(err, redis.Nil) {
		return WorkbenchStreamSnapshot{}, err
	}
	meta := metaCmd.Val()
	if len(meta) < 4 || meta[0] == nil {
		return WorkbenchStreamSnapshot{}, nil
	}
	state, _ := meta[0].(string)
	if state == "" {
		return WorkbenchStreamSnapshot{}, nil
	}
	maxSeq, _ := strconv.Atoi(fmt.Sprint(meta[1]))
	evictedFlag := meta[2] != nil && fmt.Sprint(meta[2]) == "1"
	cancelFlag := meta[3] != nil && fmt.Sprint(meta[3]) == "1"
	snap := WorkbenchStreamSnapshot{
		Exists:        true,
		State:         state,
		MaxSeq:        maxSeq,
		Evicted:       evictedFlag,
		CancelFlagged: cancelFlag,
	}
	if evictedFlag || afterSeq > maxSeq {
		snap.Evicted = true
		return snap, nil
	}
	if afterSeq == maxSeq {
		return snap, nil
	}
	rawFrames := rangeCmd.Val()
	if len(rawFrames) != maxSeq-afterSeq {
		snap.Evicted = true
		return snap, nil
	}
	out := make([]WorkbenchStreamFrame, 0, len(rawFrames))
	for i, item := range rawFrames {
		var frame WorkbenchStreamFrame
		if err := json.Unmarshal([]byte(item), &frame); err != nil || frame.Seq != afterSeq+i+1 || len(frame.Raw) == 0 {
			snap.Evicted = true
			return snap, nil
		}
		out = append(out, frame)
	}
	snap.Frames = out
	return snap, nil
}

func (s *RedisWorkbenchStreamStore) RequestCancel(ctx context.Context, hold string, ttl time.Duration) error {
	if s == nil || s.rdb == nil || hold == "" || ttl <= 0 {
		return errors.New("invalid redis cancel target")
	}
	metaKey, framesKey := workbenchStreamRedisKeys(hold)
	vals, err := s.rdb.HMGet(ctx, metaKey, "state").Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return err
	}
	current := ""
	if len(vals) > 0 && vals[0] != nil {
		current, _ = vals[0].(string)
	}
	pipe := s.rdb.TxPipeline()
	if current == "" || current == WorkbenchStreamStateRunning {
		pipe.HSet(ctx, metaKey, "cancel", 1, "state", WorkbenchStreamStateCancelled)
	} else {
		pipe.HSet(ctx, metaKey, "cancel", 1)
	}
	pipe.PExpire(ctx, metaKey, ttl)
	pipe.PExpire(ctx, framesKey, ttl)
	_, err = pipe.Exec(ctx)
	return err
}

func (s *RedisWorkbenchStreamStore) IsCancelRequested(ctx context.Context, hold string) (bool, error) {
	if s == nil || s.rdb == nil || hold == "" {
		return false, nil
	}
	metaKey, _ := workbenchStreamRedisKeys(hold)
	vals, err := s.rdb.HMGet(ctx, metaKey, "cancel").Result()
	if err != nil || len(vals) == 0 || vals[0] == nil {
		return false, err
	}
	return fmt.Sprint(vals[0]) == "1", nil
}

var (
	defaultMemoryWorkbenchStreamStore = NewMemoryWorkbenchStreamStore()
	workbenchStreamStoreMu            sync.RWMutex
	workbenchStreamStoreOverride      WorkbenchStreamStore
	workbenchSubscribeHeartbeatNs     atomic.Int64
)

func init() {
	workbenchSubscribeHeartbeatNs.Store(int64(5 * time.Second))
}

func ActiveWorkbenchStreamStore() WorkbenchStreamStore {
	workbenchStreamStoreMu.RLock()
	override := workbenchStreamStoreOverride
	workbenchStreamStoreMu.RUnlock()
	if override != nil {
		return override
	}
	if common.RedisEnabled && common.RDB != nil {
		return NewRedisWorkbenchStreamStore(common.RDB)
	}
	return defaultMemoryWorkbenchStreamStore
}

func SetWorkbenchStreamStoreForTest(store WorkbenchStreamStore) (restore func()) {
	workbenchStreamStoreMu.Lock()
	prev := workbenchStreamStoreOverride
	workbenchStreamStoreOverride = store
	workbenchStreamStoreMu.Unlock()
	return func() {
		workbenchStreamStoreMu.Lock()
		workbenchStreamStoreOverride = prev
		workbenchStreamStoreMu.Unlock()
	}
}

func WorkbenchSubscribeHeartbeatInterval() time.Duration {
	ns := workbenchSubscribeHeartbeatNs.Load()
	if ns <= 0 {
		return 5 * time.Second
	}
	return time.Duration(ns)
}

func SetWorkbenchSubscribeHeartbeatForTest(d time.Duration) (restore func()) {
	prev := workbenchSubscribeHeartbeatNs.Swap(int64(d))
	return func() {
		workbenchSubscribeHeartbeatNs.Store(prev)
	}
}

type workbenchResumableCtxKey struct{}

type ZTAPIWorkbenchResumableExecution struct {
	mu          sync.Mutex
	userID      int
	tokenID     int
	task        string
	hold        string
	httpCtx     context.Context
	execCtx     context.Context
	cancelExec  context.CancelFunc
	stopHTTPSub func() bool
	dispatched  bool
	cancelled   bool
	finished    bool
}

var (
	workbenchExecMu        sync.Mutex
	workbenchActiveExecs   = make(map[string]*ZTAPIWorkbenchResumableExecution)
	workbenchStreamWaitMu  sync.Mutex
	workbenchStreamWaiters = make(map[string]chan struct{})
)

func NotifyWorkbenchStreamSubscribers(hold string) {
	if hold == "" {
		return
	}
	workbenchStreamWaitMu.Lock()
	ch, ok := workbenchStreamWaiters[hold]
	if ok {
		delete(workbenchStreamWaiters, hold)
		close(ch)
	}
	workbenchStreamWaitMu.Unlock()
}

func WaitWorkbenchStreamChange(ctx context.Context, hold string, poll time.Duration) bool {
	if poll <= 0 {
		poll = 100 * time.Millisecond
	}
	workbenchStreamWaitMu.Lock()
	ch, ok := workbenchStreamWaiters[hold]
	if !ok {
		ch = make(chan struct{})
		workbenchStreamWaiters[hold] = ch
	}
	workbenchStreamWaitMu.Unlock()

	timer := time.NewTimer(poll)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-ch:
		return true
	case <-timer.C:
		return true
	}
}

func StartZTAPIWorkbenchResumableExecution(httpCtx context.Context, userID, tokenID int, task, hold string) (*ZTAPIWorkbenchResumableExecution, context.Context) {
	workbenchExecMu.Lock()
	if workbenchActiveExecs[hold] != nil {
		workbenchExecMu.Unlock()
		return nil, nil
	}
	base := context.WithoutCancel(httpCtx)
	execCtx, cancelExec := context.WithTimeout(base, ZTAPIWorkbenchStreamMaxLifetime)
	exec := &ZTAPIWorkbenchResumableExecution{
		userID:     userID,
		tokenID:    tokenID,
		task:       task,
		hold:       hold,
		httpCtx:    httpCtx,
		cancelExec: cancelExec,
	}
	execCtx = context.WithValue(execCtx, workbenchResumableCtxKey{}, exec)
	exec.execCtx = execCtx

	exec.stopHTTPSub = context.AfterFunc(httpCtx, func() {
		exec.mu.Lock()
		shouldCancel := !exec.dispatched && !exec.finished
		exec.mu.Unlock()
		if shouldCancel {
			cancelExec()
		}
	})

	workbenchActiveExecs[hold] = exec
	workbenchExecMu.Unlock()

	go exec.watchRemoteCancel()
	return exec, execCtx
}

func (e *ZTAPIWorkbenchResumableExecution) watchRemoteCancel() {
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-e.execCtx.Done():
			return
		case <-ticker.C:
			store := ActiveWorkbenchStreamStore()
			ctx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
			flagged, err := store.IsCancelRequested(ctx, e.hold)
			cancel()
			if err == nil && flagged {
				e.Cancel()
				return
			}
		}
	}
}

func (e *ZTAPIWorkbenchResumableExecution) Cancel() {
	e.mu.Lock()
	e.cancelled = true
	e.mu.Unlock()
	e.cancelExec()
	NotifyWorkbenchStreamSubscribers(e.hold)
}

func (e *ZTAPIWorkbenchResumableExecution) IsCancelled() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.cancelled
}

func (e *ZTAPIWorkbenchResumableExecution) IsDispatched() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.dispatched
}

func (e *ZTAPIWorkbenchResumableExecution) Finish() {
	if e.stopHTTPSub != nil {
		e.stopHTTPSub()
	}
	e.mu.Lock()
	e.finished = true
	e.mu.Unlock()
	e.cancelExec()

	workbenchExecMu.Lock()
	if workbenchActiveExecs[e.hold] == e {
		delete(workbenchActiveExecs, e.hold)
	}
	workbenchExecMu.Unlock()
	NotifyWorkbenchStreamSubscribers(e.hold)
}

// CommitZTAPIWorkbenchResumableDispatch runs right before client.Do(req) after
// the billing attempt is claimed. If the caller already disconnected or
// cancelled prior to HTTP dispatch, it returns an error so the pre-send release
// path runs; otherwise it detaches execution from downstream TCP drops.
func CommitZTAPIWorkbenchResumableDispatch(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	exec, ok := ctx.Value(workbenchResumableCtxKey{}).(*ZTAPIWorkbenchResumableExecution)
	if !ok || exec == nil {
		return nil
	}
	store := ActiveWorkbenchStreamStore()
	checkCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	flagged, _ := store.IsCancelRequested(checkCtx, exec.hold)
	cancel()

	exec.mu.Lock()
	if flagged {
		exec.cancelled = true
	}
	if exec.cancelled {
		exec.mu.Unlock()
		exec.cancelExec()
		return context.Canceled
	}
	if err := exec.httpCtx.Err(); err != nil {
		exec.mu.Unlock()
		exec.cancelExec()
		return err
	}
	if err := exec.execCtx.Err(); err != nil {
		exec.mu.Unlock()
		return err
	}
	exec.dispatched = true
	exec.mu.Unlock()

	initCtx, initCancel := context.WithTimeout(context.Background(), 2*time.Second)
	err := store.InitStream(initCtx, exec.hold, ZTAPIWorkbenchStreamTTL)
	initCancel()
	if err != nil {
		common.SysError("failed to initialize workbench resumable stream store: " + err.Error())
	}
	NotifyWorkbenchStreamSubscribers(exec.hold)
	return nil
}

func HasActiveWorkbenchResumableExecution(hold string) bool {
	workbenchExecMu.Lock()
	_, ok := workbenchActiveExecs[hold]
	workbenchExecMu.Unlock()
	return ok
}

func IsWorkbenchResumableDispatched(hold string) bool {
	workbenchExecMu.Lock()
	exec := workbenchActiveExecs[hold]
	workbenchExecMu.Unlock()
	return exec != nil && exec.IsDispatched()
}

func CancelZTAPIWorkbenchResumableHold(ctx context.Context, userID, tokenID int, task, hold string) error {
	store := ActiveWorkbenchStreamStore()
	storeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	err := store.RequestCancel(storeCtx, hold, ZTAPIWorkbenchStreamTTL)
	cancel()

	workbenchExecMu.Lock()
	exec := workbenchActiveExecs[hold]
	workbenchExecMu.Unlock()
	if exec != nil && exec.userID == userID && exec.tokenID == tokenID && exec.task == task {
		exec.Cancel()
	} else {
		NotifyWorkbenchStreamSubscribers(hold)
	}
	return err
}

func CancelZTAPIWorkbenchStreamsByToken(userID, tokenID int) {
	if userID < 1 || tokenID < 1 {
		return
	}
	var targets []*ZTAPIWorkbenchResumableExecution
	workbenchExecMu.Lock()
	for _, exec := range workbenchActiveExecs {
		if exec.userID == userID && exec.tokenID == tokenID {
			targets = append(targets, exec)
		}
	}
	workbenchExecMu.Unlock()

	store := ActiveWorkbenchStreamStore()
	for _, exec := range targets {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = store.RequestCancel(ctx, exec.hold, ZTAPIWorkbenchStreamTTL)
		cancel()
		exec.Cancel()
	}
}
