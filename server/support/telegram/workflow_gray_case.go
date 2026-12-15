// Copyright (C) 2026 QuantumNous. SPDX-License-Identifier: AGPL-3.0-or-later
package telegram

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var grayCapability = regexp.MustCompile(`^GC[0-9a-f]{32}$`)

func (w *Worker) grayIncident(ctx context.Context, row inbox, cause, model, id, quote string) error {
	event := fmt.Sprintf("gray:%d:%s", row.UpdateID, cause)
	dedup := fmt.Sprintf("%s:%d:%d:%d", cause, row.ChatID, row.ThreadID, row.SenderID)
	if cause == "模型连续系统错误" {
		dedup = cause + ":" + model
	}
	action := isSupportActionIncident(cause)
	if action {
		dedup = cause + ":" + strings.ToLower(id)
	}
	existing := func(tx *gorm.DB) (bool, error) {
		var n int64
		err := tx.Model(&intake{}).Where("event_key = ? OR (dedup_key = ? AND created_at > ?)", event, dedup, w.now().Add(-10*time.Minute)).Count(&n).Error
		return n > 0, err
	}
	if seen, err := existing(w.db.WithContext(ctx)); err != nil || seen {
		return err
	}
	snapshot, generation := w.graySnapshot(ctx, row.SenderID)
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return errors.New("Telegram case capability unavailable")
	}
	entry := intake{ID: "GC" + hex.EncodeToString(nonce[:]), EventKey: event, DedupKey: dedup, SenderID: row.SenderID, ChatID: row.ChatID, MessageID: row.MessageID, ThreadID: row.ThreadID, Content: cause, Status: "open", CreatedAt: w.now(), UpdatedAt: w.now()}
	if model == "" {
		model = "未提供"
	}
	if id == "" {
		id = "未提供"
	}
	if quote == "" {
		quote = "省略"
	}
	card := w.grayEnvelope(row, "gray_owner", fmt.Sprintf("事件：%s\nTG 来源：chat %d / topic %d / sender %d\n模型：%s；请求号：%s\n预审：等待负责人核查，不代表已处理。\n最小引文：%s\n/case_reply %s 回复内容\n/case_resolve %s", cause, row.ChatID, row.ThreadID, row.SenderID, model, id, quote, entry.ID, entry.ID))
	card.Key, card.ChatID, card.ThreadID, card.MessageID = "gray-owner:"+entry.ID, w.cfg.OwnerID, 0, 0
	if action {
		card.Kind = "gray_action_owner"
		card.Text = fmt.Sprintf("待核事件：%s\n来源：Telegram\n模型：%s；单号：%s\n请核实原始证据；此通知不代表已退款或已入账。", cause, model, id)
	}
	if snapshot != nil {
		card.BindingGeneration = generation
		card.PrivateDetail = fmt.Sprintf("已核实绑定账户：%d；余额：%s", snapshot.UserID, grayMoney(snapshot.BalanceU))
		if action {
			card.PrivateDetail = fmt.Sprintf("发送者已绑定 UID：%d（非单号归属证明）", snapshot.UserID)
		}
	}
	return w.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if seen, err := existing(tx); err != nil || seen {
			return err
		}
		if err := tx.Create(&entry).Error; err != nil {
			return err
		}
		return tx.Create(&card).Error
	})
}

func (w *Worker) grayOwnerCommand(ctx context.Context, row inbox, parts []string) error {
	deny := func() error {
		return w.grayComplete(ctx, row, "gray_notice", "未发送：该命令不可用或回复内容不适合原目的地。", "")
	}
	if row.IsGroup || row.SenderID != w.cfg.OwnerID || row.ChatID != w.cfg.OwnerID || !grayCapability.MatchString(parts[1]) {
		return deny()
	}
	body := "负责人已结束本次核查记录。"
	if row.Command == "case_reply" {
		if len(parts) < 3 {
			return deny()
		}
		body = strings.Join(parts[2:], " ")
		// No credentials, internal routing, personally identifying financial data or case capabilities back to clients.
		if w.unsafeAuthored(body, true) || graySettlementAssertion.MatchString(body) || strings.Contains(body, "/case_") || grayCapabilityInText.MatchString(body) {
			return deny()
		}
	} else if len(parts) != 2 {
		return deny()
	}
	var entry intake
	err := w.db.WithContext(ctx).Where("id = ? AND status = ? AND event_key <> ''", parts[1], "open").Take(&entry).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return deny()
	}
	if err != nil {
		return err
	}
	if entry.SenderID <= 0 || entry.ChatID != w.cfg.GrayChatID {
		return deny()
	}
	var card outbox
	err = w.db.WithContext(ctx).Where("key = ? AND kind = ? AND state = ? AND chat_id = ? AND actor_id = ? AND origin_chat_id = ? AND origin_thread_id = ?",
		"gray-owner:"+entry.ID, "gray_owner", "sent", w.cfg.OwnerID, entry.SenderID, entry.ChatID, entry.ThreadID).Take(&card).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return deny()
	}
	if err != nil {
		return err
	}
	privateNumbers := make(map[string]bool)
	for _, v := range grayCardNumber.FindAllString(card.PrivateDetail+" "+fmt.Sprint(entry.ChatID, " ", entry.SenderID), -1) {
		privateNumbers[v] = true
	}
	for _, v := range grayCardNumber.FindAllString(body, -1) {
		if privateNumbers[v] {
			return deny()
		}
	}
	dst := inbox{UpdateID: row.UpdateID, ChatID: entry.ChatID, MessageID: entry.MessageID, ThreadID: entry.ThreadID, SenderID: entry.SenderID}
	reply := w.grayEnvelope(dst, "gray_return", body)
	reply.Key = fmt.Sprintf("gray-return:%d", row.UpdateID)
	return w.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if row.Command == "case_resolve" {
			updated := tx.Model(&intake{}).Where("id = ? AND status = ?", entry.ID, "open").Updates(map[string]any{"status": "resolved", "updated_at": w.now()})
			if updated.Error != nil {
				return updated.Error
			}
			if updated.RowsAffected != 1 {
				return errors.New("Telegram case state changed")
			}
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&reply).Error; err != nil {
			return err
		}
		return w.grayFinishTx(tx, row, w.grayEnvelope(row, "gray_notice", "已登记原会话的通知，尚不能确认送达。"))
	})
}

var grayCapabilityInText = regexp.MustCompile(`(?i)GC[0-9a-f]{32}`)
var grayCardNumber = regexp.MustCompile(`[0-9]+(?:\.[0-9]+)?`)
