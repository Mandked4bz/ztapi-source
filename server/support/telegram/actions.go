package telegram

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/support"
	"github.com/QuantumNous/new-api/support/bridgeapi"
)

const (
	requestPendingIncident = "请求即时核账仍待核"
	usdtUnmatchedIncident  = "USDT 充值未匹配订单"
)

func isSupportActionIncident(cause string) bool {
	return cause == requestPendingIncident || cause == usdtUnmatchedIncident
}

func (w *Worker) trySupportAction(ctx context.Context, row inbox, ocr string) (bool, error) {
	if !w.cfg.SupportActions || w.cfg.Bridge == nil || row.SenderID <= 0 ||
		(row.IsGroup && (!row.Directed || !w.grayScope(row))) || (!row.IsGroup && row.ChatID != row.SenderID) ||
		(row.FileID != "" && ocr == "") ||
		(row.Command != "" && row.Command != "diagnose") {
		return false, nil
	}
	text := strings.TrimSpace(row.Text)
	mention := regexp.MustCompile(`(?i)(^|\s)@` + regexp.QuoteMeta(strings.TrimPrefix(w.cfg.BotUsername, "@")) + `\b`)
	text = strings.Trim(strings.TrimSpace(mention.ReplaceAllString(text, "$1")), " \t\r\n，,:：")
	if row.Command == "diagnose" {
		if id, _ := grayReadID(row); id != "" {
			text = "request_id: " + id
		}
	}
	if ocr != "" && (support.Redact(ocr) != ocr || privateGroupInput(ocr)) {
		return false, nil
	}
	input, ok := bridgeapi.DetectAction(text)
	if media, yes := bridgeapi.DetectAction(ocr); yes {
		if ok && input != media {
			return true, w.complete(ctx, row, "检测到不同的单号。请只发送需要核查的一个单号。", "notice")
		}
		input, ok = media, true
	}
	if !ok {
		return false, nil
	}
	if w.cfg.AdmitWrite != nil && w.cfg.AdmitWrite() != nil {
		return true, w.complete(ctx, row, busyReply, "notice")
	}
	call, cancel := context.WithTimeout(ctx, 25*time.Second)
	result, err := w.cfg.Bridge.Execute(call, bridgeapi.Request{Action: input.Action, ActionID: input.ID, TelegramID: row.SenderID})
	cancel()
	if ctx.Err() != nil {
		return true, ctx.Err()
	}
	if err != nil || result.SupportAction == nil {
		result.SupportAction = &bridgeapi.ActionResult{State: "unavailable"}
	}
	cause, model := "", ""
	if input.Action == bridgeapi.ReconcileRequest && result.SupportAction.State == "still_pending" && result.SupportAction.Diagnosis != nil {
		cause, model = requestPendingIncident, w.grayModel(result.SupportAction.Diagnosis.Model)
	}
	if input.Action == bridgeapi.CheckUSDTTransaction && result.SupportAction.State == "unmatched_on_receiving_address" {
		cause = usdtUnmatchedIncident
	}
	escalated := false
	if cause != "" {
		if w.cfg.OwnerID <= 0 {
			return true, errors.New("support action owner not configured")
		}
		escalated = w.grayIncident(ctx, row, cause, model, input.ID, "") == nil
	}
	reply := support.FormatSupportActionReply(input, *result.SupportAction, escalated)
	if row.IsGroup {
		return true, w.grayComplete(ctx, row, "gray_action_notice", reply, "")
	}
	return true, w.complete(ctx, row, reply, "notice")
}
