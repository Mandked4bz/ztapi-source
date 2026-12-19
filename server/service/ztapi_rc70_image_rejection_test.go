package service

import (
	"bytes"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestZTAPIRC70RejectFrozenImageBeforeDispatch(t *testing.T) {
	const task, hold = "9f1039cf-53b8-442d-af65-550f68a156fe", "8194d472-e6be-4453-87b3-abfc60db22b1"
	for _, tc := range []struct {
		alias, path, raw string
		format           types.RelayFormat
		messages         bool
	}{
		{"zt-gpt-6.2-astra", "/v1/responses", `{"model":"zt-gpt-6.2-astra","input":[{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,AAAA"}]}],"max_output_tokens":1024}`, types.RelayFormatOpenAIResponses, false},
		{"zt-claude-haiku-5.5", "/v1/messages", `{"model":"zt-claude-haiku-5.5","messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AAAA"}}]}],"max_tokens":1024}`, types.RelayFormatClaude, true},
	} {
		t.Run(tc.alias, func(t *testing.T) {
			db, user, token := setupServiceTokenQuotaTest(t)
			require.NoError(t, db.Model(user).Updates(map[string]any{"quota": 100000, "role": common.RoleCommonUser}).Error)
			require.NoError(t, db.Model(token).Updates(map[string]any{"unlimited_quota": false, "remain_quota": 100000, "expired_time": time.Now().Add(10 * time.Minute).Unix(), "model_limits_enabled": true, "model_limits": tc.alias, "workbench_only": true}).Error)
			require.NoError(t, db.AutoMigrate(&model.ZTAPIRequestSettlement{}, &model.ZTAPIRequestAttempt{}, &model.ZTAPIWorkbenchTask{}, &model.ZTAPISettlementFinalizationIntent{}))
			price := &relaycommon.ZTAPIPublicationSnapshot{PublicName: tc.alias, PublicationID: 1, Version: 1, Modality: "text"}
			frozen, err := common.Marshal(price)
			require.NoError(t, err)
			_, err = model.BeginZTAPIWorkbenchBatch(task, 10000, []model.ZTAPIWorkbenchLeg{{Stage: "main",
				Native:     &model.ZTAPIWorkbenchNativeBounds{Messages: tc.messages, BodySHA256: common.HashZTAPIKey(tc.raw), OutboundBytes: len(tc.raw), MaxOutput: 1024, ImageInputTokens: 4096},
				Settlement: model.ZTAPIRequestSettlement{OperationID: hold, RequestID: hold, UserID: user.Id, TokenID: token.Id, PublicModel: tc.alias, PriceSnapshotJSON: string(frozen), ReservedQuota: 5000}}})
			require.NoError(t, err)
			invoke := func(raw string) (*types.NewAPIError, *httptest.ResponseRecorder) {
				w := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(w)
				c.Request = httptest.NewRequest("POST", tc.path, bytes.NewBufferString(raw))
				c.Request.Header.Set("Content-Type", "application/json")
				c.Set("id", user.Id)
				c.Set("token_id", token.Id)
				relaycommon.SetZTAPIPublicationSnapshot(c, price)
				if tc.messages {
					BindZTAPIWorkbenchMessagesHold(c, task, hold)
				} else {
					BindZTAPIWorkbenchRelayHold(c, task, hold)
				}
				defer common.CleanupBodyStorage(c)
				return PreflightZTAPIWorkbenchRelay(c, tc.format), w
			}
			tampered, _ := invoke(tc.raw + " ")
			require.NotNil(t, tampered)
			require.Equal(t, 409, tampered.StatusCode)
			var row model.ZTAPIRequestSettlement
			require.NoError(t, db.Where("operation_id = ?", hold).First(&row).Error)
			require.Equal(t, model.ZTAPISettlementReserved, row.Status)
			rejected, w := invoke(tc.raw)
			require.NotNil(t, rejected)
			require.Equal(t, 400, rejected.StatusCode)
			require.Equal(t, "false", w.Header().Get("X-ZTAPI-Workbench-Dispatched"))
			require.NoError(t, db.First(&row, row.ID).Error)
			require.Equal(t, model.ZTAPISettlementReleased, row.Status)
			require.False(t, row.Dispatched)
			require.Zero(t, row.ChargedQuota)
			var attempts int64
			require.NoError(t, db.Model(&model.ZTAPIRequestAttempt{}).Where("settlement_id = ?", row.ID).Count(&attempts).Error)
			require.Zero(t, attempts)
			require.NoError(t, db.First(user, user.Id).Error)
			require.EqualValues(t, 100000, user.Quota)
			require.NoError(t, db.First(token, token.Id).Error)
			require.EqualValues(t, 100000, token.RemainQuota)
		})
	}
}
