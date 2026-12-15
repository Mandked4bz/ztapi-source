// Copyright (C) 2026 QuantumNous. SPDX-License-Identifier: AGPL-3.0-or-later
package telegram

import (
	"context"
	"regexp"
	"strings"
	"time"
)

const continuationWindow = 2 * time.Minute

var contextMentions = regexp.MustCompile(`@[A-Za-z][A-Za-z0-9_]{4,31}`)

// An already-addressed question may use context from this participant and topic.
// History never authorizes a new undirected group turn.
var grayTrouble = regexp.MustCompile(`(?i)用不了|发不出去|没反应|一直转圈|卡死|卡住|断流|连不上|怎么填|怎么配|不可用|接入|排障|帮.{0,4}看.{0,6}截图`)

func (w *Worker) grayPrior(ctx context.Context, r inbox) (string, bool, error) {
	var p struct {
		Text            string
		Date            int64
		Troubleshooting bool
	}
	db := w.db.WithContext(ctx).Table("telegram_support_inbox AS i").Select("i.text, i.date, a.troubleshooting").
		Joins("JOIN telegram_support_gray_admissions AS a ON a.update_id = i.update_id AND a.sender_id = i.sender_id").
		Where("i.chat_id = ? AND i.thread_id = ? AND i.sender_id = ? AND i.update_id < ? AND a.approved = ?", r.ChatID, r.ThreadID, r.SenderID, r.UpdateID, true).
		Order("i.update_id DESC").Limit(1).Find(&p)
	if db.Error != nil || db.RowsAffected == 0 {
		return "", false, db.Error
	}
	recent := p.Troubleshooting && p.Date <= r.Date && !time.Unix(p.Date, 0).Before(w.now().Add(-continuationWindow)) && !w.hasCredentials(p.Text) && !privateGroupInput(p.Text)
	if !recent {
		return "", false, nil
	}
	return p.Text, true, nil
}

func (w *Worker) freshContext(row inbox) bool {
	date := time.Unix(row.Date, 0)
	return !date.Before(w.now().Add(-continuationWindow)) && !date.Before(w.startedAt.Add(-30*time.Second)) && !date.After(w.now().Add(30*time.Second))
}

func ordinaryContext(row inbox) bool {
	text := strings.TrimSpace(contextMentions.ReplaceAllString(row.Text, ""))
	return row.Command == "" && !row.OtherTarget && !row.Credential && !row.Invalid && !row.Sensitive && !strings.HasPrefix(text, "/") && !rememberIntent.MatchString(text) && !handoffIntent.MatchString(text) && !accountIntent.MatchString(text) && text != "忘记我的偏好"
}
