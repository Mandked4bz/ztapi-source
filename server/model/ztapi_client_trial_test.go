package model

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/require"
)

func TestZTAPIClientTrialNativeReserveAndPinnedDispatch(t *testing.T) {
	for _, name := range strings.Split(ztapiClientTrialModels, ",") {
		t.Run(name, func(t *testing.T) {
			t.Setenv("ZTAPI_CLIENT_TRIAL_ENABLED", "true")
			db, input := setupZTAPISettlement(t)
			require.NoError(t, MigrateZTAPIClientTrials(db))
			require.NoError(t, db.AutoMigrate(&ZTAPIWorkbenchTask{}, &ZTAPIRequestAttempt{}))
			p := ZTAPIClientTrial{UserID: input.UserID, WorkbenchClientOnly: true, AllowedModels: ztapiClientTrialModels}
			require.NoError(t, db.Create(&p).Error)
			input.PublicModel = name
			input.PriceSnapshotJSON = fmt.Sprintf(`{"PublicName":%q,"Modality":"text","AllowedChannelIDs":[13]}`, name)
			leg := workbenchTestLeg(input, "-trial", "main", 90)
			leg.Native = &ZTAPIWorkbenchNativeBounds{BodySHA256: common.HashZTAPIKey("fixture"), OutboundBytes: 100, MaxOutput: 32}
			updates := map[string]any{"workbench_only": true, "model_limits_enabled": true, "model_limits": name, "expired_time": time.Now().Add(time.Hour).Unix()}
			// Editing an ordinary token's model limit cannot create a valid task credential.
			for k, v := range updates {
				if k != "workbench_only" {
					require.NoError(t, db.Model(&Token{}).Where("id = ?", input.TokenID).Update(k, v).Error)
				}
			}
			_, err := BeginZTAPIWorkbenchBatch(workbenchTestTask, 1000, []ZTAPIWorkbenchLeg{leg})
			require.ErrorIs(t, err, ErrZTAPIClientTrialWorkbenchOnly)
			require.NoError(t, db.Model(&Token{}).Where("id = ?", input.TokenID).Updates(updates).Error)
			for _, blocked := range []string{"zt-claude-opus-5.5", "zt-gpt-image-2.5-flare"} {
				bad := leg
				bad.Settlement.PublicModel = blocked
				require.ErrorIs(t, CheckZTAPIClientTrial(input.UserID, true, blocked, true), ErrZTAPIClientTrialModel)
				_, err = BeginZTAPIWorkbenchBatch(workbenchTestTask, 1000, []ZTAPIWorkbenchLeg{bad})
				require.Error(t, err)
			}
			require.NoError(t, db.First(&p, input.UserID).Error)
			require.Nil(t, p.ActivatedAt)
			assertZTAPISettlementBalances(t, db, input, 1000, 1000)
			rows, err := BeginZTAPIWorkbenchBatch(workbenchTestTask, 1000, []ZTAPIWorkbenchLeg{leg})
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.NoError(t, db.First(&p, input.UserID).Error)
			require.NotNil(t, p.ActivatedAt)
			require.Equal(t, ztapiClientTrialLifetime, p.ExpiresAt.Sub(*p.ActivatedAt))
			credential := common.HashZTAPIKey("fixed credential")
			_, err = ClaimZTAPIWorkbenchPinnedAttempt(workbenchTestTask, input.UserID, input.TokenID, rows[0].OperationID, 2, credential, "/v1/responses", name)
			require.ErrorIs(t, err, ErrZTAPIClientTrialModel)
			_, err = ClaimZTAPIWorkbenchPinnedAttempt(workbenchTestTask, input.UserID, input.TokenID, rows[0].OperationID, 13, credential, "/v1/responses", name)
			require.NoError(t, err)
			assertZTAPISettlementBalances(t, db, input, 910, 910)
		})
	}
}
