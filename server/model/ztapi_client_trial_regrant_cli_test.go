package model

import (
	"io"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTrialRegrantCLI(t *testing.T) {
	t.Setenv("ZTAPI_CLIENT_TRIAL_ENABLED", "true")
	digest := strings.Repeat("a", 64)
	args := []string{"1", digest, approvedTrialRegrant}
	p, err := trialRegrantCLIPlan(args)
	require.NoError(t, err)
	require.Equal(t, 10, p.Seats)
	require.EqualValues(t, 510_000_000, p.CapQuota)
	for i, id := range p.OwnerBySlot {
		require.Equal(t, 304+i, id)
	}
	for _, bad := range [][]string{
		nil, args[:2], append(args, "9"), {"1", digest, digest},
		{"1", approvedTrialRegrant, approvedTrialRegrant}, {"1", "bad", approvedTrialRegrant},
		{"0", digest, approvedTrialRegrant}, {"304", digest, approvedTrialRegrant},
		{"+1", digest, approvedTrialRegrant}, {"403", digest, approvedTrialRegrant},
	} {
		_, err = trialRegrantCLIPlan(bad)
		require.ErrorIs(t, err, errZTAPIClientTrialInvalidBatch)
	}
	t.Setenv("SQL_DSN", "")
	t.Setenv("NODE_TYPE", "slave")
	require.ErrorIs(t, RunTrialRegrantCLI(args, io.Discard), errZTAPIClientTrialInvalidBatch)
	t.Setenv("ZTAPI_CLIENT_TRIAL_ENABLED", "false")
	_, err = trialRegrantCLIPlan(args)
	require.ErrorIs(t, err, errZTAPIClientTrialInvalidBatch)
}
