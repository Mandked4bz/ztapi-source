package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	b "github.com/QuantumNous/new-api/support/bridgeapi"
	"gorm.io/gorm"
	"slices"
	"strconv"
	"strings"
	"time"
)

type aiButton struct {
	Label string `json:"text"`
	Data  string `json:"callback_data"`
}
type InlineKeyboardMarkup struct {
	Rows [][]aiButton `json:"inline_keyboard"`
}

func button(label, data string) aiButton { return aiButton{label, "ai:" + data} }
func keyboard(items ...aiButton) (out InlineKeyboardMarkup) {
	for _, i := range items {
		out.Rows = append(out.Rows, []aiButton{i})
	}
	return
}
func (w *Worker) sayAI(ctx context.Context, id int64, text string, buttons ...aiButton) error {
	data := map[string]any{"chat_id": id, "text": text, "disable_web_page_preview": true}
	if len(buttons) > 0 {
		data["reply_markup"] = keyboard(buttons...)
	}
	var sent Message
	return w.client.call(ctx, "sendMessage", data, &sent)
}
func (w *Worker) answerAI(ctx context.Context, j aiJob, text string) {
	if j.Callback == "" {
		w.sayAI(ctx, j.Sender, text)
		return
	}
	var ok bool
	w.client.call(ctx, "answerCallbackQuery", map[string]string{"callback_query_id": j.Callback, "text": text}, &ok)
}

var homeButton = button("返回免费客服", "support")
var chooseAI = button("AI 对话", "ai")
var chooseImage = button("AI 生图", "img")

const boundHomeReply = "你的 Telegram 已绑定 ZTAPI 账号。当前是免费客服，直接提问不收费。\n账号设置：\n" + bindingURL
const freeHomeReply = "已返回免费客服，后续直接提问不收费。"

func closeAIButton(gen string) aiButton { return button("关闭 AI 消费", "off:"+digestAI(gen)[:24]) }

// Recheck eligibility at delivery time. Never attach controls to claim,
// account details, user-generated text or a group reply.
func (w *Worker) homeButtons(ctx context.Context, row outbox, text string) []aiButton {
	if w.ai == nil || w.cfg.Bridge == nil || row.ChatID <= 0 || !(row.Kind == "notice" && text == freeHomeReply || row.Kind == "account" && text == boundHomeReply) {
		return nil
	}
	var nav []aiButton
	if b.AIEnabled() {
		r, err := w.aiRead(ctx, row.ChatID, b.AIInput{Op: "catalog"})
		if err == nil && r.Bound && b.AIEnabled() {
			if r.AI.Key == nil || r.AI.Key.Disabled == "" {
				nav = []aiButton{chooseAI, chooseImage}
			}
			if r.AI.Key != nil {
				nav = append(nav, closeAIButton(r.BindingGeneration))
			}
			return nav
		}
	}
	if r, err := w.aiRead(ctx, row.ChatID, b.AIInput{Op: "status"}); err == nil && r.Bound && r.AI.Key != nil {
		return []aiButton{closeAIButton(r.BindingGeneration)}
	}
	return nil
}

func quoteID(m b.AIModel) string {
	raw, _ := json.Marshal(m)
	return digestAI(string(raw))
}

func modelCallback(m b.AIModel, gen string, index int) string {
	action := "m:" + m.ID
	if index >= 0 {
		action = fmt.Sprintf("o:%s:%d", m.ID, index)
	}
	return action + ":" + digestAI(gen)[:12] + ":" + quoteID(m)[:12]
}

const unavailableGrant = "暂时无法核实 AI 授权状态，本次未调用未扣费，请稍后重试或在官网客服中心核对。"
const pausedGrant = "付费 AI 当前暂未开放，本次未调用未扣费。可在首页或官网客服中心关闭 AI 消费。"
const staleGrant = "授权已撤销或已切换，本次未调用未扣费。请发送 /ai 刷新菜单。"
const staleModel = "该模型当前已禁用或不在授权范围内，本次未调用未扣费，请刷新菜单重选。"
const stalePrice = "模型报价或规格已更新，本次未调用未扣费，请按最新报价重新选择并确认。"

