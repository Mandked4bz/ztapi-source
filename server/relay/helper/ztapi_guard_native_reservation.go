package helper

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"reflect"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	rc "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/types"
)

func nativeClaudeEntry(info *rc.RelayInfo, id int) bool {
	switch info.RelayFormat {
	case types.RelayFormatClaude:
		return true
	case types.RelayFormatOpenAI:
		return info.RelayMode == relayconstant.RelayModeChatCompletions
	case types.RelayFormatOpenAIResponses:
		s := info.ZTAPIPublicationSnapshot
		r, ok := info.Request.(*dto.OpenAIResponsesRequest)
		return info.RelayMode == relayconstant.RelayModeResponses && ok && r != nil && r.PreviousResponseID == "" &&
			s != nil && s.PublicationID > 0 && s.Version > 0 && s.PriceSourceVersion > 0 &&
			info.OriginModelName == s.PublicName && (id == 4 || id == 14)
	}
	return false
}

// At admission the physical model is pinned by the publication. Dispatch checks
// the same predicate again with the actual result of ModelMappedHelper.
func IsXcloudNativeClaudeRoute(info *rc.RelayInfo, channelType, id int, baseURL, physical string) bool {
	if info == nil || channelType != constant.ChannelTypeOpenAI {
		return false
	}
	if !nativeClaudeEntry(info, id) {
		return false
	}
	s := info.ZTAPIPublicationSnapshot
	if s == nil || s.PublicationID <= 0 || s.Version == 0 || s.PriceSourceID <= 0 || s.PriceSourceVersion == 0 ||
		!types.IsZTAPIXcloud20261128Policy(s.PricePolicy) || s.Modality != "text" || s.SourceModel != physical ||
		len(s.AllowedChannelIDs) != 1 || s.AllowedChannelIDs[0] != id || !model.ZTAPIXcloudNativeClaudeRoute20261129(physical, id, baseURL) {
		return false
	}
	public, _, _, err := model.ZTAPIXcloudPublicIdentity20261128(physical)
	return err == nil && s.PublicName == public && (info.RelayFormat == types.RelayFormatClaude || info.OriginModelName == public)
}

func IsZTAPINativeClaudeMessagesRoute(info *rc.RelayInfo, channelType, id int, baseURL, physical string) bool {
	if IsXcloudNativeClaudeRoute(info, channelType, id, baseURL, physical) {
		return true
	}
	if info == nil || channelType != constant.ChannelTypeOpenAI || !nativeClaudeEntry(info, id) {
		return false
	}
	s := info.ZTAPIPublicationSnapshot
	if s != nil && (info.RelayFormat == types.RelayFormatClaude || info.RelayFormat == types.RelayFormatOpenAIResponses) && s.PublicationID > 0 && s.Version > 0 &&
		s.PriceSourceID > 0 && s.PriceSourceVersion > 0 && s.XcloudCostSourceID > 0 &&
		s.Modality == "text" && s.PricePolicy == types.ZTAPIYunxinBTierPolicy20261210 &&
		s.PublicName == "zt-claude-haiku-5.5" && s.SourceModel == "claude-haiku-5-5" && physical == s.SourceModel &&
		len(s.AllowedChannelIDs) == 1 && s.AllowedChannelIDs[0] == id && model.ZTAPIXcloudNativeClaudeRoute20261129(physical, id, baseURL) {
		// Haiku's Xcloud route uses native Messages without changing its frozen retail policy.
		return true
	}
	return s != nil && s.Modality == "text" && types.IsZTAPIQianxingClaudeModel(s.SourceModel) &&
		model.ValidateZTAPIQianxingFrozenRoute(s.PublicName, s.SourceModel, physical, baseURL, id,
			s.AllowedChannelIDs, s.PriceSourceID, s.QianxingCostSourceID)
}

// ShouldXcloudResponsesStreamUpstream keeps Cloudflare-fronted Xcloud sample
// routes streaming on the upstream leg even when the downstream Responses
// client requested a non-streaming JSON envelope, preventing ~125s HTTP 524
// edge timeouts and unattributed pending holds.
func ShouldXcloudResponsesStreamUpstream(info *rc.RelayInfo) bool {
	if info == nil || info.ChannelMeta == nil {
		return false
	}
	return model.XcloudSampleRouteMatches(info.OriginModelName, info.ChannelId) &&
		strings.TrimRight(info.ChannelBaseUrl, "/") == "https://www.xcloudtoken.com"
}

type guardCacheModes struct{ short, hour bool }

type guardCacheControl struct {
	Type string `json:"type"`
	TTL  string `json:"ttl"`
}

func (m *guardCacheModes) mark(c *guardCacheControl) error {
	if c == nil {
		return nil
	}
	if c.Type != "ephemeral" {
		return errors.New("unsupported guard cache control")
	}
	switch c.TTL {
	case "", "5m":
		m.short = true
	case "1h":
		m.hour = true
	default:
		return errors.New("unsupported guard cache TTL")
	}
	return nil
}

