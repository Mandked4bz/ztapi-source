// Copyright (C) 2026 QuantumNous. SPDX-License-Identifier: AGPL-3.0-or-later
package telegram

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/support"
	"github.com/QuantumNous/new-api/support/bridgeapi"
	"golang.org/x/text/unicode/norm"
	"gorm.io/gorm"
)

const grayPrivacyReply = "这张图片没有通过本地隐私检查，未发送给模型。请遮盖密钥、二维码、个人账户和账单信息后重发清晰截图，或用文字描述报错。"
const grayLimitReply = "提问过于频繁，请稍后再试。"

var grayProduct = regexp.MustCompile(`(?i)千问|通义|智谱|豆包|\b(?:cherry[ _-]?studio|claude[ _-]?(?:code|desktop)|openai(?:[ _-]?sdk)?|anthropic(?:[ _-]?sdk)?|codex|cursor|cline|roo[ _-]?code|openclaw|opencode|chatbox|chatgpt|deepseek|gemini|qwen|glm|grok|kimi|minimax|gpt|claude|sonnet|haiku|opus)(?:[0-9]+[a-z]?)?\b`)
var grayProtocol = regexp.MustCompile(`(?i)/v1/(?:chat/completions|messages|responses|models|embeddings)\b|/v1beta/models/`)
var graySupplement = regexp.MustCompile(`(?i)补充|还是不行|依然不行|也不行|仍然|试过了|如下|用的是|刚才那个|windows|linux|macos`)
var grayImageEvidence = regexp.MustCompile(`(?i)报错|错误|异常|失败|超时|无法连接|中转地址|接口地址|配置|环境变量|base[ _-]?url|invalid|error|failed|timeout|timed out|unauthori[sz]ed|forbidden|bad gateway|not found|connection refused|\b(?:http\s*[/0-9.:-]*\s*)?[45][0-9]{2}\b`)

var splitSecretPrefix = regexp.MustCompile(`(?i)(?:sk[-_]|bearer|basic|bind_|ghp_|github_pat_|eyJ)[a-z0-9_./+=-]{7,}`)
var labeledPublicID = regexp.MustCompile(`(?i)\brequest[ _-]?id\s*[:=]\s*([a-z0-9_-]+)`)
var grayMention = regexp.MustCompile(`@[a-zA-Z0-9_]+`)

func unsafeImageText(w *Worker, s string) bool {
	if strings.IndexFunc(s, unsafeOCRRune) >= 0 {
		return true
	}
	s = norm.NFKC.String(s)
	compact := strings.Join(strings.Fields(s), "")
	withoutPublicIDs := labeledPublicID.ReplaceAllStringFunc(s, func(m string) string {
		if bridgeapi.ValidPublicRequestID(labeledPublicID.FindStringSubmatch(m)[1]) {
			return "public request reference"
		}
		return m
	})
	return w.hasCredentials(s) || w.hasCredentials(compact) || publicPrivateField.MatchString(s) || publicPrivateField.MatchString(compact) || privateImageRecord.MatchString(s) || privateImageRecord.MatchString(compact) || opaqueImageSecret.MatchString(withoutPublicIDs) || splitSecretPrefix.MatchString(compact)
}
func (w *Worker) isGray(r inbox) bool {
	return r.IsGroup && w.cfg.GrayChatID < 0 && r.ChatID == w.cfg.GrayChatID
}

// No message body, file reference or recognized text lives in the rate ledger.
type grayAdmission struct {
	UpdateID        int64     `gorm:"primaryKey;autoIncrement:false"`
	SenderID        int64     `gorm:"index:gray_sender_time,priority:1"`
	At              time.Time `gorm:"index:gray_sender_time,priority:2"`
	Approved        bool
	Troubleshooting bool
	ImageDigest     string
}

func (grayAdmission) TableName() string { return "telegram_support_gray_admissions" }

type grayMedia struct {
	id           int64
	image        *support.ImageInput
	text, digest string
}

func (w *Worker) initGrayAdmission(ctx context.Context) error {
	if w.cfg.GrayChatID == 0 {
		return nil
	}
	if w.cfg.GrayChatID > 0 || w.cfg.LocalOCR == nil || w.cfg.GrayProvider == nil || w.cfg.GrayChannelID <= 0 ||
		w.cfg.GrayModel == "" || w.cfg.GraySupplier == "" {
		return errors.New("invalid Telegram gray admission configuration")
	}
	return w.db.WithContext(ctx).AutoMigrate(&grayAdmission{})
}