func (w *Worker) showModels(ctx context.Context, j aiJob, models []b.AIModel, gen string) {
	family := strings.TrimPrefix(j.Data, "f:")
	var list []aiButton
	seen := map[string]bool{}
	for _, m := range models {
		if len(m.Options) > 0 {
			if j.Command == "img" {
				list = append(list, button(m.ID, modelCallback(m, gen, -1)))
			}
			continue
		}
		if j.Command == "img" {
			continue
		}
		if strings.HasPrefix(j.Data, "f:") {
			if m.Family == family {
				tag := "纯文本"
				if m.Vision {
					tag = "可识图"
				}
				list = append(list, button(m.ID+" · "+tag, modelCallback(m, gen, -1)))
			}
		} else if !seen[m.Family] {
			list = append(list, button(m.Family, "f:"+m.Family))
			seen[m.Family] = true
		}
	}
	if j.Command != "img" {
		list = append(list, chooseImage)
	} else {
		list = append(list, chooseAI)
	}
	w.sayAI(ctx, j.Sender, "选择模型免费，发送问题按本人余额计费。返回免费客服后可关闭 AI 消费。", append(list, homeButton)...)
}
func (w *Worker) cancelAI(sender int64) error {
	return w.db.Model(&aiDraft{}).Where("sender=? AND state='ready'", sender).Updates(map[string]any{"state": "cancelled", "input": nil}).Error
}
func (w *Worker) handleAI(ctx context.Context, j aiJob) {
	id := j.Sender
	if j.Command != "key" && !strings.HasPrefix(j.Data, "off:") && activeSlot(w.db, id) != nil {
		return
	}
	// End the Telegram spinner before any bridge I/O, including all rejection paths.
	if j.Callback != "" {
		w.answerAI(ctx, j, "已收到")
		j.Callback = ""
	}
	say := func(s string, buttons ...aiButton) { w.sayAI(ctx, id, s, buttons...) }
	if slices.Contains([]string{"support", "key", "new", "ai", "img", "models", "revoke"}, j.Data) {
		j.Command = j.Data
	}
	stale := func(msg string) {
		w.cancelAI(id)
		w.db.Where("sender=?", id).Delete(&aiSession{})
		say(msg, homeButton)
	}
	unknown := func() { w.cancelAI(id); say(unavailableGrant) }
	var s aiSession
	if err := w.db.Where("sender=?", id).Take(&s).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		unknown()
		return
	}
	// Compatibility for a previously queued return; fresh exits commit at ingest.
	if j.Command == "support" {
		if err := w.db.Transaction(func(tx *gorm.DB) error { return exitAI(tx, id) }); err != nil {
			say("切回免费客服失败，请重新点击返回，暂勿发送任务。", homeButton)
			return
		}
		say(freeHomeReply, w.homeButtons(ctx, outbox{ChatID: id, Kind: "notice"}, freeHomeReply)...)
		return
	}
	if j.Command == "new" {
		if w.cancelAI(id) != nil {
			return
		}
		if w.db.Model(&aiSession{}).Where("sender=?", id).Updates(map[string]any{"history": nil, "pending": nil, "intent": nil}).Error == nil {
			say("已清空 AI 上下文和待确认任务。")
		}
		return
	}
	off := strings.HasPrefix(j.Data, "off:")
	if j.Data == "revoke" {
		say("旧按钮已失效，请返回首页核对。")
		return
	}
	if off || j.Command == "key" || !b.AIEnabled() {
		r, e := w.aiRead(ctx, id, b.AIInput{Op: "status"})
		if e != nil {
			unknown()
			return
		}
		if !r.Bound || r.AI.Key == nil {
			if s.Generation != "" || off {
				stale(staleGrant)
				return
			}
			say("当前未确认有效授权，请在官网核对绑定，或发送 /ai 查看是否开放。", homeButton)
			return
		}
		gen := r.BindingGeneration
		if off && j.Data != "off:"+digestAI(gen)[:24] || j.Generation != "" && j.Generation != gen && (off || j.Text == "revoke") {
			say("授权已变更，本次未撤销。请返回首页核实。")
			return
		}
		if off || j.Command == "key" && j.Text == "revoke" {
			if _, err := w.aiCall(ctx, id, b.AIInput{Op: "revoke", Generation: gen}); err != nil {
				w.cancelAI(id)
				say("未能确认撤销，请稍后在首页或官网核对。")
				return
			}
			w.cancelAI(id)
			w.db.Where("sender=?", id).Delete(&aiSession{})
			say("已关闭付费 AI，免费客服仍可使用。")
			return
		}
		if j.Command != "key" {
			w.cancelAI(id)
			say(pausedGrant)
			return
		}
		if s.Generation != gen {
			if w.cancelAI(id) != nil {
				unknown()
				return
			}
			s = aiSession{Sender: id, Generation: gen}
			if w.saveAIState(id, &s) != nil {
				unknown()
				return
			}
		}
		msg := "付费 AI 当前暂未开放，已有授权仍可关闭。"
		if b.AIEnabled() && r.AI.Key.Disabled == "" {
			mode := s.Mode
			if mode == "" {
				mode = "免费客服"
			}
			msg = "付费 AI 已开启 · 余额 " + b.Dual(b.Amount(r.AI.Balance)) + " · " + mode
		}
		say(msg, closeAIButton(gen), homeButton)
		return
	}
	if p, ticket, ok := strings.Cut(j.Data, ":"); ok && (p == "agree" || p == "draw" || p == "skip") {
		if len(ticket) != 32 {
			say(staleGrant)
			return
		}
		op := "accept"
		if p == "skip" {
			op = "decline"
		}
		if _, err := w.aiCall(ctx, id, b.AIInput{Op: op, Task: digestAI(ticket)}); err != nil {
			say("授权卡已失效或不可用，请重新发送 /ai。")
			return
		}
		if op == "decline" {
			say("未开启付费 AI。免费客服仍可使用。")
			return
		}
		j = aiJob{Sender: id, Command: "ai"}
		if p == "draw" {
			j.Command = "img"
		}
		say("已开启 AI 消费。可随时在首页关闭。")
	}
	r, e := w.aiRead(ctx, id, b.AIInput{Op: "catalog"})
	if e != nil {
		unknown()
		return
	}
	if !r.Bound {
		// A removed UID cannot read the catalog but may still revoke.
		status, err := w.aiRead(ctx, id, b.AIInput{Op: "status"})
		if err != nil {
			unknown()
			return
		}
		if status.Bound && status.AI.Key != nil {
			w.cancelAI(id)
			say(pausedGrant)
			return
		}
	} else if r.AI.Key != nil && r.AI.Key.Disabled != "" {
		w.cancelAI(id)
		say(pausedGrant)
		return
	}
	if r.Bound && r.AI.Key == nil && slices.Contains([]string{"ai", "img", "key", "models"}, j.Command) {
		offer, err := w.aiCall(ctx, id, b.AIInput{Op: "offer"})
		if err != nil || offer.BindingGeneration != r.BindingGeneration || len(offer.AI.Consent) != 32 {
			unknown()
			return
		}
		p := "agree:"
		if j.Command == "img" {
			p = "draw:"
		}
		say("开启付费 AI？仅限本私聊。选模后发送消息将按展示单价从绑定的本人 ZTAPI 余额扣费；生图和改图另行确认。可随时在首页关闭。授权卡 5 分钟有效。", button("同意使用本人余额并继续", p+offer.AI.Consent), button("返回免费客服", "skip:"+offer.AI.Consent))
		return
	}
	if !r.Bound || r.AI.Key == nil {
		if s.Generation != "" || j.Data != "" {
			stale(staleGrant)
			return
		}
		say("付费 AI 暂不可用。请核对账号绑定和开放范围：\nhttps://ztapi.vip/console/support", homeButton)
		return
	}
	gen := r.BindingGeneration
	if s.Generation != gen {
		if w.cancelAI(id) != nil {
			return
		}
		s = aiSession{Sender: id, Generation: gen}
		if w.saveAIState(id, &s) != nil {
			return
		}
		if j.Command == "" && !strings.HasPrefix(j.Data, "f:") {
			stale(staleGrant)
			return
		}
	}
	if j.Generation != "" && gen != j.Generation {
		stale(staleGrant)
		return
	}
	if j.Command == "resend" || strings.HasPrefix(j.Data, "r:") {
		w.resendAI(ctx, j, gen, strings.TrimPrefix(j.Data, "r:"))
		return
	}
	if strings.HasPrefix(j.Data, "x:") {
		w.db.Model(&aiDraft{}).Where("sender=? AND generation=? AND id=? AND state='ready'", id, gen, j.Data[2:]).Updates(map[string]any{"state": "cancelled", "input": nil})
		w.answerAI(ctx, j, "确认卡已关闭。")
		return
	}
	if strings.HasPrefix(j.Data, "c:") {
		var d aiDraft
		var q b.AIInput
		if w.db.Where("id=? AND sender=? AND generation=? AND state='ready' AND expires_at>?", j.Data[2:], id, gen, w.now()).Take(&d).Error != nil || json.Unmarshal(d.Input, &q) != nil || q.Generation != gen {
			w.answerAI(ctx, j, "已处理或已过期，不重复扣费。")
			return
		}
		pos := slices.IndexFunc(r.AI.Models, func(m b.AIModel) bool { return m.ID == q.Model })
		if pos < 0 {
			stale(staleModel)
			return
		}
		m := r.AI.Models[pos]
		validSpec := len(m.Options) == 0 && d.Ratio == "" && q.Size == "" && q.Quality == "" && (len(q.Media) == 0 || m.Vision) && needsUsageConfirmation(q)
		if q.Version != m.Version || d.Quote != quoteID(m) || !validSpec && !slices.ContainsFunc(m.Options, func(o b.AIOption) bool {
			return o.Ratio == d.Ratio && o.Size == q.Size && o.Quality == q.Quality && o.Price != "" && (len(q.Media) == 0 || o.EditPrice != "")
		}) {
			stale(stalePrice)
			return
		}
		w.dispatchAI(ctx, j, q, d.Ratio, d.ID)
		return
	}
	if j.Command == "models" || j.Command == "ai" || j.Command == "img" && (j.Text == "" || s.Mode != "img") || strings.HasPrefix(j.Data, "f:") {
		if w.cancelAI(id) != nil {
			return
		}
		s = aiSession{Sender: id, Generation: gen, Mode: "select"}
		if j.Command == "img" && (j.Text != "" || j.File.ID != "") {
			s.Intent, _ = json.Marshal(j)
			s.Until = w.now().Add(10 * time.Minute)
		}
		if w.saveAIState(id, &s) != nil {
			return
		}
		w.showModels(ctx, j, r.AI.Models, gen)
		return
	}
	mid := s.Model
	idx := -1
	selectModel := strings.HasPrefix(j.Data, "m:") || strings.HasPrefix(j.Data, "o:")
	if selectModel {
		parts := strings.Split(j.Data, ":")
		if parts[0] == "m" && len(parts) != 4 || parts[0] == "o" && len(parts) != 5 {
			stale(stalePrice)
			return
		}
		if parts[len(parts)-2] != digestAI(gen)[:12] {
			stale(staleGrant)
			return
		}
		mid = parts[1]
		if parts[0] == "o" {
			var err error
			idx, err = strconv.Atoi(parts[2])
			if err != nil || idx < 0 {
				stale(stalePrice)
				return
			}
		}
	} else if j.Data != "" {
		return
	}
	pos := slices.IndexFunc(r.AI.Models, func(m b.AIModel) bool { return m.ID == mid })
	if pos < 0 {
		stale(staleModel)
		return
	}
	m := r.AI.Models[pos]
	if selectModel {
		if idx >= len(m.Options) || j.Data != modelCallback(m, gen, idx) {
			stale(stalePrice)
			return
		}
		if w.cancelAI(id) != nil {
			return
		}
		var intent aiJob
		resume := len(s.Intent) > 0 && s.Until.After(w.now()) && json.Unmarshal(s.Intent, &intent) == nil && intent.Sender == id
		s = aiSession{Sender: id, Generation: gen, Mode: "ai", Model: m.ID, Version: m.Version}
		if len(m.Options) > 0 {
			if idx < 0 || idx >= len(m.Options) {
				var items []aiButton
				for i, o := range m.Options {
					label := o.Ratio + " · " + o.Size + " " + o.Quality + " " + b.Dual(o.Price)
					if o.Metered {
						label = "预留 " + label
					}
					items = append(items, button(label, modelCallback(m, gen, i)))
				}
				say(m.ID+" · 选择规格", append(items, homeButton)...)
				return
			}
			o := m.Options[idx]
			s.Size = o.Size
			s.Quality = o.Quality
			s.Mode = "img"
			if w.saveAIState(id, &s) != nil {
				return
			}
			if resume {
				w.aiPrompt(ctx, intent, s, m)
				return
			}
			instructions := "发送画面描述"
			if o.EditPrice != "" {
				instructions += "或一张 PNG/JPEG 参考图与修改要求"
			}
			say(mid+" · "+o.Ratio+" · "+o.Size+" · "+o.Quality+"\n"+instructions+"，确认报价后才生成。", chooseImage, homeButton)
			return
		}
		if w.saveAIState(id, &s) != nil {
			return
		}
		vision := "纯文本"
		if m.Vision {
			vision = "可识图"
		}
		say(mid+" · "+vision+"\n"+m.Price+"\n发送即按量扣除本人余额。发送问题或文件，/new 清空上下文。", homeButton)
		return
	}
	if s.Version != m.Version || s.Mode == "" {
		stale(stalePrice)
		return
	}
	w.aiPrompt(ctx, j, s, m)
}
func (w *Worker) aiPrompt(ctx context.Context, j aiJob, s aiSession, m b.AIModel) {
	say := func(text string, buttons ...aiButton) { w.sayAI(ctx, j.Sender, text, buttons...) }
	q := b.AIInput{Generation: s.Generation, Model: m.ID, Version: m.Version, Text: j.Text, Size: s.Size, Quality: s.Quality}
	if len(s.History) > 0 && json.Unmarshal(s.History, &q.History) != nil {
		return
	}
	studio := len(m.Options) > 0
	var option b.AIOption
	if studio {
		for _, o := range m.Options {
			if o.Size == s.Size && o.Quality == s.Quality {
				option = o
			}
		}
		if option.Price == "" {
			say("请重选画室规格。", chooseImage)
			return
		}
	}
	f := j.File
	if len(s.Pending) > 0 {
		if w.db.Model(&aiSession{}).Where("sender=?", j.Sender).Update("pending", nil).Error != nil {
			return
		}
		if f.ID == "" {
			if !s.Until.After(w.now()) || json.Unmarshal(s.Pending, &f) != nil {
				say("附件已过期，请重新发送。")
				return
			}
		}
	}
	if f.ID != "" {
		if f.limit() == 0 || f.Bytes > f.limit() || studio && f.limit() != 3<<20 {
			say("附件格式或大小不支持，未调用模型。")
			return
		}
		if studio && option.EditPrice == "" {
			say("该模型不支持改图，请切换画室模型。", chooseImage)
			return
		}
		if !studio && !m.Vision && f.limit() == 3<<20 {
			say("该模型仅支持文字，请切换识图模型。", chooseAI)
			return
		}
		if q.Text == "" {
			data, _ := json.Marshal(f)
			if w.db.Model(&s).Updates(map[string]any{"pending": data, "until": w.now().Add(10 * time.Minute)}).Error == nil {
				say("请在 10 分钟内回复具体要求。")
			}
			return
		}
		data, e := w.client.downloadAI(ctx, f)
		if e != nil || attach(&q, f, data, m.Vision, studio) != nil || w.hasCredentials(q.Text) {
			say("无法安全读取附件。请检查格式、大小或敏感内容；扫描或加密 PDF 请改发截图。")
			return
		}
	}
	if q.Text == "" || w.hasCredentials(q.Text) || b.Credential(q.Text) {
		say("请发送不含凭据的文字。")
		return
	}
	if !studio && !needsUsageConfirmation(q) {
		w.dispatchAI(ctx, j, q, "", "")
		return
	}
	if w.cancelAI(j.Sender) != nil {
		return
	}
	raw, _ := json.Marshal(q)
	id := digestAI(fmt.Sprintf("%d:%d:%d", j.Sender, j.ID, j.Message))[:32]
	d := aiDraft{ID: id, Quote: quoteID(m), Sender: j.Sender, Generation: q.Generation, Input: raw, Ratio: option.Ratio, State: "ready", ExpiresAt: w.now().Add(10 * time.Minute)}
	if w.saveAIState(j.Sender, &d) != nil {
		return
	}
	if !studio {
		say(m.ID+" · 长对话或大附件\n"+m.Price+"\n按实际用量从本人余额扣费，含上下文，非封顶价。", button("确认按量发送", "c:"+id), button("取消", "x:"+id))
		return
	}
	mode, price := "文生图", option.Price
	if len(q.Media) > 0 {
		mode = "参考图改图"
		price = option.EditPrice
	}
	label := "预计扣费 "
	if option.Metered {
		label = "按量结算，预留 "
	}
	say(fmt.Sprintf("%s · %s\n%s · %s · %s\n%s%s", m.ID, mode, option.Ratio, s.Size, s.Quality, label, b.Dual(price)), button("确认生成", "c:"+id), button("切换比例或模型", "img"), button("取消", "x:"+id))
}

// A friction guard, not a token estimator or a spending cap.
func needsUsageConfirmation(q b.AIInput) bool {
	n := len(q.Text)
	for _, turn := range q.History {
		n += len(turn.Question) + len(turn.Answer)
	}
	return n > 8<<10 || len(q.Media) > 256<<10
}
