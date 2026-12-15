package telegram

import (
	"context"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/support"
	"github.com/QuantumNous/new-api/support/bridgeapi"
	"github.com/stretchr/testify/require"
)

const supportActionTestHash = "aee87b7bb3e375c7e5e96f8b1a770c1fac60d483f56267fd77e663a3e9512a1a"

func TestSupportActionDirectedRequestAndDeduplicatedMaskedTx(t *testing.T) {
	h, provider, _ := grayHarness(t, func(context.Context, *support.ImageInput) (string, error) { return "fixture", nil })
	h.cfg.SupportActions = true
	var requests, txs int
	h.bridge(func(in bridgeapi.Request) (bridgeapi.Result, error) {
		switch in.Action {
		case bridgeapi.ReconcileRequest:
			requests++
			require.Equal(t, syntheticPublicID, in.ActionID)
			return bridgeapi.Result{SupportAction: &bridgeapi.ActionResult{State: "settled_now", Diagnosis: &bridgeapi.PublicDiagnosis{
				Model: "zt-gpt-6.2-sol", Time: "2026-12-15T12:00:00Z", HTTPStatus: 200, Settlement: "settled",
			}}, Requests: []bridgeapi.Diagnosis{{ChargedU: "123.456", Summary: "private-name"}}}, nil
		case bridgeapi.CheckUSDTTransaction:
			txs++
			require.Equal(t, supportActionTestHash, in.ActionID)
			return bridgeapi.Result{SupportAction: &bridgeapi.ActionResult{State: "unmatched_on_receiving_address"}}, nil
		case "private_account_snapshot":
			return bridgeapi.Result{Bound: true, BindingGeneration: "fixture-gen", AccountSnapshot: &bridgeapi.AccountSnapshot{UserID: 888, BalanceU: "123.456"}}, nil
		case "binding_status":
			return bridgeapi.Result{Bound: true, BindingGeneration: "fixture-gen"}, nil
		default:
			return bridgeapi.Result{}, nil
		}
	})
	h.step(h.message(2, 9, "request_id: "+syntheticPublicID))
	h.step(h.message(3, 9, "@ztapi_bot request_id: "+syntheticPublicID))
	h.step(h.message(4, 9, "@ztapi_bot USDT "+supportActionTestHash))
	h.step(h.message(5, 10, "@ztapi_bot "+supportActionTestHash))
	require.Equal(t, 1, requests)
	require.Equal(t, 2, txs)
	require.Zero(t, provider.calls)
	var owners, replies int
	for _, sent := range h.sent {
		if sent.ChatID == h.cfg.OwnerID {
			owners++
			require.Contains(t, sent.Text, supportActionTestHash)
			require.Contains(t, sent.Text, "888")
		} else {
			replies++
			require.NotContains(t, sent.Text, supportActionTestHash)
			require.NotContains(t, sent.Text, "888")
			require.NotContains(t, sent.Text, syntheticPublicID)
			masked := supportActionTestHash[:8] + "..." + supportActionTestHash[len(supportActionTestHash)-6:]
			require.True(t, strings.Contains(sent.Text, masked) || strings.Contains(sent.Text, "已即时核对用量"))
		}
		require.NotContains(t, sent.Text, "123.456")
		require.NotContains(t, sent.Text, "private-name")
	}
	require.Equal(t, 1, owners)
	require.Equal(t, 3, replies)
}

func TestSupportActionOCRRequiresApprovedMedia(t *testing.T) {
	for _, blocked := range []bool{false, true} {
		ocr := "HTTP 503 request_id=" + syntheticPublicID
		if blocked {
			ocr += "\nBearer secret-fixture-token"
		}
		h, provider, _ := grayHarness(t, func(context.Context, *support.ImageInput) (string, error) { return ocr, nil })
		h.cfg.SupportActions = true
		calls := 0
		h.bridge(func(input bridgeapi.Request) (bridgeapi.Result, error) {
			if input.Action != bridgeapi.ReconcileRequest {
				return bridgeapi.Result{}, nil
			}
			calls++
			require.Equal(t, syntheticPublicID, input.ActionID)
			return bridgeapi.Result{SupportAction: &bridgeapi.ActionResult{State: "released_now", Diagnosis: &bridgeapi.PublicDiagnosis{
				Model: "zt-gpt-6.2-sol", Time: "2026-12-15T12:00:00Z", HTTPStatus: 503, Settlement: "released",
			}}}, nil
		})
		h.step(grayPhoto(h, 2, 9, "@ztapi_bot 检查报错"))
		require.Zero(t, provider.calls)
		if blocked {
			require.Zero(t, calls)
		} else {
			require.Equal(t, 1, calls)
			require.Len(t, h.sent, 1)
			require.Contains(t, h.sent[0].Text, "原冻结预留已全额退回")
		}
	}
}