func (w *Worker) reserveGray(ctx context.Context, r inbox) (bool, error) {
	now := w.now()
	// A single SQLite write statement serializes competing workers/senders.
	// Commit before getFile. A crash during inspection burns one slot, never
	// authorizes an uninspected file and never repeats the inspection on replay.
	res := w.db.WithContext(ctx).Exec(`INSERT INTO telegram_support_gray_admissions (update_id,sender_id,at,approved,image_digest)
		SELECT ?,?,?,0,'' WHERE (SELECT count(*) FROM telegram_support_gray_admissions WHERE sender_id=? AND at>?)<3
		AND (SELECT count(*) FROM telegram_support_gray_admissions WHERE sender_id=? AND at>?)<15
		ON CONFLICT(update_id) DO NOTHING`, r.UpdateID, r.SenderID, now, r.SenderID, now.Add(-time.Minute), r.SenderID, now.Add(-time.Hour))
	return res.RowsAffected == 1, res.Error
}

func (w *Worker) ingestWithAdmission(ctx context.Context, updates []Update) error {
	db := w.db.WithContext(ctx)
	if !w.grayReady {
		if err := w.initGrayAdmission(ctx); err != nil {
			return err
		}
		w.grayReady = true
	}
	if len(updates) == 0 {
		return nil
	}
	var state cursor
	if db.Take(&state, "id = ?", 1).Error != nil {
		return errors.New("Telegram cursor unavailable")
	}
	for _, u := range updates {
		if u.UpdateID < state.Offset {
			continue
		}
		if u.UpdateID < 0 || u.UpdateID == math.MaxInt64 {
			return errors.New("invalid Telegram update")
		}
		if w.cfg.AdmitWrite != nil && w.cfg.AdmitWrite() != nil {
			return errors.New("Telegram admission temporarily unavailable")
		}
		r := w.capture(u)
		row, notice, media, approved, err := w.admitGroup(ctx, r, u)
		if err != nil {
			return errors.New("Telegram group admission unavailable")
		}
		if approved && w.cfg.AdmitWrite != nil && w.cfg.AdmitWrite() != nil {
			return errors.New("Telegram admission temporarily unavailable")
		}
		if err = db.Transaction(func(tx *gorm.DB) error {
			// Admission, held reply and cursor commit together; never move a newer cursor back.
			x := tx.Model(&cursor{}).Where("id = 1 AND offset <= ?", u.UpdateID).Update("offset", u.UpdateID+1)
			if x.Error != nil || x.RowsAffected == 0 {
				return x.Error
			}
			if approved {
				trouble := ordinaryContext(row) && (grayTrouble.MatchString(row.Text) || grayImageEvidence.MatchString(row.Text) || grayOCRIsTrouble(media.text) || row.ContextFollowup)
				res := tx.Model(&grayAdmission{}).Where("update_id = ? AND sender_id = ?", u.UpdateID, row.SenderID).Updates(map[string]any{"approved": true, "image_digest": media.digest, "troubleshooting": trouble})
				if res.Error != nil || res.RowsAffected != 1 {
					return errors.New("missing gray admission reservation")
				}
			}
			return w.routeUpdate(ctx, tx, u, row, notice)
		}); err != nil {
			return errors.New("Telegram updates were not durably admitted")
		}
		if media.image != nil {
			w.grayImages[u.UpdateID%int64(len(w.grayImages))] = media
		}
		state.Offset = u.UpdateID + 1
	}
	return nil
}