// Only executable cache annotations count. A client's text, tool schema and
// tool-use arguments may themselves contain arbitrary cache_control properties.
func (m *guardCacheModes) blocks(raw json.RawMessage, depth int) error {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '[' {
		return nil
	}
	if depth > 16 {
		return errors.New("guard cache content nesting exceeds limit")
	}
	var blocks []struct {
		Control *guardCacheControl `json:"cache_control"`
		Content json.RawMessage    `json:"content"`
	}
	if err := common.Unmarshal(raw, &blocks); err != nil {
		return err
	}
	for _, b := range blocks {
		if err := m.mark(b.Control); err != nil {
			return err
		}
		if err := m.blocks(b.Content, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func nativeGuardHold(s *rc.ZTAPIPublicationSnapshot, channel, prompt int, body []byte, final bool) (int, error) {
	var wire struct {
		Control                 *guardCacheControl `json:"cache_control"`
		MaxTokens               int                `json:"max_tokens"`
		Tools, System, Messages json.RawMessage
	}
	if err := common.Unmarshal(body, &wire); err != nil || wire.MaxTokens < 0 || (final && wire.MaxTokens == 0) {
		return 0, errors.New("invalid native guard request")
	}
	var modes guardCacheModes
	if err := modes.mark(wire.Control); err != nil {
		return 0, err
	}
	for _, field := range []json.RawMessage{wire.Tools, wire.System, wire.Messages} {
		if err := modes.blocks(field, 0); err != nil {
			return 0, err
		}
	}
	if (modes.short || modes.hour) && prompt <= 0 {
		return 0, errors.New("explicit cache reservation requires an input estimate")
	}
	// Every input token can be charged only once. Each component of the guard
	// (retail and procurement floor) is monotone in its linear bucket total,
	// so its maximum over all splits occurs at one of the single-bucket quotes.
	buckets := []string{"input_tokens"}
	if modes.short {
		buckets = append(buckets, "cache_write_5m")
	}
	if modes.hour {
		buckets = append(buckets, "cache_write_1h")
	}
	if modes.short || modes.hour {
		buckets = append(buckets, "cache_read")
	}
	units := make(map[string]int64, len(s.BillingDimensions))
	for _, dim := range s.BillingDimensions {
		units[dim] = 0
	}
	units["output_tokens"] = int64(wire.MaxTokens)
	var bound int64
	for _, bucket := range buckets {
		units[bucket] = int64(max(prompt, common.PreConsumedQuota))
		_, q, err := model.ZTAPIFrozenGuardQuote(s, channel, units)
		if err != nil {
			return 0, err
		}
		bound = max(bound, q)
		units[bucket] = 0
	}
	return int(bound), nil
}

// Preserve the original media estimate; recount only text changed after
// admission. Never fetch a rewritten media reference to price a request.
func nativeGuardDispatchPrompt(info *rc.RelayInfo, beforeWire *dto.ClaudeRequest, body []byte, countText func(string, string) int) (int, error) {
	prompt := info.GetEstimatePromptTokens()
	if prompt <= 0 || (info.RelayFormat == types.RelayFormatClaude && len(info.ParamOverride) == 0 && info.ChannelSetting.SystemPrompt == "") {
		return prompt, nil
	}
	var wire dto.ClaudeRequest
	if beforeWire == nil || info.Request == nil || common.Unmarshal(body, &wire) != nil {
		return 0, errors.New("invalid native guard request after channel transformation")
	}
	before, after := beforeWire.GetTokenCountMeta(), wire.GetTokenCountMeta()
	if !reflect.DeepEqual(before.Files, after.Files) {
		return 0, errors.New("native guard cannot bound rewritten media before dispatch")
	}
	// Admission counted the client text, not the converted Messages text.
	if info.RelayFormat == types.RelayFormatOpenAI || info.RelayFormat == types.RelayFormatOpenAIResponses {
		before = info.Request.GetTokenCountMeta()
	}
	if before.CombineText != after.CombineText {
		beforeTokens := countText(before.CombineText, info.OriginModelName)
		afterTokens := countText(after.CombineText, info.OriginModelName)
		delta := max(0, afterTokens-beforeTokens)
		if prompt > math.MaxInt-delta {
			return 0, errors.New("native guard input estimate exceeds supported range")
		}
		prompt = max(afterTokens, prompt+delta)
	}
	return prompt, nil
}

// The handler calls this on the final native body, after defaults and overrides
// and before opening the paid attempt. Reserve takes a target, not a delta.
func ReserveNativeClaudeGuardDispatch(info *rc.RelayInfo, body []byte, countText func(string, string) int) *types.NewAPIError {
	original, _ := info.Request.(*dto.ClaudeRequest)
	return ReserveConvertedClaudeGuardDispatch(info, original, body, countText)
}

func ReserveConvertedClaudeGuardDispatch(info *rc.RelayInfo, beforeWire *dto.ClaudeRequest, body []byte, countText func(string, string) int) *types.NewAPIError {
	s := info.ZTAPIPublicationSnapshot
	if s == nil || s.PricePolicy != types.ZTAPITokenQuotaGuardPolicyV1 {
		return nil
	}
	prompt, err := nativeGuardDispatchPrompt(info, beforeWire, body, countText)
	if err != nil {
		return types.NewErrorWithStatusCode(err, types.ErrorCodeModelPriceError, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	target, err := nativeGuardHold(s, info.ChannelId, prompt, body, true)
	if err != nil {
		return types.NewErrorWithStatusCode(err, types.ErrorCodeModelPriceError, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	if info.Billing == nil {
		err = errors.New("native guard reservation is missing")
	} else if target > info.Billing.GetPreConsumedQuota() {
		err = info.Billing.Reserve(target)
	}
	if errors.Is(err, model.ErrInsufficientUserQuota) || errors.Is(err, model.ErrInsufficientTokenQuota) || errors.Is(err, model.ErrBalanceLedgerNegativeBalance) {
		return types.NewErrorWithStatusCode(err, types.ErrorCodePreConsumeTokenQuotaFailed, http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	if err != nil {
		return types.NewErrorWithStatusCode(err, types.ErrorCodeQueryDataError, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
	}
	return nil
}
