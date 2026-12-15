package support

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/support/bridgeapi"
	"gorm.io/gorm"
)

// Deterministic exchanges are not model calls and do not appear in the
// supplier expense reader. The original request idempotency key is reserved
// before any action is sent to the main service.
type supportActionExchange struct {
	ID        string    `gorm:"primaryKey;size:64"`
	UserID    int       `gorm:"not null;index:idx_support_action_user_time"`
	Hash      string    `gorm:"size:64;not null"`
	Result    string    `gorm:"type:text;not null"`
	CreatedAt time.Time `gorm:"not null;index:idx_support_action_user_time"`
}

func (supportActionExchange) TableName() string { return "support_action_exchanges" }

func denySupportActionKey(tx *gorm.DB, id string) error {
	var n int64
	if err := tx.Model(&supportActionExchange{}).Where("id = ?", id).Count(&n).Error; err != nil {
		return err
	}
	if n != 0 {
		return ErrConflict
	}
	return nil
}

func (h *handler) trySiteSupportAction(w http.ResponseWriter, r *http.Request, user int, conversation string, in messageInput, human bool) bool {
	if in.Image != nil || Redact(in.Content) != in.Content {
		return false
	}
	input, ok := bridgeapi.DetectAction(in.Content)
	if !ok {
		return false
	}
	if in.RequestID != "" && (input.Action != bridgeapi.ReconcileRequest || input.ID != in.RequestID) {
		fail(w, 400, "support_action_identifier_conflict")
		return true
	}
	ctx := r.Context()
	id := keyFor(user, "message", in.IdempotencyKey)
	hash, err := messagePayloadHash(conversation, strings.TrimSpace(in.Content), "", in.RequestID)
	if err != nil {
		storeFailure(w, err)
		return true
	}
	now := h.cfg.Now().UTC()
	replay, err := h.store.startActionExchange(ctx, user, conversation, id, hash, now, human)
	if human && errors.Is(err, ErrHumanHandoff) {
		return false
	}
	if err != nil {
		if errors.Is(err, ErrBusy) {
			fail(w, 409, "support_action_in_progress")
		} else {
			storeFailure(w, err)
		}
		return true
	}
	if replay != nil {
		send(w, 200, replay)
		return true
	}
	result, err := h.cfg.Actions.ExecuteAction(ctx, input)
	if err != nil {
		result = bridgeapi.ActionResult{State: "unavailable"}
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	escalated := false
	if input.Action == bridgeapi.CheckUSDTTransaction && result.State == "unmatched_on_receiving_address" ||
		input.Action == bridgeapi.ReconcileRequest && result.State == "still_pending" {
		subject := "请求即时核账仍待核"
		if input.Action == bridgeapi.CheckUSDTTransaction {
			subject = "USDT 充值未匹配订单"
		}
		// Use the existing notification-backed ticket path, never include the
		// user's diagnostic message or third-party account details.
		_, ticketErr := h.store.CreateTicket(cleanup, user, TicketInput{
			ConversationID: conversation, Subject: subject, Content: "待核单号：" + input.ID,
			IdempotencyKey: keyFor(user, input.Action, strings.ToLower(input.ID)),
		}, h.cfg.Now().UTC())
		escalated = ticketErr == nil
	}
	out, err := h.store.finishActionExchange(cleanup, conversation, id, in.Content, FormatSupportActionReply(input, result, escalated), h.cfg.Now().UTC())
	if err != nil {
		storeFailure(w, err)
		return true
	}
	send(w, 200, out)
	return true
}

func (s *Store) startActionExchange(ctx context.Context, user int, conversation, id, hash string, now time.Time, human bool) (*SendResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var replay *SendResult
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var existing supportActionExchange
		if err := tx.Take(&existing, "id = ?", id).Error; err == nil {
			if existing.Hash != hash || existing.UserID != user {
				return ErrConflict
			}
			if existing.Result == "" {
				return ErrBusy
			}
			replay = new(SendResult)
			return common.UnmarshalJsonStr(existing.Result, replay)
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if human {
			return ErrHumanHandoff
		}
		var n int64
		if err := tx.Model(&Conversation{}).Where("id = ? AND user_id = ?", conversation, user).Count(&n).Error; err != nil {
			return err
		}
		if n != 1 {
			return ErrNotFound
		}
		if err := tx.Model(&Ticket{}).Where("conversation_id = ? AND status IN ?", conversation, []string{"open", "in_progress"}).Count(&n).Error; err != nil {
			return err
		}
		if n != 0 {
			return ErrHumanHandoff
		}
		for _, guard := range []struct{ table, where string }{
			{"support_calls", "idempotency_key = ?"}, {"support_ticket_actions", "id = ?"},
			{"support_active_calls", "conversation_id = ?"},
		} {
			value := id
			if guard.table == "support_active_calls" {
				value = conversation
			}
			if err := tx.Table(guard.table).Where(guard.where, value).Count(&n).Error; err != nil {
				return err
			}
			if n > 0 {
				return ErrConflict
			}
		}
		if err := tx.Model(&supportActionExchange{}).Where("user_id = ? AND created_at > ?", user, now.Add(-time.Minute)).Count(&n).Error; err != nil {
			return err
		}
		if n >= 6 {
			return ErrRateLimited
		}
		if err := tx.Model(&Message{}).Where("conversation_id = ?", conversation).Count(&n).Error; err != nil {
			return err
		}
		if n >= 490 {
			return ErrRateLimited
		}
		return tx.Create(&supportActionExchange{ID: id, UserID: user, Hash: hash, CreatedAt: now}).Error
	})
	return replay, err
}

func (s *Store) finishActionExchange(ctx context.Context, conversation, id, question, reply string, now time.Time) (SendResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := SendResult{
		Message: Message{ConversationID: conversation, Role: "user", Content: Redact(strings.TrimSpace(question)), CreatedAt: now},
		Reply:   Message{ConversationID: conversation, Role: "assistant", Content: reply, CreatedAt: now},
	}
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&out.Message).Error; err != nil {
			return err
		}
		if err := tx.Create(&out.Reply).Error; err != nil {
			return err
		}
		raw, err := common.Marshal(out)
		if err != nil {
			return err
		}
		update := tx.Model(&supportActionExchange{}).Where("id = ? AND result = ''", id).Update("result", string(raw))
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected != 1 {
			return ErrConflict
		}
		return tx.Model(&Conversation{}).Where("id = ?", conversation).Update("updated_at", now).Error
	})
	return out, err
}