func (w *Worker) admitGroup(ctx context.Context, r inbox, u Update) (inbox, string, grayMedia, bool, error) {
	empty := inbox{UpdateID: r.UpdateID, CreatedAt: r.CreatedAt, State: "done"}
	var none grayMedia
	reject := func(msg string) (inbox, string, grayMedia, bool, error) {
		if msg != "" {
			empty.ChatID, empty.MessageID, empty.ThreadID = r.ChatID, r.MessageID, r.ThreadID
		}
		return empty, msg, none, false, nil
	}
	if clean, hint, ok := w.groupAI(r, u.Message); ok {
		return clean, hint, none, false, nil
	}
	if !r.IsGroup {
		return r, "", none, false, nil
	}
	hasMedia := u.Message != nil && (u.Message.Document != nil || len(u.Message.Photo) > 0)
	if !hasMedia && groupControl(r.Command) {
		return r, "", none, false, nil
	}
	if !r.Directed || w.stopRequested(r.Text) {
		return reject("")
	}
	if !w.isGray(r) {
		if hasMedia {
			return reject("")
		}
		return r, "", none, false, nil
	}
	if !w.freshContext(r) || r.MessageID <= 0 || r.SenderID == w.cfg.BotID {
		return reject("")
	}
	enabled, err := w.enabled(ctx, r.ChatID)
	if err != nil {
		return empty, "", none, false, err
	}
	if !enabled {
		return reject("")
	}
	if r.Credential {
		return reject(credentialReply)
	}
	if r.Text == privateInputOmitted || privateGroupInput(r.Text) {
		return reject(privateReply)
	}
	var disabling int64
	db := w.db.WithContext(ctx)
	if err = db.Model(&inbox{}).Where("chat_id = ? AND sender_id = ? AND update_id < ? AND command = ? AND state = ? AND credential = ?", r.ChatID, w.cfg.OwnerID, r.UpdateID, "support_off", "queued", false).Limit(1).Count(&disabling).Error; err != nil {
		return empty, "", none, false, err
	}
	if disabling != 0 {
		return reject("")
	}
	// A read-only precheck avoids classifying throttled traffic. The atomic
	// reservation below rechecks both windows; chatter never consumes a slot.
	var limited bool
	now := w.now()
	if err = db.Raw(`SELECT (SELECT COUNT(*) FROM telegram_support_gray_admissions WHERE sender_id=? AND at>?)>=3
		OR (SELECT COUNT(*) FROM telegram_support_gray_admissions WHERE sender_id=? AND at>?)>=15`, r.SenderID, now.Add(-time.Minute), r.SenderID, now.Add(-time.Hour)).Scan(&limited).Error; err != nil {
		return empty, "", none, false, err
	}
	if limited {
		return reject(grayLimitReply)
	}
	_, recent, err := w.grayPrior(ctx, r)
	if err != nil {
		return empty, "", none, false, err
	}
	if r.Command == "" && strings.HasPrefix(strings.TrimSpace(r.Text), "/") && !grayProtocol.MatchString(strings.Fields(r.Text)[0]) {
		return reject("")
	}
	ok, err := w.reserveGray(ctx, r)
	if err != nil {
		return empty, "", none, false, err
	}
	if !ok {
		return reject(grayLimitReply)
	}
	if r.Invalid {
		return reject(imageReply)
	}
	media := none
	if hasMedia {
		if r.FileID == "" || r.Command != "" {
			return reject(grayPrivacyReply)
		}
		media, err = w.inspectGrayMedia(ctx, r)
		if ctx.Err() != nil {
			return empty, "", none, false, ctx.Err()
		}
		if err != nil {
			return reject(grayPrivacyReply)
		}
	}
	r.ContextPrepared = true
	r.ContextFollowup = recent && (hasMedia || graySupplement.MatchString(r.Text) || grayProduct.MatchString(r.Text))
	return r, "", media, true, nil
}

func grayOCRIsTrouble(s string) bool {
	s = norm.NFKC.String(s)
	return grayImageEvidence.MatchString(s) || grayImageEvidence.MatchString(strings.Join(strings.Fields(s), ""))
}

func (w *Worker) inspectGrayMedia(ctx context.Context, r inbox) (grayMedia, error) {
	ctx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	if w.cfg.LocalOCR == nil || !w.routeFor(r).vision || (w.cfg.AdmitWrite != nil && w.cfg.AdmitWrite() != nil) {
		return grayMedia{}, errUnsafeImage
	}
	source, err := w.client.DownloadImage(ctx, r.FileID)
	if err != nil {
		return grayMedia{}, errUnsafeImage
	}
	safe, err := canonicalGrayImage(ctx, source)
	if err != nil {
		return grayMedia{}, errUnsafeImage
	}
	// Inspect exactly the canonical pixels that will later accompany the text.
	copy := *safe
	// An uncertain first read cannot be superseded without this worker's full
	// privacy policy, including configured credentials. Neither read is logged.
	ctx = context.WithValue(ctx, grayOCRPrivacyKey{}, func(s string) bool { return unsafeImageText(w, s) })
	text, err := w.cfg.LocalOCR(ctx, &copy)
	if errors.Is(err, errPrivateMedia) {
		return grayMedia{}, errPrivateMedia
	}
	if err != nil || ctx.Err() != nil || !trustOCRText(text) {
		return grayMedia{}, errUnsafeImage
	}
	if unsafeImageText(w, text) {
		return grayMedia{}, errPrivateMedia
	}
	digest := sha256.Sum256([]byte(safe.DataBase64))
	return grayMedia{id: r.UpdateID, image: safe, text: strings.TrimSpace(text), digest: hex.EncodeToString(digest[:])}, nil
}

func (w *Worker) approvedGrayMedia(ctx context.Context, r inbox, proof grayAdmission) (grayMedia, error) {
	if proof.ImageDigest == "" || r.UpdateID < 0 {
		return grayMedia{}, errUnsafeImage
	}
	slot := &w.grayImages[r.UpdateID%int64(len(w.grayImages))]
	if slot.id == r.UpdateID && slot.digest == proof.ImageDigest && slot.image != nil {
		media := *slot
		*slot = grayMedia{}
		return media, nil
	}
	media, err := w.inspectGrayMedia(ctx, r)
	if err != nil || media.digest != proof.ImageDigest {
		return grayMedia{}, errUnsafeImage
	}
	return media, nil
}
