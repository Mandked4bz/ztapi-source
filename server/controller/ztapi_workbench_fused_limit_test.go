package controller

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
)

func TestWorkbenchFusedProxyFrameLimit(t *testing.T) {
	// Redis is unavailable: live writes must still enforce the same framed-byte limit.
	s := &workbenchResumableStream{storeFailed: true, clientDisconnected: true}
	frame := service.WorkbenchStreamFrame{Seq: 1, Raw: strings.Repeat("x", (8<<20)+1)}
	require.NoError(t, s.publishFrame([]byte(frame.Raw), false))
	remaining := workbenchResponseLimit - frame.WireSize() - (service.WorkbenchStreamFrame{Seq: 2}).WireSize()
	require.NoError(t, s.publishFrame([]byte(strings.Repeat("y", remaining)), false))
	require.Equal(t, service.ZTAPIWorkbenchStreamMaxBytes, s.publishedBytes)
	require.ErrorIs(t, s.publishFrame([]byte("z"), false), errWorkbenchStream)
}
