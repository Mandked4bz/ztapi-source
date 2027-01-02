package controller

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	b "github.com/QuantumNous/new-api/support/bridgeapi"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"slices"
	"strconv"
	"strings"
	"time"
)

func keyInfo(t *model.Token) b.AIKey {
	k := b.AIKey{ID: t.Id, Name: t.Name, Prefix: t.KeyPrefix, Quota: int64(t.RemainQuota), Unlimited: t.UnlimitedQuota, Expires: t.ExpiredTime, Copyable: t.KeyCiphertext != ""}
	if len(k.Prefix) > 12 {
		k.Prefix = ""
	}
	if b.Credential(k.Name) {
		k.Name = "***"
	}
	if t.ModelLimitsEnabled {
		k.Limits = t.ModelLimits
		if b.Credential(k.Limits) {
			k.Limits = "***"
		}
	}
	switch {
	case t.WorkbenchOnly:
		k.Disabled = "desktop"
	case t.AllowIps != nil && *t.AllowIps != "":
		k.Disabled = "ip"
	case !k.Copyable || len(t.KeyHash) != 64:
		k.Disabled = "legacy"
	case t.Status != common.TokenStatusEnabled || t.ExpiredTime != -1 && t.ExpiredTime <= time.Now().Unix() || !t.UnlimitedQuota && t.RemainQuota <= 0:
		k.Disabled = "inactive"
	}
	return k
}
func aiGroups(u *model.User, t *model.Token) []string {
	g := u.Group
	if t.Group != "" {
		g = t.Group
	}
	groups := service.GetUserUsableGroups(u.Group)
	if g == "auto" {
		return service.GetUserAutoGroup(u.Group)
	}
	if _, ok := groups[g]; !ok {
		return nil
	}
	return []string{g}
}
func aiCatalog(ctx context.Context, u *model.User, t *model.Token) []b.AIModel {
	rows, err := model.ListZTAPIPublicCatalog()
	if err != nil {
		return nil
	}
	return aiProject(model.ProjectZTAPIConnectivityCatalog(ctx, model.FilterZTAPIPublicCatalogByGroups(rows, aiGroups(u, t))), t, model.GetZTAPIRuntimePublication)
}
func aiProject(rows []model.ZTAPIConnectivityCatalogItem, t *model.Token, load func(string) (*model.ZTAPIRuntimePublication, error)) []b.AIModel {
	var out []b.AIModel
	for _, r := range rows {
		if t.ModelLimitsEnabled && !t.GetModelLimitsMap()[r.ModelName] || !slices.Contains([]string{"green", "gray", "standby", "yellow"}, r.ConnectivityStatus) {
			continue
		}
		m := b.AIModel{ID: r.ModelName, Family: r.ProviderFamily, Vision: r.SupportsVision, Version: r.PricingVersion}
		caps := r.ImageCapabilities
		if opts := r.SupportedOptions; caps == nil && r.Modality == "image" && opts != nil {
			caps = &model.ZTAPIPublicImageCapabilities{SupportsEdits: opts.SupportsEdits, RenderOptions: opts.RenderOptions, AllowedRequests: opts.AllowedRequests}
		}
		if caps != nil {
			pub, e := load(m.ID)
			if e != nil || m.Version != fmt.Sprintf("ztapi-snapshot-%d", pub.SnapshotID) {
				continue
			}
			for _, opt := range caps.RenderOptions {
				o := b.AIOption{Size: opt.Size, Quality: opt.Quality, Ratio: opt.AspectRatio}
				if pub.PricePolicy == model.NanoPolicy {
					verified, valid := model.VerifiedS89Nano1KSpecs(strings.TrimPrefix(m.ID, "zt-"))
					if !valid || !slices.ContainsFunc(verified, func(s model.NanoVerifiedSpec) bool {
						return s.AspectRatio == o.Ratio && s.Size == o.Size && s.AllowGeneration && s.AllowEdit
					}) || opt.Resolution != "1K" || opt.Quality != "standard" || len(caps.AllowedRequests) > 0 {
						continue
					}
					for _, rule := range r.PricingRules {
						if ratio := rule.Conditions["aspect_ratio"]; ratio != "" && ratio != o.Ratio {
							continue
						}
						if rule.Conditions["resolution"] == "1K" && rule.BillingUnit == "usd_per_image" {
							o.Price = rule.SaleUSD["image"]
						}
					}
					if caps.SupportsEdits {
						o.EditPrice = o.Price
					}
				} else {
					if m.ID == "zt-gpt-image-2.5-sunburst" && o.Size != "1536x1024" {
						continue
					}
					if !model.IsZTAPIWorkbenchNativeImage(m.ID) || !slices.Contains([]string{"1024x1024", "1024x1536", "1536x1024"}, o.Size) || !slices.Contains([]string{"low", "medium", "high"}, o.Quality) {
						continue
					}
					o.Metered = true
					if q, e := service.TelegramImageReserve(pub, o.Size, o.Quality, "generation"); e == nil && q > 0 {
						o.Price = b.Amount(q)
					}
					if caps.SupportsEdits && m.ID != "zt-gpt-image-2.5-sunburst" {
						if q, e := service.TelegramImageReserve(pub, o.Size, o.Quality, "edit"); e == nil && q > 0 {
							o.EditPrice = b.Amount(q)
						}
					}
				}
				if o.Price != "" {
					m.Options = append(m.Options, o)
				}
			}
			if len(m.Options) == 0 {
				continue
			}
		} else {
			if r.Modality == "image" || r.Modality == "video" {
				continue
			}
			if len(r.TokenPriceRules) == 0 {
				m.Price = b.Pair(r.InputPricePerMillion, r.OutputPricePerMillion)
			} else {
				for _, rule := range r.TokenPriceRules {
					m.Price += strings.Join(rule.Conditions, ",") + " " + b.Pair(rule.SaleUSD["input_tokens"], rule.SaleUSD["output_tokens"]) + "\n"
				}
			}
		}
		// Fingerprint the ordered render options and the actual displayed prices.
		raw, e := json.Marshal(m)
		if e != nil {
			continue
		}
		m.Version += fmt.Sprintf(":%x", sha256.Sum256(raw))
		out = append(out, m)
	}
	return out
}

