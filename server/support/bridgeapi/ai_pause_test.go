package bridgeapi

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestS90R22Pause(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "pause")
	t.Setenv("TELEGRAM_AI_PAUSE_FILE", file)
	t.Setenv("TELEGRAM_AI_ENABLED", "false")
	require.False(t, AIEnabled())
	require.NoError(t, os.WriteFile(file, nil, 0600))
	require.False(t, AIEnabled())
	t.Setenv("TELEGRAM_AI_ENABLED", "true")
	t.Setenv("TELEGRAM_AI_ALLOW_UIDS", "107")
	for _, p := range []string{file, "relative", filepath.Join(dir, "missing", "pause"), filepath.Join(file, "child"), dir + string(os.PathSeparator) + ".." + string(os.PathSeparator) + "pause"} {
		t.Setenv("TELEGRAM_AI_PAUSE_FILE", p)
		require.False(t, AIEnabled(), p)
	}
	t.Setenv("TELEGRAM_AI_PAUSE_FILE", "")
	require.True(t, AIEnabled())
	t.Setenv("TELEGRAM_AI_PAUSE_FILE", file)
	require.NoError(t, os.Remove(file))
	require.True(t, AIAllowed(107))
	require.NoError(t, os.WriteFile(file, nil, 0600))
	start := time.Now()
	enabled := AIEnabled()
	elapsed := time.Since(start)
	require.False(t, enabled)
	require.Less(t, elapsed, 10*time.Millisecond)
	t.Logf("first gate after pause: %s", elapsed)
	require.NoError(t, os.Remove(file))
	require.True(t, AIAllowed(107))
	require.False(t, AIAllowed(108))
	if runtime.GOOS != "windows" {
		require.NoError(t, os.Symlink(file+".missing", file))
		require.False(t, AIEnabled())
	}
}

func TestS90R22Permission(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "pause")
	t.Setenv("TELEGRAM_AI_ENABLED", "true")
	t.Setenv("TELEGRAM_AI_PAUSE_FILE", file)
	require.NoError(t, os.Chmod(dir, 0))
	defer os.Chmod(dir, 0700)
	_, err := os.Lstat(file)
	if !os.IsPermission(err) {
		t.Skip("requires POSIX without DAC override")
	}
	require.False(t, AIEnabled())
}

func TestS90R22ControlMount(t *testing.T) {
	dir := "/run/ztapi-s90"
	ro := "33 22 1:2 /src /run/ztapi-s90 ro,nosuid - ext4 /dev/test rw"
	require.True(t, controlMounted([]byte(ro), dir))
	for _, v := range []string{"", "33 22 1:2 /src /run/ztapi-s90 rw,nosuid - ext4 /dev/test rw", ro + "\n" + ro, "33 22 1:2 /src /run/ztapi-s900 ro - ext4 /dev/test rw"} {
		require.False(t, controlMounted([]byte(v), dir))
	}
}
