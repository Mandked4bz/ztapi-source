package service

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestZTAPIReferralWorkerDisabledDoesNotTouchDatabase(t *testing.T) {
	var calls atomic.Int32
	w := startZTAPIReferralWorker(context.Background(), false, time.Millisecond, func(context.Context) (model.ZTAPIReferralReconcileResult, error) {
		calls.Add(1)
		return model.ZTAPIReferralReconcileResult{}, nil
	})
	select {
	case <-w.Done():
	case <-time.After(time.Second):
		t.Fatal("disabled worker did not stop")
	}
	require.Zero(t, calls.Load())
}

func TestZTAPIReferralWorkerIsBoundedAndStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	called := make(chan struct{}, 1)
	w := startZTAPIReferralWorker(ctx, true, time.Hour, func(ctx context.Context) (model.ZTAPIReferralReconcileResult, error) {
		_, ok := ctx.Deadline()
		require.True(t, ok)
		select {
		case called <- struct{}{}:
		default:
		}
		return model.ZTAPIReferralReconcileResult{Scanned: 1}, nil
	})
	select {
	case <-called:
	case <-time.After(3 * time.Second):
		t.Fatal("worker did not reconcile")
	}
	cancel()
	select {
	case <-w.Done():
	case <-time.After(time.Second):
		t.Fatal("worker did not stop")
	}
}

func TestZTAPIReferralWorkerSharesReadyStateWithWeb(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	oldDB, oldMaster := model.DB, common.IsMasterNode
	oldUSDT := ztapiReferralProductionWorker.Load()
	oldCNY := ztapiCNYReferralProductionWorker.Load()
	oldActive := ztapiCNYReferralActiveAt.Load()
	t.Cleanup(func() {
		model.DB, common.IsMasterNode = oldDB, oldMaster
		ztapiReferralProductionWorker.Store(oldUSDT)
		ztapiCNYReferralProductionWorker.Store(oldCNY)
		ztapiCNYReferralActiveAt.Store(oldActive)
	})
	model.DB, common.IsMasterNode = db, false
	t.Setenv("ZTAPI_REFERRAL_WORKER_ENABLED", "true")
	t.Setenv("ZTAPI_CNY_REFERRAL_WORKER_ENABLED", "true")
	require.NoError(t, PrepareZTAPIReferralHeartbeats(context.Background()))
	require.False(t, db.Migrator().HasTable(&model.ZTAPIReferralHeartbeat{}))
	common.IsMasterNode = true
	require.NoError(t, PrepareZTAPIReferralHeartbeats(context.Background()))
	require.NoError(t, PrepareZTAPIReferralHeartbeats(context.Background()))
	common.IsMasterNode = false
	<-StartProductionZTAPIReferralWorker(context.Background()).Done()
	<-StartProductionZTAPICNYReferralWorker(context.Background()).Done()
	now := time.Now().UTC()
	require.False(t, ZTAPIReferralWorkerReady(now))
	require.False(t, ZTAPICNYReferralActive(now))

	ctx, cancel := context.WithCancel(context.Background())
	persisted := make(chan error, 1)
	w := startZTAPIReferralWorker(ctx, true, time.Hour, func(context.Context) (model.ZTAPIReferralReconcileResult, error) {
		return model.ZTAPIReferralReconcileResult{Scanned: 3}, nil
	}, func(ctx context.Context, status ZTAPIReferralWorkerStatus) error {
		err := writeZTAPIReferralHeartbeat(ctx, db, ztapiUSDTReferralHeartbeat, ztapiReferralHeartbeat{ZTAPIReferralWorkerStatus: status})
		persisted <- err
		return err
	})
	defer func() { cancel(); <-w.Done() }()
	select {
	case err := <-persisted:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("startup did not publish a first heartbeat")
	}
	now = time.Now().UTC()
	require.True(t, ZTAPIReferralWorkerReady(now))
	require.Equal(t, 3, GetEffectiveZTAPIReferralWorkerStatus().LastScanned)
	require.False(t, ZTAPIReferralWorkerReady(now.Add(3*time.Minute)))
	require.NoError(t, writeZTAPIReferralHeartbeat(ctx, db, ztapiCNYReferralHeartbeat, ztapiReferralHeartbeat{
		ZTAPIReferralWorkerStatus: ZTAPIReferralWorkerStatus{Enabled: true, Running: true, LastHeartbeat: now.Unix(), LastSuccess: now.Unix()},
		CNYActiveAt:               now.Unix(),
	}))
	require.True(t, ZTAPICNYReferralActive(now))
	require.False(t, ZTAPICNYReferralActive(now.Add(61*time.Second)))
	require.NoError(t, writeZTAPIReferralHeartbeat(ctx, db, ztapiCNYReferralHeartbeat, ztapiReferralHeartbeat{ZTAPIReferralWorkerStatus: ZTAPIReferralWorkerStatus{
		Enabled: true, Running: true, LastHeartbeat: now.Unix(), LastSuccess: now.Unix(), LastError: "reconciliation_unavailable",
	}, CNYActiveAt: now.Unix()}))
	require.False(t, ZTAPICNYReferralActive(now))
	localFailure := ZTAPIReferralWorkerStatus{Enabled: true, Running: true, LastHeartbeat: now.Unix(), LastError: "reconciliation_unavailable"}
	ztapiReferralProductionWorker.Store(&ZTAPIReferralWorker{status: localFailure})
	require.Equal(t, localFailure, GetEffectiveZTAPIReferralWorkerStatus())
	require.False(t, ZTAPIReferralWorkerReady(now), "an enabled local worker must not hide failure behind shared state")
}

func TestZTAPIReferralWorkerReadinessRequiresRecentSuccessfulScan(t *testing.T) {
	now := time.Now().UTC()
	healthy := ZTAPIReferralWorkerStatus{Enabled: true, Running: true, LastHeartbeat: now.Unix(), LastSuccess: now.Unix()}
	require.True(t, healthy.Ready(now))
	for _, change := range []func(*ZTAPIReferralWorkerStatus){
		func(s *ZTAPIReferralWorkerStatus) { s.LastSuccess = 0 },
		func(s *ZTAPIReferralWorkerStatus) { s.LastSuccess = now.Add(-3 * time.Minute).Unix() },
		func(s *ZTAPIReferralWorkerStatus) { s.LastHeartbeat = now.Add(-3 * time.Minute).Unix() },
		func(s *ZTAPIReferralWorkerStatus) { s.LastError = "reconciliation_unavailable" },
		func(s *ZTAPIReferralWorkerStatus) { s.Enabled = false },
		func(s *ZTAPIReferralWorkerStatus) { s.Running = false },
		func(s *ZTAPIReferralWorkerStatus) { s.LastSuccess = now.Add(time.Minute).Unix() },
	} {
		s := healthy
		change(&s)
		require.False(t, s.Ready(now))
	}
}
