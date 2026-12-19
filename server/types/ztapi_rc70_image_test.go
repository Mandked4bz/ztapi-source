package types

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestZTAPIRC70SunburstContract(t *testing.T) {
	contract, raw, err := BuildZTAPISunburstLandscapeProtocol20261219()
	require.NoError(t, err)
	parsed, _, err := ParseZTAPIImageProtocolContract(raw)
	require.NoError(t, err)
	require.Equal(t, contract, parsed)
	require.True(t, IsZTAPIYunxinImageMultiRefProtocol20261211(parsed))
	require.Equal(t, []string{"1536x1024"}, contract.Capabilities.Sizes)
	require.Len(t, contract.Capabilities.RenderOptions, 3)
	require.Len(t, contract.Reservations, 6)
	require.EqualValues(t, 10, contract.Edit.MaxInputFiles)
	for _, reservation := range contract.Reservations {
		require.Equal(t, "1536x1024", reservation.Size)
	}
	for _, source := range []string{"gpt-image-2", "gpt-image-2.5-flare", "gpt-image-2.5-sunburst"} {
		old, historicalRaw, err := BuildZTAPIYunxinImageMultiRefProtocol20261211(source)
		require.NoError(t, err)
		_, _, err = ParseZTAPIImageProtocolContract(historicalRaw)
		require.NoError(t, err)
		require.Len(t, old.Capabilities.RenderOptions, 9)
		require.Len(t, old.Reservations, 18)
	}
}
