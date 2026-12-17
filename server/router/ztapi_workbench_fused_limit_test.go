package router

import (
	"context"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/service"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestWorkbenchFusedReplayWireLimit(t *testing.T) {
	client, _ := newTestStreamResumeRedisClient(t)
	defer client.Close()
	for name, store := range map[string]service.WorkbenchStreamStore{
		"memory": service.NewMemoryWorkbenchStreamStore(),
		"redis":  service.NewRedisWorkbenchStreamStore(client),
	} {
		t.Run(name, func(t *testing.T) {
			assertFusedReplayWireLimit(t, store)
		})
	}
}

func assertFusedReplayWireLimit(t *testing.T, store service.WorkbenchStreamStore) {
	t.Helper()
	ctx := context.Background()
	hold := uuid.NewString()
	require.NoError(t, store.InitStream(ctx, hold, service.ZTAPIWorkbenchStreamTTL))
	total := 0
	for seq := 1; seq <= 15; seq++ {
		first := service.WorkbenchStreamFrame{Seq: seq, Raw: strings.Repeat("x", 1<<20)}
		require.NoError(t, store.AppendFrame(ctx, hold, first, service.ZTAPIWorkbenchStreamTTL), "8 MiB is no longer the ceiling")
		total += first.WireSize()
	}
	last := service.WorkbenchStreamFrame{Seq: 16}
	last.Raw = strings.Repeat("y", service.ZTAPIWorkbenchStreamMaxBytes-total-last.WireSize())
	require.Equal(t, service.ZTAPIWorkbenchStreamMaxBytes, total+last.WireSize())
	require.NoError(t, store.AppendFrame(ctx, hold, last, service.ZTAPIWorkbenchStreamTTL))
	snap, err := store.ReadAfter(ctx, hold, 15)
	require.NoError(t, err)
	require.Len(t, snap.Frames, 1, "the boundary frame is replayable")
	require.Equal(t, last.WireSize(), snap.Frames[0].WireSize())
	require.ErrorIs(t, store.AppendFrame(ctx, hold, service.WorkbenchStreamFrame{Seq: 17, Raw: "z"}, service.ZTAPIWorkbenchStreamTTL), service.ErrWorkbenchStreamOverflow)
}
