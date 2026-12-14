package support

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/stretchr/testify/require"
)

func TestTicketAlertPersistsAndRetriesWithoutDuplicateOutbox(t *testing.T) {
	s := testStore(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 1, 2, 3, 0, time.UTC)
	c, err := s.CreateConversation(ctx, 8, "ticket-alert-conversation", now)
	require.NoError(t, err)
	in := TicketInput{ConversationID: c.ID, IdempotencyKey: "ticket-alert-one", Category: TicketCategoryRC62,
		Subject: "step_01 <client>", Content: "state: & < >\nAuthorization: Bearer TEST_TOKEN_123456"}
	ticket, err := s.CreateTicket(ctx, 8, in, now)
	require.NoError(t, err)
	again, err := s.CreateTicket(ctx, 8, in, now)
	require.NoError(t, err)
	require.Equal(t, ticket.ID, again.ID)
	in.Category = ""
	_, err = s.CreateTicket(ctx, 8, in, now)
	require.ErrorIs(t, err, ErrConflict)
	var count int64
	require.NoError(t, s.db.Model(&ticketAlert{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	calls := 0
	name := func(_ context.Context, uid int) (string, error) {
		require.Equal(t, 8, uid)
		return "local_<tester>", nil
	}
	send := func(ctx context.Context, message string) TicketAlertResult {
		_, deadline := ctx.Deadline()
		require.True(t, deadline)
		calls++
		require.Contains(t, message, "[客户端内测 · RC62]")
		require.Contains(t, message, "2026-12-15 09:02:03")
		require.Contains(t, message, "local_&lt;tester&gt; · UID 8")
		require.Contains(t, message, "state: &amp; &lt; &gt;")
		require.NotContains(t, message, "TEST_TOKEN_123456")
		require.Contains(t, message, fmt.Sprintf("/support/tickets?ticket=%d", ticket.ID))
		if calls == 1 {
			return TicketAlertResult{Rejected: true, RetryAfter: 7 * time.Second}
		}
		return TicketAlertResult{MessageID: 42}
	}
	delay, err := s.deliverTicketAlert(ctx, name, send, now)
	require.NoError(t, err)
	require.Equal(t, 7*time.Second, delay)
	_, err = s.deliverTicketAlert(ctx, name, send, now.Add(6*time.Second))
	require.NoError(t, err)
	require.Equal(t, 1, calls)
	_, err = s.deliverTicketAlert(ctx, name, send, now.Add(7*time.Second))
	require.NoError(t, err)
	var row ticketAlert
	require.NoError(t, s.db.Where("ticket_id = ?", ticket.ID).Take(&row).Error)
	require.Equal(t, "sent", row.State)
	require.Equal(t, 42, row.MessageID)
	require.Equal(t, 2, row.Attempts)
}

func TestTicketAlertDoesNotReplayUnknownDeliveryAndCapsHTML(t *testing.T) {
	s := testStore(t)
	ctx, now := context.Background(), time.Now().UTC()
	c, err := s.CreateConversation(ctx, 8, "ticket-alert-unknown", now)
	require.NoError(t, err)
	ticket, err := s.CreateTicket(ctx, 8, TicketInput{ConversationID: c.ID, IdempotencyKey: "ticket-alert-unknown-1",
		Subject: strings.Repeat("<", 150), Content: strings.Repeat("&><😀", 1000)}, now)
	require.NoError(t, err)
	name := func(context.Context, int) (string, error) { return "fixture", nil }
	calls := 0
	send := func(_ context.Context, body string) TicketAlertResult {
		calls++
		require.Less(t, len(utf16.Encode([]rune(body))), 3500)
		require.Contains(t, body, "[常规工单]")
		return TicketAlertResult{}
	}
	_, err = s.deliverTicketAlert(ctx, name, send, now)
	require.NoError(t, err)
	_, err = s.deliverTicketAlert(ctx, name, send, now.Add(time.Hour))
	require.NoError(t, err)
	require.Equal(t, 1, calls)
	var row ticketAlert
	require.NoError(t, s.db.Where("ticket_id = ?", ticket.ID).Take(&row).Error)
	require.Equal(t, "delivery_unknown", row.State)
}

func TestTicketAccountRateLimitsAcrossConversations(t *testing.T) {
	s := testStore(t)
	ctx, now := context.Background(), time.Now().UTC()
	for i := 0; i < 13; i++ {
		at := now.Add(time.Duration(i/5) * 2 * time.Minute)
		c, err := s.CreateConversation(ctx, 8, fmt.Sprintf("test-rate-conv-%d", i), at)
		require.NoError(t, err)
		in := TicketInput{ConversationID: c.ID, Subject: "rate test", Content: "body", IdempotencyKey: fmt.Sprintf("test-rate-ticket-%d", i)}
		if i == 5 {
			_, err = s.CreateTicket(ctx, 8, in, now)
			require.ErrorIs(t, err, ErrRateLimited)
		}
		_, err = s.CreateTicket(ctx, 8, in, at)
		if i == 12 {
			require.ErrorIs(t, err, ErrRateLimited)
			continue
		}
		require.NoError(t, err)
	}
}
