package model

import (
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Identity reads must not activate, promote or backdate any account.
func TestTrialResultGrantBoundary(t *testing.T) {
	db := setupBalanceLedgerTestDB(t)
	plan := trialRegrantFixture(t, db, 9)
	protected := readUntouchedRows(t, db, plan)
	_, err := regrantZTAPIClientTrialBatch(plan)
	require.NoError(t, err)
	fetch := func(slot int) *ZTAPITrialIdentity {
		identity, err := ReadZTAPITrialIdentity(plan.OwnerBySlot[slot-1])
		require.NoError(t, err)
		return identity
	}
	require.Equal(t, &ZTAPITrialIdentity{Slot: 9, State: "waiting", StartsOnDelivery: true}, fetch(9))
	for _, i := range []int{10, 11, 99, 100} {
		id := fetch(i)
		require.False(t, id.StartsOnDelivery)
		require.Nil(t, id.ActivatedAt)
		require.Nil(t, id.ExpiresAt)
	}
	var policy ZTAPIClientTrial
	require.NoError(t, db.First(&policy, plan.OwnerBySlot[8]).Error)
	for _, uid := range []int{107, 402, 403} {
		other := policy
		other.UserID = uid
		require.False(t, other.isResultTrial())
	}
	require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return promoteZTAPIClientTrialTx(tx, policy.UserID, time.Now()) }))
	require.Equal(t, &ZTAPITrialIdentity{Slot: 9, State: "promoted"}, fetch(9))
	require.True(t, reflect.DeepEqual(protected, readUntouchedRows(t, db, plan)), "protected rows changed")
}
