package telegram

import (
	"context"
	"encoding/json"
	"fmt"
	b "github.com/QuantumNous/new-api/support/bridgeapi"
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
var chooseAI = button("多模态对话", "ai")
var chooseImage = button("原生画室", "img")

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

const staleGrant = "授权已撤销或已切换，本次未调用未扣费。请在官网核对授权后刷新菜单。"
const staleModel = "该模型当前已禁用或不在 Key 权限内，本次未调用未扣费，请刷新菜单重选。"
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
	w.sayAI(ctx, j.Sender, "选择模型后按当前 Key 计费。", append(list, homeButton)...)
}
func (w *Worker) cancelAI(sender int64) error {
	return w.db.Model(&aiDraft{}).Where("sender=? AND state='ready'", sender).Updates(map[string]any{"state": "cancelled", "input": nil}).Error
}
func (w *Worker) handleAI(ctx context.Context, j aiJob) {
	id := j.Sender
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
		say(msg, chooseAI, chooseImage)
	}
	var s aiSession
	w.db.Where("sender=?", id).Take(&s)
	if j.Command == "support" || j.Command == "new" {
		if w.cancelAI(id) != nil {
			return
		}
		if j.Command == "support" {
			if w.db.Where("sender=?", id).Delete(&aiSession{}).Error == nil {
				var nav []aiButton
				if r, err := w.aiCall(ctx, id, b.AIInput{Op: "status"}); err == nil && r.AI.Key != nil {
					nav = []aiButton{chooseAI, chooseImage}
				}
				say("已返回免费客服。", nav...)
			}
			return
		}
		if w.db.Model(&aiSession{}).Where("sender=?", id).Updates(map[string]any{"history": nil, "pending": nil, "intent": nil}).Error == nil {
			say("已清空 AI 上下文和待确认任务。")
		}
		return
	}
	if j.Command == "revoke" || j.Command == "key" && j.Text == "revoke" {
		if s.Generation == "" {
			say("请先用 /key 核实当前授权。")
			return
		}
		if _, e := w.aiCall(ctx, id, b.AIInput{Op: "revoke", Generation: s.Generation}); e != nil {
			say("未能确认撤销，请在官网核对。")
			return
		}
		w.cancelAI(id)
		w.db.Where("sender=?", id).Delete(&aiSession{})
		say("已撤销机器人授权，原 Key 保留。")
		return
	}
	r, e := w.aiCall(ctx, id, b.AIInput{Op: "catalog"})
	if e != nil || r.AI.Key == nil {
		if s.Generation != "" || j.Data != "" {
			stale(staleGrant)
			return
		}
		say("授权不可用，请在 https://ztapi.vip/console/support 绑定或更换 Key。请勿发送密钥。", homeButton)
		return
	}
	gen := r.BindingGeneration
	if s.Generation != gen {
		if w.cancelAI(id) != nil {
			return
		}
		s = aiSession{Sender: id, Generation: gen}
		if w.db.Save(&s).Error != nil {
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
	if j.Command == "key" {
		k := r.AI.Key
		mode := s.Mode
		if mode == "" {
			mode = "免费客服"
		}
		say(k.Name+" · "+k.Prefix+"… · 余额 "+b.Dual(b.Amount(r.AI.Balance))+" · "+mode, button("立即撤销 Key 授权", "revoke"), homeButton)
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
		if q.Version != m.Version || d.Quote != quoteID(m) || !slices.ContainsFunc(m.Options, func(o b.AIOption) bool {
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
		if w.db.Save(&s).Error != nil {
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
			if w.db.Save(&s).Error != nil {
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
		if w.db.Save(&s).Error != nil {
			return
		}
		vision := "纯文本"
		if m.Vision {
			vision = "可识图"
		}
		say(mid+" · "+vision+"\n"+m.Price+"\n使用自有 Key 按量计费。发送问题或文件，/new 清空上下文。", homeButton)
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
	if !studio {
		w.dispatchAI(ctx, j, q, "", "")
		return
	}
	if w.cancelAI(j.Sender) != nil {
		return
	}
	raw, _ := json.Marshal(q)
	id := digestAI(fmt.Sprintf("%d:%d:%d", j.Sender, j.ID, j.Message))[:32]
	d := aiDraft{ID: id, Quote: quoteID(m), Sender: j.Sender, Generation: q.Generation, Input: raw, Ratio: option.Ratio, State: "ready", ExpiresAt: w.now().Add(10 * time.Minute)}
	if w.db.Create(&d).Error != nil {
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
