// Copyright (C) 2026 QuantumNous. SPDX-License-Identifier: AGPL-3.0-or-later
package support

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
)

const TicketCategoryRC62 = "client-beta-rc62"

type ticketAlert struct {
	TicketID    uint      `gorm:"primaryKey;autoIncrement:false"`
	State       string    `gorm:"size:24;not null;index:ix_support_ticket_alert_due,priority:1"`
	NextAttempt time.Time `gorm:"not null;index:ix_support_ticket_alert_due,priority:2"`
	Attempts    int       `gorm:"not null"`
	MessageID   int       `gorm:"not null"`
}

func (ticketAlert) TableName() string { return "support_ticket_alerts" }

type TicketAlertResult struct {
	MessageID  int
	RetryAfter time.Duration
	Rejected   bool
}

type TicketAlertSend func(context.Context, string) TicketAlertResult

var ticketHTML = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
var ticketBeijing = time.FixedZone("Asia/Shanghai", 8*3600)

func ticketAlertPreview(s string, limit int) string {
	s = Redact(s)
	var b strings.Builder
	for _, c := range s {
		part := ticketHTML.Replace(string(c))
		n := len([]rune(part))
		if c > 0xffff {
			n++
		}
		if n > limit {
			b.WriteRune('…')
			break
		}
		b.WriteString(part)
		limit -= n
	}
	return b.String()
}

func ticketAlertBody(t Ticket, username string) string {
	category := "常规工单"
	if t.Category == TicketCategoryRC62 {
		category = "客户端内测 · RC62"
	}
	return fmt.Sprintf("<b>新工单 #%d</b> [%s]\n%s · UID %d\n%s（北京时间）\n<b>%s</b>\n%s\n<a href=\"https://admin.ztapi.vip/support/tickets?ticket=%d\">后台处理工单</a>",
		t.ID, category, ticketAlertPreview(username, 160), t.UserID, t.CreatedAt.In(ticketBeijing).Format("2006-01-02 15:04:05"),
		ticketAlertPreview(t.Subject, 420), ticketAlertPreview(t.Content, 2500), t.ID)
}

// RunTicketAlerts is owned by the same single writer as the ticket store.
// An interrupted external send is not automatically replayed: Telegram has
// no sendMessage idempotency key, so a lost success response can mean delivery.
func (s *Store) RunTicketAlerts(ctx context.Context, username func(context.Context, int) (string, error), send TicketAlertSend, report func(string)) {
	if err := s.db.WithContext(ctx).Model(&ticketAlert{}).Where("state = ?", "sending").Update("state", "delivery_unknown").Error; err != nil {
		report("recovery_failed")
		return
	}
	t := time.NewTicker(time.Second)
	defer t.Stop()
	var pauseUntil time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if time.Now().Before(pauseUntil) {
				continue
			}
			delay, err := s.deliverTicketAlert(ctx, username, send, time.Now().UTC())
			if err != nil && ctx.Err() == nil {
				report("outbox_processing_failed")
			}
			pauseUntil = time.Now().Add(delay)
		}
	}
}

func (s *Store) deliverTicketAlert(ctx context.Context, username func(context.Context, int) (string, error), send TicketAlertSend, now time.Time) (time.Duration, error) {
	db := s.db.WithContext(ctx)
	var row ticketAlert
	err := db.Where("state = ? AND next_attempt <= ?", "queued", now).Order("next_attempt,ticket_id").Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	result := db.Model(&ticketAlert{}).Where("ticket_id = ? AND state = ?", row.TicketID, "queued").
		Updates(map[string]any{"state": "sending", "attempts": gorm.Expr("attempts + 1")})
	if result.Error != nil || result.RowsAffected != 1 {
		return 0, result.Error
	}
	state, delay, messageID := "failed", time.Duration(0), 0
	var ticket Ticket
	err = db.First(&ticket, row.TicketID).Error
	if err == nil {
		var name string
		name, err = username(ctx, ticket.UserID)
		if errors.Is(err, ErrNotFound) {
			name, err = "账号已不可用", nil
		}
		if err == nil {
			sendCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
			response := send(sendCtx, ticketAlertBody(ticket, name))
			cancel()
			messageID, delay = response.MessageID, response.RetryAfter
			switch {
			case messageID > 0:
				state = "sent"
			case delay > 0 && row.Attempts < 2:
				state = "queued"
			case !response.Rejected:
				state = "delivery_unknown"
			}
		}
	}
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) && row.Attempts < 2 {
		state, delay = "queued", time.Second*5*time.Duration(1<<row.Attempts)
	}
	// The outcome is recorded even during graceful shutdown after sending.
	recordCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	set := s.db.WithContext(recordCtx).Model(&ticketAlert{}).Where("ticket_id = ? AND state = ?", row.TicketID, "sending").
		Updates(map[string]any{"state": state, "next_attempt": now.Add(delay), "message_id": messageID})
	return delay, set.Error
}
