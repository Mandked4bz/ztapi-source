// Copyright (C) 2026 QuantumNous. SPDX-License-Identifier: AGPL-3.0-or-later
package telegram

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/support"
	"github.com/QuantumNous/new-api/support/bridgeapi"
)

const syntheticPublicID = "bc805c91-265c-41b6-809b-d8f258f6b3af"

func grayFixture(t *testing.T, fn func(bridgeapi.Request) (bridgeapi.Result, error)) (*harness, inbox) {
	t.Helper()
	h := newHarness(t)
	h.cfg.GrayChatID = -100100
	h.cfg.GrayProvider, h.cfg.GrayChannelID = &fakeProvider{}, 19
	h.cfg.GrayModel, h.cfg.GraySupplier = support.HaikuModel, "xcloud"
	h.cfg.LocalOCR = func(context.Context, *support.ImageInput) (string, error) { return "", nil }
	h.bridge(fn)
	if err := h.db.Create(&group{ChatID: h.cfg.GrayChatID, Enabled: true}).Error; err != nil {
		t.Fatal(err)
	}
	return h, inbox{UpdateID: 77, SenderID: 23, ChatID: h.cfg.GrayChatID, MessageID: 11, ThreadID: 4, IsGroup: true}
}

func grayHandle(t *testing.T, h *harness, row inbox) {
	t.Helper()
	if ok, err := h.worker.grayWorkflow(context.Background(), row); !ok || err != nil {
		t.Fatalf("workflow not handled: %v", err)
	}
}

