package model

import (
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestZTAPICommercialMySQLUsernameClaimConcurrency(t *testing.T) {
	db := ztapiReferralOpenCommercialMySQL(t)
	require.NoError(t, db.AutoMigrate(&AuthSession{}, &ZTAPIClientTrial{}))
	tag := referralHash(common.GetUUID())[:10]
	users := []User{{Username: "claim-a-" + tag, AffCode: "ca" + tag, Role: common.RoleCommonUser, Status: common.UserStatusEnabled}, {Username: "claim-b-" + tag, AffCode: "cb" + tag, Role: common.RoleCommonUser, Status: common.UserStatusEnabled}}
	for i := range users {
		require.NoError(t, db.Create(&users[i]).Error)
	}
	t.Cleanup(func() {
		for _, u := range users {
			require.NoError(t, db.Exec("DELETE FROM auth_sessions WHERE user_id = ?", u.Id).Error)
			require.NoError(t, db.Exec("DELETE FROM users WHERE id = ?", u.Id).Error)
		}
	})
	var wg sync.WaitGroup
	start, done := make(chan struct{}), make(chan error, 2)
	name := "chosen-" + tag
	for i := range users {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			candidate := name
			if index == 1 {
				candidate = strings.ToUpper(name)
			}
			done <- ClaimZTAPIUsername(&users[index], candidate, time.Now())
		}(i)
	}
	close(start)
	wg.Wait()
	close(done)
	success := 0
	for err := range done {
		if err == nil {
			success++
		}
	}
	require.Equal(t, 1, success)
	var stored User
	require.NoError(t, db.Where("username = ?", name).Take(&stored).Error)
	require.NotEmpty(t, stored.PreviousUsername)
	require.Positive(t, stored.UsernameChangedAt)
	require.Error(t, ClaimZTAPIUsername(&stored, "another-"+tag, time.Now()))
}
