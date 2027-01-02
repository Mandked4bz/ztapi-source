// Copyright (C) 2026 QuantumNous. SPDX-License-Identifier: AGPL-3.0-or-later
package telegram

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/support/bridgeapi"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const grayReady = "gray_ready"
const grayStart = "请先在与机器人的私聊中发送 /start，再到 " + bindingURL + " 确认绑定后重试。"
const graySent = "已发至私聊，请在与机器人的对话中查看。"

// Step serializes flush; the deployment lock excludes a second runner. A
// reservation left by a previous flush is never evidence of non-delivery.
func (w *Worker) recoverDispatch(ctx context.Context) error {
	var rows []outbox
	if err := w.db.WithContext(ctx).Where("state = ?", "dispatching").Limit(30).Find(&rows).Error; err != nil {
		return errors.New("Telegram dispatch recovery unavailable")
	}
	for _, row := range rows {
		if err := w.finishDelivery(ctx, row, "delivery_unknown", 0); err != nil {
			return err
		}
	}
	return nil
}

func (w *Worker) sameBinding(ctx context.Context, actor int64, generation string) bool {
	if actor <= 0 || generation == "" {
		return false
	}
	result, err := w.bridgeCall(ctx, bridgeapi.Request{Action: "binding_status", TelegramID: actor})
	return err == nil && result.Bound && result.BindingGeneration == generation
}

func (w *Worker) authorizeGraySend(ctx context.Context, row outbox) (string, bool, error) {
	if row.Kind == "gray_action_owner" && row.OriginChatID > 0 {
		if row.OriginChatID != row.ActorID || row.ActorID <= 0 {
			return "", false, nil
		}
		return w.authorizeSupportActionOwner(ctx, row)
	}
	if w.cfg.GrayChatID >= 0 || row.ActorID <= 0 {
		return "", false, nil
	}
	if row.OriginChatID < 0 {
		if row.OriginChatID != w.cfg.GrayChatID {
			return "", false, nil
		}
		on, err := w.enabled(ctx, row.OriginChatID)
		if !on || err != nil {
			return "", false, err
		}
	} else if row.OriginChatID != w.cfg.OwnerID || row.ActorID != w.cfg.OwnerID || row.Kind != "gray_notice" {
		return "", false, nil
	}
	switch row.Kind {
	case "gray_action_owner":
		return w.authorizeSupportActionOwner(ctx, row)
	case "gray_action_notice":
		return row.Text, w.cfg.SupportActions && row.ChatID == row.OriginChatID && row.ThreadID == row.OriginThreadID, nil
	case "gray_dm":
		return row.Text, row.ChatID == row.ActorID && row.MessageID == 0 && row.ThreadID == 0 && w.sameBinding(ctx, row.ActorID, row.BindingGeneration), nil
	case "gray_owner":
		if row.ChatID != w.cfg.OwnerID || row.ThreadID != 0 || row.MessageID != 0 {
			return "", false, nil
		}
		text := row.Text
		if row.PrivateDetail != "" && w.sameBinding(ctx, row.ActorID, row.BindingGeneration) {
			text += "\n" + row.PrivateDetail
		} else {
			text += "\n账户及余额：未核实"
		}
		return text, true, nil
	case "gray_notice", "gray_return":
		if row.ChatID != row.OriginChatID || row.ThreadID != row.OriginThreadID {
			return "", false, nil
		}
		if row.Kind == "gray_notice" && row.Text == graySent && row.ChatID < 0 {
			parent, ok := strings.CutPrefix(row.Key, "dm-result:")
			if !ok {
				return "", false, nil
			}
			var n int64
			err := w.db.WithContext(ctx).Model(&outbox{}).Where(
				"key = ? AND kind = ? AND state = ? AND sent_message_id > 0 AND chat_id = ? AND actor_id = ? AND update_id = ? AND origin_chat_id = ? AND origin_thread_id = ?",
				parent, "gray_dm", "sent", row.ActorID, row.ActorID, row.UpdateID, row.ChatID, row.ThreadID).Count(&n).Error
			return graySent, n == 1, err
		}
		if w.unsafeAuthored(row.Text, true) || row.Kind == "gray_return" && graySettlementAssertion.MatchString(row.Text) {
			return "", false, nil
		}
		return row.Text, true, nil
	}
	return "", false, nil
}

func (w *Worker) authorizeSupportActionOwner(ctx context.Context, row outbox) (string, bool, error) {
	if !w.cfg.SupportActions || row.ChatID != w.cfg.OwnerID || row.ThreadID != 0 || row.MessageID != 0 {
		return "", false, nil
	}
	text := row.Text
	if row.PrivateDetail != "" && w.sameBinding(ctx, row.ActorID, row.BindingGeneration) {
		text += "\n" + row.PrivateDetail
	}
	return text, true, nil
}

func (w *Worker) dispatchOutbox(ctx context.Context, row outbox, text string) error {
	prior := row.State
	claim := w.db.WithContext(ctx).Model(&outbox{}).Where("key = ? AND state = ?", row.Key, prior).
		Updates(map[string]any{"state": "dispatching", "attempts": row.Attempts + 1})
	if claim.Error != nil {
		return errors.New("Telegram dispatch reservation failed")
	}
	if claim.RowsAffected != 1 {
		return nil
	}
	row.State = "dispatching"
	id, err := w.client.send(ctx, row.ChatID, row.MessageID, row.ThreadID, w.clean(text), w.homeButtons(ctx, row, text)...)
	final, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err == nil {
		return w.finishDelivery(final, row, "sent", id)
	}
	var api *APIError
	if errors.As(err, &api) && api.Rejected {
		if api.Code == 429 {
			delay := max(time.Second*time.Duration(1<<min(row.Attempts, 8)), api.RetryAfter)
			return w.db.WithContext(final).Model(&outbox{}).Where("key = ? AND state = ?", row.Key, row.State).
				Updates(map[string]any{"state": prior, "next_attempt_at": w.now().Add(delay)}).Error
		}
		return w.finishDelivery(final, row, "rejected", 0)
	}
	return w.finishDelivery(final, row, "delivery_unknown", 0)
}

func (w *Worker) finishDelivery(ctx context.Context, row outbox, state string, id int) error {
	err := w.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		updated := tx.Model(&outbox{}).Where("key = ? AND state = ?", row.Key, row.State).
			Updates(map[string]any{"state": state, "sent_message_id": id})
		if updated.Error != nil || updated.RowsAffected != 1 || row.Kind != "gray_dm" {
			return updated.Error
		}
		text := grayStart
		if id > 0 && state == "sent" {
			if row.OriginChatID > 0 {
				return nil
			}
			text = graySent
		}
		notice := outbox{Key: "dm-result:" + row.Key, UpdateID: row.UpdateID, Kind: "gray_notice", State: grayReady, ActorID: row.ActorID,
			ChatID: row.OriginChatID, OriginChatID: row.OriginChatID, MessageID: row.OriginMessageID, ThreadID: row.OriginThreadID, OriginThreadID: row.OriginThreadID,
			Text: text, CreatedAt: w.now(), NextAttemptAt: w.now()}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&notice).Error
	})
	if err != nil {
		return errors.New("Telegram delivery result persistence failed")
	}
	return nil
}
