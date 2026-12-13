package service

import (
	"context"
	"encoding/json"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	ztapiUSDTReferralHeartbeat = "usdt-v1"
	ztapiCNYReferralHeartbeat  = "cny-v1"
)

type ZTAPIReferralWorkerStatus struct {
	Enabled       bool   `json:"enabled"`
	Running       bool   `json:"running"`
	LastHeartbeat int64  `json:"last_heartbeat"`
	LastSuccess   int64  `json:"last_success"`
	LastError     string `json:"last_error,omitempty"`
	LastScanned   int    `json:"last_scanned"`
	LastCreated   int    `json:"last_created"`
}

func (s ZTAPIReferralWorkerStatus) Ready(at time.Time) bool {
	cutoff, now := at.Add(-2*time.Minute).Unix(), at.Unix()
	return s.Enabled && s.Running && s.LastError == "" && s.LastSuccess >= cutoff && s.LastSuccess <= now && s.LastHeartbeat >= cutoff && s.LastHeartbeat <= now
}

func ZTAPIReferralWorkerReady(at time.Time) bool {
	return GetEffectiveZTAPIReferralWorkerStatus().Ready(at)
}

// GetEffectiveZTAPIReferralWorkerStatus uses shared state on Web-only nodes.
// An enabled local worker stays authoritative, even when its last scan failed.
func GetEffectiveZTAPIReferralWorkerStatus() ZTAPIReferralWorkerStatus {
	if s := GetZTAPIReferralWorkerStatus(); s.Enabled {
		return s
	}
	s, _ := readZTAPIReferralHeartbeat(model.DB, ztapiUSDTReferralHeartbeat)
	return s.ZTAPIReferralWorkerStatus
}

type ztapiReferralHeartbeat struct {
	ZTAPIReferralWorkerStatus
	CNYActiveAt int64 `json:"cny_active_at,omitempty"`
}

func readZTAPIReferralHeartbeat(db *gorm.DB, key string) (ztapiReferralHeartbeat, error) {
	var h ztapiReferralHeartbeat
	if db == nil {
		return h, model.ErrZTAPIReferralNotReady
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var row model.ZTAPIReferralHeartbeat
	if err := db.WithContext(ctx).Take(&row, &model.ZTAPIReferralHeartbeat{Kind: key}).Error; err != nil {
		return h, err
	}
	if err := json.Unmarshal([]byte(row.State), &h); err != nil {
		return ztapiReferralHeartbeat{}, err
	}
	return h, nil
}

func writeZTAPIReferralHeartbeat(ctx context.Context, db *gorm.DB, key string, h ztapiReferralHeartbeat) error {
	if db == nil {
		return model.ErrZTAPIReferralNotReady
	}
	value, err := json.Marshal(h)
	if err != nil {
		return err
	}
	return db.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "kind"}}, DoUpdates: clause.AssignmentColumns([]string{"state"}),
	}).Create(&model.ZTAPIReferralHeartbeat{Kind: key, State: string(value)}).Error
}

// Prepare only the new heartbeat table on the worker. Do not run the general
// startup migrations on a code-only deployment.
func PrepareZTAPIReferralHeartbeats(ctx context.Context) error {
	if !common.IsMasterNode || os.Getenv("ZTAPI_REFERRAL_WORKER_ENABLED") != "true" &&
		os.Getenv("ZTAPI_CNY_REFERRAL_WORKER_ENABLED") != "true" {
		return nil
	}
	if model.DB == nil {
		return model.ErrZTAPIReferralNotReady
	}
	m := model.DB.WithContext(ctx).Migrator()
	if m.HasTable(&model.ZTAPIReferralHeartbeat{}) {
		return nil
	}
	return m.CreateTable(&model.ZTAPIReferralHeartbeat{})
}

type ZTAPIReferralWorker struct {
	done   chan struct{}
	mu     sync.RWMutex
	status ZTAPIReferralWorkerStatus
}

func (w *ZTAPIReferralWorker) Done() <-chan struct{} { return w.done }

var ztapiReferralProductionWorker atomic.Pointer[ZTAPIReferralWorker]
var ztapiCNYReferralProductionWorker atomic.Pointer[ZTAPIReferralWorker]
var ztapiCNYReferralActiveAt atomic.Int64

