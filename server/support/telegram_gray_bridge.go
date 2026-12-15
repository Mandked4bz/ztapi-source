package support

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/support/bridgeapi"
)

type graySource interface {
	PublicModelHealth(context.Context, string) (bridgeapi.PublicHealth, error)
	PublicDiagnoseRequest(context.Context, string) (bridgeapi.PublicDiagnosis, error)
	accountSnapshot(context.Context, int) (bridgeapi.AccountSnapshot, error)
}

// DecodeJsonStrict uses Go field matching, which permits aliases and drops
// explicit nulls. Presence, not just the decoded zero value, matters here.
func grayWireFields(action string, raw []byte) bool {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return false
	}
	for k, v := range fields {
		switch action {
		case bridgeapi.ReconcileRequest, bridgeapi.CheckUSDTTransaction:
			if string(v) == "null" || (k != "action" && k != "telegram_id" && k != "action_id") {
				return false
			}
		case "public_model_health", "public_diagnose_request", "private_account_snapshot":
			if string(v) == "null" || !(k == "action" || k == "telegram_id" || k == "model" && action == "public_model_health" || k == "request_id" && action == "public_diagnose_request") {
				return false
			}
		default:
			if strings.EqualFold(k, "model") {
				return false
			}
		}
	}
	return true
}

func (b *TelegramBridge) executeGray(ctx context.Context, in bridgeapi.Request) (bridgeapi.Result, error) {
	var out bridgeapi.Result
	src, ok := b.source.(graySource)
	if !ok {
		return out, errSourceUnavailable
	}
	switch in.Action {
	case "public_model_health":
		v, err := src.PublicModelHealth(ctx, in.Model)
		if err == nil {
			out.PublicHealth = &v
		}
		return out, err
	case "public_diagnose_request":
		v, err := src.PublicDiagnoseRequest(ctx, in.RequestID)
		if err == nil {
			out.PublicDiagnosis = &v
		}
		return out, err
	}
	link, err := b.bindingForTelegram(ctx, in.TelegramID)
	if err != nil {
		return out, err
	}
	if link.Generation == "" {
		return out, ErrNotFound
	}
	v, err := src.accountSnapshot(ctx, link.UserID)
	if err != nil {
		return out, err
	}
	current, err := b.bindingForTelegram(ctx, in.TelegramID)
	if err != nil {
		return out, err
	}
	if current.UserID != link.UserID || current.Generation != link.Generation || v.UserID != link.UserID {
		return out, ErrNotFound
	}
	return bridgeapi.Result{Bound: true, BindingGeneration: link.Generation, AccountSnapshot: &v}, nil
}
