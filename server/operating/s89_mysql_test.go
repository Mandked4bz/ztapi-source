//go:build s89offline

package operating

import (
	"context"
	"fmt"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"os"
	"strconv"
	"testing"
	"time"
)

func TestS89P05Operating(t *testing.T) {
	port, e := strconv.Atoi(os.Getenv("S89_LOCAL_PORT"))
	require.NoError(t, e)
	require.True(t, port > 1024 && port < 65536)
	pw := os.Getenv("S89_LOCAL_SECRET")
	require.True(t, len(pw) == 32)
	db, e := gorm.Open(mysql.Open(fmt.Sprintf("s89:%s@tcp(127.0.0.1:%d)/s89_test?parseTime=true&loc=UTC&timeout=4s", pw, port)), &gorm.Config{})
	require.NoError(t, e)
	pool, e := db.DB()
	require.NoError(t, e)
	defer pool.Close()
	now := time.Now().UTC()
	w := Window{now.Add(-time.Hour), now.Add(time.Hour), now}
	for i := 0; i < 2; i++ {
		r, e := ReadReport(context.Background(), db, w)
		require.NoError(t, e)
		n := r.NanoLosses
		require.NotNil(t, n)
		require.EqualValues(t, 1, n.Billed)
		require.Zero(t, n.Unknown)
		require.EqualValues(t, 100000, n.SupplierQuota)
		require.Equal(t, "0.2", n.LossCNY.String())
		require.Equal(t, "0.030165912519", n.LossU.String())
	}
}