func GetZTAPIReferralWorkerStatus() ZTAPIReferralWorkerStatus {
	w := ztapiReferralProductionWorker.Load()
	if w == nil {
		return ZTAPIReferralWorkerStatus{}
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.status
}

func StartProductionZTAPIReferralWorker(ctx context.Context) *ZTAPIReferralWorker {
	w := startZTAPIReferralWorker(ctx, common.IsMasterNode && os.Getenv("ZTAPI_REFERRAL_WORKER_ENABLED") == "true", 30*time.Second, func(ctx context.Context) (model.ZTAPIReferralReconcileResult, error) {
		return model.ReconcileZTAPIReferralSettlements(ctx, 100)
	}, func(ctx context.Context, s ZTAPIReferralWorkerStatus) error {
		return writeZTAPIReferralHeartbeat(ctx, model.DB, ztapiUSDTReferralHeartbeat, ztapiReferralHeartbeat{ZTAPIReferralWorkerStatus: s})
	})
	ztapiReferralProductionWorker.Store(w)
	return w
}

func ZTAPICNYReferralActive(at time.Time) bool {
	recent := func(last int64) bool { return last > 0 && last >= at.Add(-time.Minute).Unix() && last <= at.Unix() }
	if w := ztapiCNYReferralProductionWorker.Load(); w != nil {
		w.mu.RLock()
		s := w.status
		w.mu.RUnlock()
		if s.Enabled {
			return s.Ready(at) && recent(ztapiCNYReferralActiveAt.Load())
		}
	} else if recent(ztapiCNYReferralActiveAt.Load()) {
		return true
	}
	h, _ := readZTAPIReferralHeartbeat(model.DB, ztapiCNYReferralHeartbeat)
	return h.Ready(at) && recent(h.CNYActiveAt)
}

func StartProductionZTAPICNYReferralWorker(ctx context.Context) *ZTAPIReferralWorker {
	var cursor model.ZTAPICNYReferralCursor
	w := startZTAPIReferralWorker(ctx, common.IsMasterNode && os.Getenv("ZTAPI_CNY_REFERRAL_WORKER_ENABLED") == "true", 30*time.Second, func(ctx context.Context) (model.ZTAPIReferralReconcileResult, error) {
		at := time.Now().UTC()
		var active *model.ZTAPICNYReferralPolicy
		if policy, err := model.ProductionZTAPICNYReferralPolicy(ctx, at); err == nil {
			active = &policy
		}
		// Reversals remain enabled even if the margin gate suspends new commissions.
		next, err := model.ReconcileZTAPICNYReferralSettlements(ctx, active, cursor, 50, at)
		cursor = next
		if active != nil && err == nil {
			ztapiCNYReferralActiveAt.Store(at.Unix())
		} else {
			ztapiCNYReferralActiveAt.Store(0)
		}
		return model.ZTAPIReferralReconcileResult{}, err
	}, func(ctx context.Context, s ZTAPIReferralWorkerStatus) error {
		return writeZTAPIReferralHeartbeat(ctx, model.DB, ztapiCNYReferralHeartbeat, ztapiReferralHeartbeat{
			ZTAPIReferralWorkerStatus: s, CNYActiveAt: ztapiCNYReferralActiveAt.Load(),
		})
	})
	ztapiCNYReferralProductionWorker.Store(w)
	return w
}

func startZTAPIReferralWorker(ctx context.Context, enabled bool, interval time.Duration, reconcile func(context.Context) (model.ZTAPIReferralReconcileResult, error), persist ...func(context.Context, ZTAPIReferralWorkerStatus) error) *ZTAPIReferralWorker {
	w := &ZTAPIReferralWorker{done: make(chan struct{}), status: ZTAPIReferralWorkerStatus{Enabled: enabled, Running: enabled, LastHeartbeat: time.Now().UTC().Unix()}}
	if !enabled {
		close(w.done)
		return w
	}
	if interval <= 0 {
		interval = 30 * time.Second
	}
	go func() {
		defer close(w.done)
		defer func() { w.mu.Lock(); w.status.Running = false; w.mu.Unlock() }()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		var lastLog time.Time
		cycle := func() {
			result, err := func() (result model.ZTAPIReferralReconcileResult, err error) {
				defer func() {
					if recover() != nil {
						err = model.ErrZTAPIReferralConflict
					}
				}()
				bounded, cancel := context.WithTimeout(ctx, 15*time.Second)
				defer cancel()
				return reconcile(bounded)
			}()
			now := time.Now().UTC()
			w.mu.Lock()
			w.status.LastHeartbeat = now.Unix()
			w.status.LastScanned = result.Scanned
			w.status.LastCreated = result.Created
			if err == nil {
				w.status.LastSuccess = now.Unix()
				w.status.LastError = ""
			} else {
				w.status.LastError = "reconciliation_unavailable"
			}
			status := w.status
			w.mu.Unlock()
			if len(persist) > 0 && ctx.Err() == nil {
				writeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
				persistErr := persist[0](writeCtx, status)
				cancel()
				if err == nil {
					err = persistErr
				}
			}
			if err != nil && ctx.Err() == nil && (lastLog.IsZero() || now.Sub(lastLog) >= 5*time.Minute) {
				common.SysError("referral reconciliation temporarily unavailable; committed recharge evidence will be retried")
				lastLog = now
			}
		}
		if ctx.Err() == nil {
			cycle()
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if ctx.Err() == nil {
					cycle()
				}
			}
		}
	}()
	return w
}
