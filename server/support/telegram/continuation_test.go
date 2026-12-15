// Copyright (C) 2026 QuantumNous. SPDX-License-Identifier: AGPL-3.0-or-later
package telegram

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
)

func TestHistoryNeverAuthorizesUndirectedGroupTurns(t *testing.T) {
	h := newHarness(t)
	h.enable()
	h.step(h.message(2, 9, "@ztapi_bot original marker"))
	h.step(h.message(3, 9, "still failing"), h.message(4, 10, "HTTP 503 on Codex"))
	u := h.message(5, 9, "please explain")
	u.Message.ReplyToMessage = &Message{From: &User{ID: h.cfg.BotID, IsBot: true}}
	h.step(u)
	if h.provider.calls != 2 || len(h.sent) != 2 {
		t.Fatal("undirected messages were processed")
	}
	data, err := common.Marshal(h.provider.inputs[1])
	if err != nil || !strings.Contains(string(data), "original marker") || strings.Contains(string(data), "still failing") {
		t.Fatal("explicit reply lost authorized history or inherited chatter")
	}
	var count int64
	if err := h.db.Model(&inbox{}).Where("update_id IN ? AND state = ? AND text = ?", []int64{3, 4}, "done", "").Count(&count).Error; err != nil || count != 2 {
		t.Fatal("ignored content was not durably consumed")
	}
}

func TestLegacyUndispatchedGroupAdmissionIsNotReplayed(t *testing.T) {
	h := newHarness(t)
	h.enable()
	u := h.message(2, 9, "@ztapi_bot synthetic prior group update")
	if err := h.worker.ingest(context.Background(), []Update{u}); err != nil {
		t.Fatal(err)
	}
	h.now = h.now.Add(time.Second)
	h.restart()
	h.step(u)
	var reply outbox
	if err := h.db.Take(&reply, "key = ?", replyKey(2)).Error; err != nil || reply.State != "suppressed" || len(h.sent) != 0 || h.provider.calls != 0 {
		t.Fatal("a previous receiver's undispatched group admission was replayed")
	}
}
