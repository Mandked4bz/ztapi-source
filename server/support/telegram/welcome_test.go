// Copyright (C) 2026 QuantumNous. SPDX-License-Identifier: AGPL-3.0-or-later
package telegram

import "testing"

func TestQuietGroupDoesNotSendUnsolicitedWelcome(t *testing.T) {
	h := newHarness(t)
	h.enable()
	u := h.message(2, 9, "")
	u.Message.NewChatMembers = []User{{ID: 55}}
	h.step(u)
	h.restart()
	h.step(u)
	var n int64
	if err := h.db.Model(&outbox{}).Where("update_id = ?", 2).Count(&n).Error; err != nil || n != 0 || len(h.sent) != 0 || h.provider.calls != 0 {
		t.Fatal("new member event sent a message or called inference")
	}
}

func TestQuietGroupSuppressesLegacyUnsentWelcome(t *testing.T) {
	h := newHarness(t)
	h.enable()
	entry := outbox{Key: replyKey(2), UpdateID: 2, ChatID: h.message(2, 9, "").Message.Chat.ID, MessageID: 2,
		Text: "synthetic legacy welcome", Kind: "welcome", State: "pending", CreatedAt: h.now, NextAttemptAt: h.now}
	if err := h.db.Create(&entry).Error; err != nil {
		t.Fatal(err)
	}
	h.step()
	if err := h.db.Take(&entry, "key = ?", replyKey(2)).Error; err != nil || entry.State != "suppressed" || len(h.sent) != 0 || h.provider.calls != 0 {
		t.Fatal("previous receiver's unsent welcome was delivered")
	}
}