func grayDrain(t *testing.T, h *harness) {
	t.Helper()
	if err := h.worker.flush(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestGraySnapshotGroupNoticeFollowsReceipt(t *testing.T) {
	for _, scenario := range []string{"sent", "unbound", "rebound", "blocked", "unknown", "429"} {
		t.Run(scenario, func(t *testing.T) {
			h, row := grayFixture(t, func(r bridgeapi.Request) (bridgeapi.Result, error) {
				if r.TelegramID != 23 {
					t.Fatal("snapshot used claimed identity")
				}
				switch r.Action {
				case "private_account_snapshot":
					return bridgeapi.Result{Bound: scenario != "unbound", BindingGeneration: "one", AccountSnapshot: &bridgeapi.AccountSnapshot{UserID: 888, BalanceU: "123.45", Requests: []bridgeapi.Diagnosis{{RequestID: "fixture-req", Model: "zt-model", Summary: "forbidden-detail"}}}}, nil
				case "binding_status":
					gen := "one"
					if scenario == "rebound" {
						gen = "two"
					}
					return bridgeapi.Result{Bound: true, BindingGeneration: gen}, nil
				}
				t.Fatal("unexpected bridge action")
				return bridgeapi.Result{}, nil
			})
			row.Text = "查我的余额"
			grayHandle(t, h, row)
			var count int64
			if err := h.db.Model(&outbox{}).Where("state = ?", "pending").Count(&count).Error; err != nil || count != 0 {
				t.Fatal("legacy rollback can dispatch a gray payload")
			}
			transport := h.client.http.Transport
			failed := false
			if scenario == "blocked" || scenario == "unknown" {
				h.client.http.Transport = testTransport(func(r *http.Request) (*http.Response, error) {
					if !failed {
						failed = true
						if scenario == "blocked" {
							return testResponse(403, `{"ok":false,"error_code":403}`), nil
						}
						return testResponse(200, "truncated"), nil
					}
					return transport.RoundTrip(r)
				})
			}
			if scenario == "429" {
				h.sendFailures = 1
				h.retryAfter = 30
			}
			grayDrain(t, h)
			if scenario == "429" {
				grayDrain(t, h)
				if len(h.sent) != 0 || len(h.attempts) != 1 {
					t.Fatal("announced or retried during backoff")
				}
				h.now = h.now.Add(31 * time.Second)
				grayDrain(t, h)
			}
			grayDrain(t, h)
			success := scenario == "sent" || scenario == "429"
			if success && (len(h.sent) != 2 || h.sent[0].ChatID != row.SenderID || !strings.Contains(h.sent[0].Text, "123.45") || !strings.Contains(h.sent[0].Text, "fixture-req") || strings.Contains(h.sent[0].Text, "forbidden-detail") || h.sent[0].Reply.MessageID != 0) {
				t.Fatal("missing verified private delivery")
			}
			if !success && len(h.sent) != 1 {
				t.Fatal("failure not routed to a single generic notice")
			}
			last := h.sent[len(h.sent)-1]
			if last.ChatID != row.ChatID || last.Reply.MessageID != row.MessageID || strings.Contains(last.Text, "123.45") || strings.Contains(last.Text, "fixture-req") || strings.Contains(last.Text, "已发至私聊") != success || (!success && !strings.Contains(last.Text, "/start")) {
				t.Fatal("public notice not tied to private receipt")
			}
			grayHandle(t, h, row)
			grayDrain(t, h)
			if len(h.sent) > 2 || (!success && len(h.sent) != 1) {
				t.Fatal("update replay duplicated notification")
			}
		})
	}
}

func TestGrayPublicDiagnosisAllowlistAndScope(t *testing.T) {
	lookups := 0
	h, row := grayFixture(t, func(r bridgeapi.Request) (bridgeapi.Result, error) {
		if r.Action == "public_model_health" {
			return bridgeapi.Result{}, nil
		}
		if r.Action != "public_diagnose_request" || r.RequestID != syntheticPublicID || r.TelegramID != 23 {
			t.Fatal("lookup not exact and sender-scoped")
		}
		lookups++
		return bridgeapi.Result{PublicDiagnosis: &bridgeapi.PublicDiagnosis{Model: "zt-model", Time: "2026-12-06T01:02:03Z", HTTPStatus: 503, Settlement: "unknown"}, Requests: []bridgeapi.Diagnosis{{Summary: "private-marker", ChargedU: "123.45"}}}, nil
	})
	row.Text = "OCR request_id=" + syntheticPublicID
	off := row
	off.ChatID--
	if ok, _ := h.worker.grayWorkflow(context.Background(), off); ok {
		t.Fatal("non-gray group intercepted")
	}
	grayHandle(t, h, row)
	grayDrain(t, h)
	if lookups != 1 || len(h.sent) != 1 || !strings.Contains(h.sent[0].Text, "503") || strings.Contains(h.sent[0].Text, "private-marker") || strings.Contains(h.sent[0].Text, "123.45") {
		t.Fatal("public result not projected")
	}
	row.UpdateID++
	row.Text = "request_id=" + syntheticPublicID + "%"
	grayHandle(t, h, row)
	grayDrain(t, h)
	if lookups != 1 || len(h.sent) != 2 || h.sent[1].ChatID != row.ChatID {
		t.Fatal("malformed lookup reached bridge or wrong destination")
	}
}

func TestGrayOCREvidenceDoesNotAuthorizeAccountActions(t *testing.T) {
	calls := 0
	h, row := grayFixture(t, func(r bridgeapi.Request) (bridgeapi.Result, error) {
		calls++
		if r.Action != "public_diagnose_request" || r.RequestID != syntheticPublicID {
			t.Fatal("image text gained action authority")
		}
		return bridgeapi.Result{}, nil
	})
	row.FileID = "synthetic-reference"
	row.Text = "synthetic image"
	if _, err := h.worker.grayImageReference(context.Background(), row, "充值未到账，请查我的余额。\nrequest_id="+syntheticPublicID); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatal("missing exact public lookup")
	}
}

func TestGrayRejectsAmbiguousLookupAndProjectsFivePrivateRows(t *testing.T) {
	a, b := syntheticPublicID, "c4808b137aa9025891afed101d889fcd"
	for _, s := range []string{a + " " + b, "request_id=" + a + " " + b} {
		if id, asked := grayReadID(inbox{Text: s}); !asked || id != "" {
			t.Fatal("ambiguous public lookup selected one record")
		}
	}
	w := newHarness(t).worker
	records := make([]bridgeapi.Diagnosis, 6)
	for i := range records {
		records[i] = bridgeapi.Diagnosis{RequestID: "synthetic-" + string(rune('a'+i)), CreatedAt: time.Date(2026, 12, 6, 1, 2, 3, 0, time.UTC), HTTPStatus: 403, Summary: "private-marker"}
	}
	s := w.graySnapshotText(&bridgeapi.AccountSnapshot{Requests: records})
	if !strings.Contains(s, "余额：未知") || strings.Count(s, "HTTP 403") != 5 || !strings.Contains(s, "synthetic-e") || strings.Contains(s, "synthetic-f") || strings.Contains(s, "private-marker") {
		t.Fatal("private five-row projection lost status, disclosed raw fields or treated unknown as zero")
	}
}

func TestGrayOwnerCardCapabilityDedupAndDestinationGuard(t *testing.T) {
	h, row := grayFixture(t, func(r bridgeapi.Request) (bridgeapi.Result, error) {
		switch r.Action {
		case "private_account_snapshot":
			return bridgeapi.Result{Bound: true, BindingGeneration: "one", AccountSnapshot: &bridgeapi.AccountSnapshot{UserID: 888, BalanceU: "123.45"}}, nil
		case "binding_status":
			return bridgeapi.Result{Bound: true, BindingGeneration: "one"}, nil
		}
		return bridgeapi.Result{}, nil
	})
	row.Text = "充值未到账，余额 123.45 U"
	grayHandle(t, h, row)
	grayDrain(t, h)
	var capability string
	for _, m := range h.sent {
		if m.ChatID != h.cfg.OwnerID {
			if strings.Contains(m.Text, "123.45") || strings.Contains(m.Text, "/case_reply") {
				t.Fatal("owner data disclosed")
			}
			continue
		}
		if !strings.Contains(m.Text, "123.45") || !strings.Contains(m.Text, "888") {
			t.Fatal("owner card lacks verified data")
		}
		for i, p := range strings.Fields(m.Text) {
			if p == "/case_reply" && i+1 < len(strings.Fields(m.Text)) {
				capability = strings.Fields(m.Text)[i+1]
			}
		}
	}
	if capability == "" {
		t.Fatal("no case capability")
	}
	row.UpdateID++
	grayHandle(t, h, row)
	grayDrain(t, h)
	var n int64
	h.db.Model(&intake{}).Count(&n)
	if n != 1 {
		t.Fatal("incident duplicated within ten minutes")
	}
	follow := row
	follow.UpdateID++
	follow.Text = "客户端超时怎么设置？"
	if ok, err := h.worker.grayWorkflow(context.Background(), follow); ok || err != nil {
		t.Fatal("open incident muted technical support")
	}
	cmd := inbox{UpdateID: 90, SenderID: h.cfg.OwnerID, ChatID: h.cfg.OwnerID, Command: "case_reply", Text: "/case_reply " + capability + " 请提供客户端版本？"}
	for i := 0; i < 4; i++ {
		bad := cmd
		bad.UpdateID += int64(i)
		switch i {
		case 0:
			bad.SenderID = 8
			bad.ChatID = 8
		case 1:
			bad.ChatID = row.ChatID
			bad.IsGroup = true
		case 2:
			bad.Text = "/case_reply " + capability + " 余额：123.45 U"
		case 3:
			bad.Text = "/case_reply " + capability + " 核对 888"
		}
		if i == 0 {
			if handled, err := h.worker.grayWorkflow(context.Background(), bad); handled || err != nil {
				t.Fatal("non-owner private command intercepted")
			}
		} else {
			grayHandle(t, h, bad)
		}
		grayDrain(t, h)
	}
	var returns int64
	h.db.Model(&outbox{}).Where("kind = ?", "gray_return").Count(&returns)
	if returns != 0 {
		t.Fatal("unauthorized or sensitive return queued")
	}
	cmd.UpdateID = 99
	grayHandle(t, h, cmd)
	var reply outbox
	if err := h.db.Where("kind = ?", "gray_return").Take(&reply).Error; err != nil || reply.ChatID != row.ChatID || reply.ThreadID != row.ThreadID {
		t.Fatal("reply not bound to original topic")
	}
	h.db.Model(&group{}).Where("chat_id = ?", row.ChatID).Update("enabled", false)
	grayDrain(t, h)
	h.db.First(&reply, "key = ?", reply.Key)
	if reply.State != "suppressed" {
		t.Fatal("reply sent after group disabled")
	}
	h.now = h.now.Add(10 * time.Minute)
	row.UpdateID = 123
	h.db.Model(&group{}).Where("chat_id = ?", row.ChatID).Update("enabled", true)
	grayHandle(t, h, row)
	h.db.Model(&intake{}).Count(&n)
	if n != 2 {
		t.Fatal("dedup failed to expire")
	}
}

func TestGrayReceiptWriteCrashAndRollbackSelector(t *testing.T) {
	h, row := grayFixture(t, func(r bridgeapi.Request) (bridgeapi.Result, error) {
		return bridgeapi.Result{Bound: true, BindingGeneration: "one", AccountSnapshot: &bridgeapi.AccountSnapshot{UserID: 888, BalanceU: "1.23"}}, nil
	})
	row.Text = "我的余额"
	grayHandle(t, h, row)
	if err := h.db.Exec("CREATE TRIGGER synthetic_receipt_fault BEFORE UPDATE ON telegram_support_outbox WHEN NEW.state='sent' AND NEW.kind='gray_dm' BEGIN SELECT RAISE(ABORT,'synthetic receipt fault'); END").Error; err != nil {
		t.Fatal(err)
	}
	if err := h.worker.flush(context.Background()); err == nil || len(h.sent) != 1 || h.sent[0].ChatID != row.SenderID {
		t.Fatal("fault did not interrupt after acceptance")
	}
	checkOld := func() {
		t.Helper()
		var n int64
		if err := h.db.Model(&outbox{}).Where("state = ? AND next_attempt_at <= ?", "pending", h.now).Count(&n).Error; err != nil || n != 0 {
			t.Fatal("legacy runner eligible to resend")
		}
	}
	checkOld()
	h.restart()
	grayDrain(t, h)
	grayDrain(t, h)
	checkOld()
	var entry outbox
	if err := h.db.Where("kind = ?", "gray_dm").Take(&entry).Error; err != nil || entry.State != "delivery_unknown" || entry.Attempts != 1 {
		t.Fatal("crash not quarantined")
	}
	if len(h.sent) != 2 || h.sent[1].ChatID != row.ChatID || !strings.Contains(h.sent[1].Text, "/start") || strings.Contains(h.sent[1].Text, "已发至私聊") {
		t.Fatal("unknown receipt announced as success or resent")
	}
}

func TestGrayModelEventRequiresBridgeEvidenceAndDoesNotMuteAI(t *testing.T) {
	escalate := false
	h, row := grayFixture(t, func(r bridgeapi.Request) (bridgeapi.Result, error) {
		switch r.Action {
		case "public_model_health":
			if r.Model != "zt-model" {
				t.Fatal("wrong public model")
			}
			return bridgeapi.Result{PublicHealth: &bridgeapi.PublicHealth{Model: r.Model, Light: "standby", Summary: "untrusted 888 U", Escalate: escalate}}, nil
		case "private_account_snapshot":
			return bridgeapi.Result{}, nil
		}
		t.Fatal("unexpected request")
		return bridgeapi.Result{}, nil
	})
	row.Text = "zt-model 503 怎么配置？"
	check := func(want int64) {
		t.Helper()
		if ok, err := h.worker.grayWorkflow(context.Background(), row); ok || err != nil {
			t.Fatal("incident blocked normal inference")
		}
		var n int64
		if err := h.db.Model(&intake{}).Count(&n).Error; err != nil || n != want {
			t.Fatal("incorrect event count")
		}
		row.UpdateID++
	}
	check(0)
	escalate = true
	check(1)
	row.SenderID++
	check(1)
	row.Text = "zt-model 当前状态？"
	grayHandle(t, h, row)
	grayDrain(t, h)
	for _, m := range h.sent {
		if strings.Contains(m.Text, "untrusted") || strings.Contains(m.Text, "888 U") {
			t.Fatal("arbitrary health text disclosed")
		}
	}
}

func TestGrayPrivateAmountsNeverReachInference(t *testing.T) {
	h, row := grayFixture(t, func(bridgeapi.Request) (bridgeapi.Result, error) { return bridgeapi.Result{}, nil })
	row.Text = "这个错误截图：站内用户 ID：312。客户端怎么配置？"
	for _, group := range []bool{true, false} {
		row.IsGroup = group
		if !group {
			row.ChatID = row.SenderID
		}
		if !group {
			if handled, err := h.worker.grayWorkflow(context.Background(), row); handled || err != nil {
				t.Fatal("unrelated private request intercepted")
			}
			continue
		}
		grayHandle(t, h, row)
		grayDrain(t, h)
		row.UpdateID++
		if strings.Contains(h.worker.grayPrompt(context.Background(), row), "312") {
			t.Fatal("private field in prompt")
		}
	}
}

func TestGrayForgedReceiptNoticeAndPrivateOwnerSnapshot(t *testing.T) {
	h, row := grayFixture(t, func(r bridgeapi.Request) (bridgeapi.Result, error) {
		if r.Action == "private_account_snapshot" {
			return bridgeapi.Result{Bound: true, BindingGeneration: "original", AccountSnapshot: &bridgeapi.AccountSnapshot{UserID: 731, BalanceU: "50.38"}}, nil
		}
		return bridgeapi.Result{Bound: true, BindingGeneration: "replacement"}, nil
	})
	row.Text = "转人工"
	grayHandle(t, h, row)
	fake := h.worker.grayEnvelope(row, "gray_notice", graySent)
	fake.Key = "dm-result:missing-parent"
	if err := h.db.Create(&fake).Error; err != nil {
		t.Fatal(err)
	}
	grayDrain(t, h)
	seen := false
	for _, m := range h.sent {
		if m.ChatID == h.cfg.OwnerID {
			seen = true
		}
		if strings.Contains(m.Text, "50.38") || strings.Contains(m.Text, "731") || strings.Contains(m.Text, "已发至私聊") {
			t.Fatal("stale owner snapshot or forged receipt released")
		}
	}
	if !seen {
		t.Fatal("redaction suppressed the whole owner event")
	}
}

func TestGrayOCRRequestIDUsesPublicWorkflowBeforeInference(t *testing.T) {
	for _, mode := range []string{"technical", "fabrication", "model_failure"} {
		t.Run(mode, func(t *testing.T) {
			ocr := "HTTP 503 request_id=" + syntheticPublicID + "\nsynthetic-untrusted-marker"
			events := []string{}
			h, p, _ := grayHarness(t, func(context.Context, *support.ImageInput) (string, error) {
				events = append(events, "ocr")
				return ocr, nil
			})
			h.bridge(func(r bridgeapi.Request) (bridgeapi.Result, error) {
				if r.Action == "public_diagnose_request" {
					if r.RequestID != syntheticPublicID || r.TelegramID != 19 {
						t.Fatal("wrong lookup scope")
					}
					events = append(events, "lookup")
					return bridgeapi.Result{PublicDiagnosis: &bridgeapi.PublicDiagnosis{Model: "zt-model", Time: "2026-12-06T00:00:00Z", HTTPStatus: 503, Settlement: "pending"}, Requests: []bridgeapi.Diagnosis{{Summary: "hidden-private-marker"}}}, nil
				}
				return bridgeapi.Result{}, nil
			})
			p.fn = func(_ context.Context, in support.ProviderInput) (support.ProviderResult, error) {
				events = append(events, "model")
				if in.Image == nil {
					t.Fatal("missing screenshot")
				}
				raw, err := base64.StdEncoding.DecodeString(in.Image.DataBase64)
				if err != nil {
					t.Fatal("bad image encoding")
				}
				img, _, err := image.Decode(bytes.NewReader(raw))
				if err != nil {
					t.Fatal("bad image")
				}
				src, _, err := image.Decode(bytes.NewReader(h.fileData))
				if err != nil || src.Bounds() != img.Bounds() {
					t.Fatal("image incomplete")
				}
				for y := 0; y < src.Bounds().Dy(); y++ {
					for x := 0; x < src.Bounds().Dx(); x++ {
						a, b, c, d := src.At(x, y).RGBA()
						e, f, g, h := img.At(x, y).RGBA()
						if a != e || b != f || c != g || d != h {
							t.Fatal("changed canonical pixels")
						}
					}
				}
				var sys, user strings.Builder
				for _, m := range in.Messages {
					body, ok := m.Content.(string)
					if !ok {
						t.Fatal("unexpected prompt content type")
					}
					if m.Role == "system" {
						sys.WriteString(body)
					} else if m.Role == "user" {
						user.WriteString(body)
					}
				}
				if !strings.Contains(sys.String(), "<trusted_public_diagnosis>") || !strings.Contains(sys.String(), "zt-model") || !strings.Contains(sys.String(), "HTTP 503") || strings.Contains(sys.String(), "待核") || strings.Contains(sys.String(), "synthetic-untrusted-marker") || strings.Contains(sys.String(), "hidden-private-marker") || !strings.Contains(user.String(), ocr) || !strings.Contains(user.String(), "fixture-caption") {
					t.Fatal("public evidence, screenshot caption and OCR were not kept in their correct roles")
				}
				switch mode {
				case "model_failure":
					return support.ProviderResult{Outcome: "upstream_error"}, errors.New("synthetic failure")
				case "fabrication":
					return support.ProviderResult{Outcome: "completed", Content: "已结算并扣款 123.45 U"}, nil
				}
				return support.ProviderResult{Outcome: "completed", Content: "check_endpoint"}, nil
			}
			caption := "@ztapi_bot fixture-caption"
			if mode == "technical" {
				caption += " request_id=" + syntheticPublicID
			}
			u := grayPhoto(h, 2, 19, caption)
			h.step(u)
			h.step(u)
			if strings.Join(events, ",") != "ocr,lookup,model" || p.calls != 1 || h.provider.calls != 0 {
				t.Fatal("wrong lookup/inference sequence or duplicate dispatch")
			}
			var replies []string
			for _, m := range h.sent {
				if m.ChatID == u.Message.Chat.ID {
					replies = append(replies, m.Text)
				}
			}
			if len(replies) != 1 || !strings.Contains(replies[0], "HTTP 503") || !strings.Contains(replies[0], bindingURL) || strings.Contains(replies[0], "结算") || strings.Contains(replies[0], "待核") || strings.Contains(replies[0], "123.45") || strings.Contains(replies[0], "hidden-private-marker") {
				t.Fatal("missing or corrupted deterministic public diagnosis")
			}
			if mode == "technical" && !strings.Contains(replies[0], "接口地址") {
				t.Fatal("verified model guidance missing")
			}
		})
	}
}

func TestGrayImageRequestIDCannotBypassPrivacyGate(t *testing.T) {
	h, p, _ := grayHarness(t, func(context.Context, *support.ImageInput) (string, error) {
		return "HTTP 403 request_id=" + syntheticPublicID + "\n账户余额：123.45 U", nil
	})
	lookups := 0
	h.bridge(func(r bridgeapi.Request) (bridgeapi.Result, error) {
		if r.Action == "public_diagnose_request" {
			lookups++
		}
		return bridgeapi.Result{}, nil
	})
	h.step(grayPhoto(h, 2, 19, "@ztapi_bot"))
	if lookups != 0 || p.calls != 0 || h.provider.calls != 0 {
		t.Fatal("recognized request ID bypassed privacy gate")
	}
}

func TestGrayGroupSnapshotAndPrivateOwnerResolveEndToEnd(t *testing.T) {
	h, row := grayFixture(t, func(r bridgeapi.Request) (bridgeapi.Result, error) {
		if r.Action == "private_account_snapshot" || r.Action == "binding_status" {
			return bridgeapi.Result{Bound: true, BindingGeneration: "fixture-generation", AccountSnapshot: &bridgeapi.AccountSnapshot{UserID: 732, BalanceU: "5.81"}}, nil
		}
		return bridgeapi.Result{}, nil
	})
	balance := h.message(1, row.SenderID, "@ztapi_bot 查我的余额")
	balance.Message.Chat.ID = row.ChatID
	h.step(balance)
	if len(h.sent) != 2 || h.sent[0].ChatID != row.SenderID || !strings.Contains(h.sent[0].Text, "5.81") || h.provider.calls != 0 {
		t.Fatal("private account workflow invoked inference or misrouted result")
	}
	escalate := h.message(2, row.SenderID, "@ztapi_bot 转人工")
	escalate.Message.Chat.ID = row.ChatID
	h.step(escalate)
	var ticket intake
	if err := h.db.Where("sender_id = ?", row.SenderID).Take(&ticket).Error; err != nil {
		t.Fatal("missing private incident")
	}
	h.step(h.private(3, h.cfg.OwnerID, "/case_resolve "+ticket.ID))
	if err := h.db.Take(&ticket, "id = ?", ticket.ID).Error; err != nil || ticket.Status != "resolved" {
		t.Fatal("private owner resolution failed")
	}
	var reply outbox
	if err := h.db.Take(&reply, "kind = ?", "gray_return").Error; err != nil || reply.ChatID != row.ChatID || reply.State != "sent" {
		t.Fatal("owner resolution not delivered to original group")
	}
	h.step(h.private(4, h.cfg.OwnerID, "/case_reply "+ticket.ID+" 请提供版本。"))
	var n int64
	if err := h.db.Model(&outbox{}).Where("kind = ?", "gray_return").Count(&n).Error; err != nil || n != 1 {
		t.Fatal("closed capability accepted additional reply")
	}
	for _, s := range h.sent {
		if s.ChatID < 0 && (strings.Contains(s.Text, "5.81") || strings.Contains(s.Text, ticket.ID)) {
			t.Fatal("group received private data")
		}
	}
}

func TestGrayUnrelatedPrivateKeepsLegacyWorkflow(t *testing.T) {
	actions := map[string]int{}
	h, _ := grayFixture(t, func(r bridgeapi.Request) (bridgeapi.Result, error) {
		actions[r.Action]++
		return bridgeapi.Result{}, nil
	})
	h.step(h.private(1, 73, "客户端怎么配置？"))
	h.step(h.private(2, 73, "/diagnose "+syntheticPublicID))
	h.step(h.private(3, 73, "/handoff 请联系人工"))
	var entry intake
	if err := h.db.Where("sender_id = ?", 73).Take(&entry).Error; err != nil || entry.ID != "TG123456789-3" || entry.EventKey != "" {
		t.Fatal("unrelated private handoff changed")
	}
	if h.provider.calls != 1 || h.cfg.GrayProvider.(*fakeProvider).calls != 0 || actions["binding_status"] != 2 || actions["public_diagnose_request"] != 0 || actions["public_model_health"] != 0 || actions["private_account_snapshot"] != 0 {
		t.Fatal("unrelated private traffic reached gray dependencies")
	}
	var n int64
	if err := h.db.Model(&outbox{}).Where("state = ? OR kind LIKE ?", grayReady, "gray%").Count(&n).Error; err != nil || n != 0 {
		t.Fatal("unrelated private traffic created gray outbox rows")
	}
}