type aiHandoff struct {
	Marker, Text, Mime string
	Image              []byte
}

func runTelegramAI(ctx context.Context, in b.ActionRequest, gateway http.Handler) b.ActionResult {
	deny := b.ActionResult{State: "unavailable"}
	if !in.Valid() || in.AI == nil {
		return deny
	}
	a := in.AI
	q := a.Input
	if q.Op == "wallet_close" {
		if a.TokenID <= 0 || len(q.Generation) != 64 || a.Hash != model.TelegramWalletHash(a.UserID, q.Generation) {
			return deny
		}
		if model.CloseTelegramWallet(ctx, a.UserID, a.TokenID, q.Generation) != nil {
			return deny
		}
		return b.ActionResult{State: "ok", AI: &b.AIResult{}}
	}
	if !b.AIAllowed(a.UserID) {
		return deny
	}
	u, e := model.GetUserById(a.UserID, false)
	if e != nil || u.Status != common.UserStatusEnabled || model.CheckZTAPIClientTrial(a.UserID, false, "", false) != nil {
		return deny
	}
	out := &b.AIResult{Balance: int64(u.Quota)}
	ok := b.ActionResult{State: "ok", AI: out}
	if q.Op == "wallet_open" && len(q.Generation) == 64 && a.TokenID == 0 && a.Hash == "" {
		var ids []string
		for _, m := range aiCatalog(ctx, u, &model.Token{Group: u.Group}) {
			ids = append(ids, m.ID)
		}
		t, err := model.OpenTelegramWallet(ctx, u, q.Generation, ids)
		if err != nil {
			return deny
		}
		out.Key = &b.AIKey{ID: t.Id}
		out.Hash = t.KeyHash
		return ok
	}
	if q.Op == "list" {
		var tokens []model.Token
		if model.DB.WithContext(ctx).Where("user_id=? AND workbench_only=? AND key_hash NOT LIKE ?", a.UserID, false, model.TelegramWalletPrefix+"%").Order("id desc").Limit(200).Find(&tokens).Error != nil {
			return deny
		}
		out.Keys = []b.AIKey{}
		for i := range tokens {
			out.Keys = append(out.Keys, keyInfo(&tokens[i]))
		}
		return ok
	}
	if a.TokenID <= 0 {
		return deny
	}
	wallet := strings.HasPrefix(a.Hash, model.TelegramWalletPrefix)
	var t *model.Token
	if wallet {
		if !q.Valid() || a.Hash != model.TelegramWalletHash(a.UserID, q.Generation) {
			return deny
		}
		t, e = model.TelegramWallet(ctx, a.UserID, a.TokenID, q.Generation)
		if e != nil || t.Group != u.Group {
			return deny
		}
	} else {
		t, e = model.GetTokenByIds(a.TokenID, a.UserID)
	}
	if e != nil || t.UserId != a.UserID {
		return deny
	}
	k := keyInfo(t)
	if wallet {
		k = b.AIKey{ID: t.Id, Name: "Telegram AI"}
	}
	if k.Disabled != "" || len(aiGroups(u, t)) == 0 {
		return deny
	}
	out.Key = &k
	if q.Op == "bind" {
		out.Hash = t.KeyHash
		return ok
	}
	if a.Hash != t.KeyHash || !q.Valid() {
		return deny
	}
	if q.Op == "status" {
		return ok
	}
	if q.Op == "catalog" {
		out.Models = aiCatalog(ctx, u, t)
		return ok
	}
	if common.RDB == nil || q.Op != "invoke" && q.Op != "lookup" && q.Op != "ack" {
		return deny
	}
	// A result is private to both the website grant and the exact user task.
	key := fmt.Sprintf("tg-ai:v1:%d:%s", a.UserID, q.Task)
	tag := fmt.Sprintf("%x", sha256.Sum256([]byte(q.Generation+a.Hash)))
	record, err := common.RDB.Get(ctx, key).Result()
	if err == nil {
		if record == tag {
			return b.ActionResult{State: "in_progress"}
		}
		prefix := tag + ":settled:"
		if !strings.HasPrefix(record, prefix) {
			return deny
		}
		rid, amount, valid := strings.Cut(strings.TrimPrefix(record, prefix), ":")
		charged, parseErr := strconv.ParseInt(amount, 10, 64)
		if !valid || rid == "" || parseErr != nil || charged < 0 {
			return deny
		}
		out.RequestID, out.Charged = rid, charged
		if q.Op == "ack" {
			// Only the exact completed grant can remove the temporary payload.
			if n, e := common.RDB.Eval(ctx, `if redis.call("GET",KEYS[1])~=ARGV[1] then return 0 end redis.call("DEL",KEYS[2]);return 1`, []string{key, key + ":payload"}, record).Int(); e != nil || n != 1 {
				return deny
			}
			return ok
		}
		payload, e := common.RDB.Get(ctx, key+":payload").Bytes()
		if e == nil {
			var p aiHandoff
			if json.Unmarshal(payload, &p) != nil || p.Marker != record {
				return deny
			}
			out.Text, out.Image, out.Mime = p.Text, p.Image, p.Mime
		}
		// A receipt without payload is not permission to regenerate.
		return ok
	}
	if u.Quota <= 0 || q.Op != "invoke" || strings.TrimSpace(q.Text) == "" || b.Credential(q.Text) {
		return deny
	}
	for _, turn := range q.History {
		if b.Credential(turn.Answer) || b.Credential(turn.Question) {
			return deny
		}
	}
	var selected *b.AIModel
	for _, m := range aiCatalog(ctx, u, t) {
		if m.ID == q.Model && m.Version == q.Version {
			selected = &m
			break
		}
	}
	if selected == nil {
		return deny
	}
	request, err := aiGatewayRequest(ctx, q, *selected)
	if err != nil {
		return deny
	}
	if !wallet {
		raw, err := model.DecryptZTAPITokenKey(t.KeyCiphertext)
		if err != nil || !common.IsValidZTAPIKey(raw) || common.HashZTAPIKey(raw) != t.KeyHash {
			return deny
		}
		request.Header.Set("Authorization", "Bearer "+raw)
		defer request.Header.Del("Authorization")
	}
	// Stable request identity also fences past jobs when a Redis entry expires.
	taskCtx, rid := relaycommon.WithTelegramTask(request.Context(), sha256.Sum256([]byte(key)))
	if wallet {
		price, _, _ := strings.Cut(q.Version, ":")
		taskCtx = relaycommon.WithTelegramWallet(taskCtx, relaycommon.TelegramWalletScope{UID: u.Id, TokenID: t.Id, Generation: q.Generation, Path: request.URL.Path, Model: q.Model, Price: price, RequestID: rid})
	}
	request = request.WithContext(taskCtx)
	var n int64
	if model.DB.WithContext(ctx).Model(&model.ZTAPIRequestSettlement{}).Where("request_id=?", rid).Count(&n).Error != nil || n != 0 {
		return deny
	}
	won, e := common.RDB.SetNX(ctx, key, tag, 24*time.Hour).Result()
	if e != nil || !won {
		return deny
	}
	request.Header.Set("X-Request-ID", rid)

	rec := httptest.NewRecorder()
	gateway.ServeHTTP(rec, request)
	var receipt model.ZTAPIRequestSettlement
	if rec.Code != 200 || rec.Body.Len() > b.MaxAIReply || rec.Header().Get(common.RequestIdKey) != rid || model.DB.WithContext(ctx).Where("request_id=? AND user_id=? AND token_id=? AND public_model=? AND status=?", rid, u.Id, t.Id, q.Model, "settled").Take(&receipt).Error != nil {
		return deny
	}
	out.RequestID = rid
	out.Charged = receipt.ChargedQuota
	var wire struct {
		Choices []struct{ Message struct{ Content string } }
		Data    []struct {
			Image []byte `json:"b64_json"`
		}
	}
	if json.Unmarshal(rec.Body.Bytes(), &wire) != nil {
		return deny
	}
	if len(selected.Options) > 0 {
		if len(wire.Data) != 1 {
			return deny
		}
		out.Image = wire.Data[0].Image
		out.Mime, e = b.CheckPicture(out.Image, q.Size, true)
		if e != nil {
			return deny
		}
	} else {
		if len(wire.Choices) != 1 {
			return deny
		}
		out.Text = wire.Choices[0].Message.Content
		if out.Text == "" || len(out.Text) > 128<<10 || b.Credential(out.Text) {
			return deny
		}
	}
	marker := fmt.Sprintf("%s:settled:%s:%d", tag, rid, receipt.ChargedQuota)
	buf, e := json.Marshal(aiHandoff{Marker: marker, Text: out.Text, Image: out.Image, Mime: out.Mime})
	if e == nil && len(buf) < b.MaxAIReply {
		// Advance only our own NX claim, retaining its original expiration.
		// Never let an attempted cache write turn a settled reply into a new call.
		common.RDB.Eval(ctx, `if redis.call("GET",KEYS[1])~=ARGV[1] then return 0 end
 redis.call("SET",KEYS[1],ARGV[2],"KEEPTTL")
 redis.call("SET",KEYS[2],ARGV[3],"EX",600)
 return 1`, []string{key, key + ":payload"}, tag, marker, buf)
	}
	return ok
}
func aiGatewayRequest(ctx context.Context, q b.AIInput, m b.AIModel) (*http.Request, error) {
	bad := fmt.Errorf("invalid selection")
	path := "/v1/chat/completions"
	content := "application/json"
	var body bytes.Buffer
	mime := ""
	if len(q.Media) > 0 {
		var err error
		mime, err = b.CheckPicture(q.Media, "", len(m.Options) > 0)
		if err != nil || len(q.Media) > 3<<20 {
			return nil, bad
		}
	}
	if len(m.Options) == 0 {
		if q.Size != "" || q.Quality != "" || mime != "" && !m.Vision {
			return nil, bad
		}
		msgs := []map[string]any{}
		for _, t := range q.History {
			msgs = append(msgs, map[string]any{"role": "user", "content": t.Question}, map[string]any{"role": "assistant", "content": t.Answer})
		}
		var text any = q.Text
		if mime != "" {
			text = []any{map[string]string{"type": "text", "text": q.Text}, map[string]any{"type": "image_url", "image_url": map[string]string{"url": "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(q.Media)}}}
		}
		msgs = append(msgs, map[string]any{"role": "user", "content": text})
		if json.NewEncoder(&body).Encode(map[string]any{"model": m.ID, "messages": msgs, "stream": false, "max_tokens": 2048}) != nil {
			return nil, bad
		}
	} else {
		if !slices.ContainsFunc(m.Options, func(o b.AIOption) bool {
			return o.Size == q.Size && o.Quality == q.Quality && (mime == "" || o.EditPrice != "")
		}) {
			return nil, bad
		}
		if mime == "" {
			path = "/v1/images/generations"
			if json.NewEncoder(&body).Encode(map[string]any{"model": m.ID, "prompt": q.Text, "size": q.Size, "quality": q.Quality, "n": 1, "response_format": "b64_json"}) != nil {
				return nil, bad
			}
		} else {
			path = "/v1/images/edits"
			w := multipart.NewWriter(&body)
			for k, v := range map[string]string{"model": m.ID, "prompt": q.Text, "size": q.Size, "quality": q.Quality, "n": "1", "response_format": "b64_json"} {
				if w.WriteField(k, v) != nil {
					return nil, bad
				}
			}
			part, e := w.CreatePart(textproto.MIMEHeader{"Content-Type": {mime}, "Content-Disposition": {fmt.Sprintf("form-data; name=\"image\"; filename=\"reference.%s\"", strings.TrimPrefix(mime, "image/"))}})
			if e != nil {
				return nil, bad
			}
			if _, e = io.Copy(part, bytes.NewReader(q.Media)); e != nil || w.Close() != nil {
				return nil, bad
			}
			content = w.FormDataContentType()
		}
	}
	req, e := http.NewRequestWithContext(ctx, http.MethodPost, path, &body)
	if e != nil {
		return nil, e
	}
	req.Header.Set("Content-Type", content)
	return req, nil
}
