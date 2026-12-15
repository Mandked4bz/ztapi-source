// Copyright (C) 2026 QuantumNous. SPDX-License-Identifier: AGPL-3.0-or-later
package support

import (
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
)

var haikuRatePattern = regexp.MustCompile(`^(0|[1-9][0-9]{0,6})(\.[0-9]{1,12})?$`)
var errHaikuUsage = errors.New("incomplete or conflicting Haiku usage")

// This is stored in the old reader's quote_evidence column. No request text,
// configuration blob, API key, or supplier response body is persisted here.
type HaikuQuoteEvidence struct {
	Schema          string `json:"schema"`
	Source          string `json:"source"`
	Group           string `json:"group"`
	CredentialScope string `json:"credential_scope"`
	Protocol        string `json:"protocol"`
	UncachedInput   int64  `json:"uncached_input_tokens"`
	Read            int64  `json:"cache_read_tokens"`
	Write5m         int64  `json:"cache_write_5m_tokens"`
	Write1h         int64  `json:"cache_write_1h_tokens"`
	Output          int64  `json:"output_tokens"`
	InputRate       string `json:"input_credit_per_million"`
	ReadRate        string `json:"cache_read_credit_per_million"`
	Write5mRate     string `json:"cache_write_5m_credit_per_million"`
	Write1hRate     string `json:"cache_write_1h_credit_per_million"`
	OutputRate      string `json:"output_credit_per_million"`
	GroupMultiplier string `json:"group_multiplier"`
	CashPerCredit   string `json:"cash_per_credit"`
}

func (q HaikuQuoteEvidence) amounts() (string, string, bool) {
	var price [7]decimal.Decimal
	for i, raw := range []string{q.InputRate, q.ReadRate, q.Write5mRate, q.Write1hRate, q.OutputRate, q.GroupMultiplier, q.CashPerCredit} {
		if !haikuRatePattern.MatchString(raw) {
			return "", "", false
		}
		v, err := decimal.NewFromString(raw)
		if err != nil || !v.IsPositive() || v.GreaterThan(decimal.NewFromInt(1_000_000)) {
			return "", "", false
		}
		price[i] = v
	}
	weighted := decimal.Zero
	for i, n := range []int64{q.UncachedInput, q.Read, q.Write5m, q.Write1h, q.Output} {
		if n < 0 || n > math.MaxInt64/8 {
			return "", "", false
		}
		weighted = weighted.Add(decimal.NewFromInt(n).Mul(price[i]))
	}
	credit := weighted.Shift(-6).Mul(price[5])
	creditText, amount := credit.String(), credit.Mul(price[6]).String()
	return creditText, amount, haikuAmountPattern.MatchString(creditText) && haikuAmountPattern.MatchString(amount)
}

// ReadHaikuQuote checks the frozen quote against the original per-call columns.
// A matching quote does not attest a debit or membership in a supplier invoice.
func ReadHaikuQuote(u FinancialUsage) (HaikuQuoteEvidence, bool) {
	var q HaikuQuoteEvidence
	var fields haikuObject
	if u.Model != HaikuModel || u.InputTokenScope != "inclusive" || u.InputTokens == nil || u.OutputTokens == nil || u.CacheReadTokens == nil || u.UpstreamCredit == nil || u.QuoteCostU == nil || len(u.QuoteEvidence) > 8192 ||
		common.RejectDuplicateJsonObjectMembers(strings.NewReader(u.QuoteEvidence)) != nil || common.DecodeJsonStrict(strings.NewReader(u.QuoteEvidence), &q) != nil || common.UnmarshalJsonStr(u.QuoteEvidence, &fields) != nil {
		return q, false
	}
	for _, name := range []string{"uncached_input_tokens", "cache_read_tokens", "cache_write_5m_tokens", "cache_write_1h_tokens", "output_tokens"} {
		if v, ok := fields[name]; !ok || string(v) == "null" {
			return q, false
		}
	}
	if q.Schema != "haiku_quote_v1" || q.Group != "claude-max" || q.CredentialScope != "dedicated" || !safeUpstreamID.MatchString(q.Source) || (q.Protocol != "messages" && q.Protocol != "chat_completions" && q.Protocol != "chat_completions.claude_messages") {
		return q, false
	}
	credit, amount, ok := q.amounts()
	return q, ok && credit == *u.UpstreamCredit && amount == *u.QuoteCostU && *u.InputTokens == q.UncachedInput+q.Read+q.Write5m+q.Write1h && *u.OutputTokens == q.Output && *u.CacheReadTokens == q.Read
}

type haikuObject map[string]json.RawMessage
type haikuCounts map[string]int64

func (c haikuCounts) put(key string, n int64) bool {
	if old, ok := c[key]; ok && old != n {
		return false
	}
	c[key] = n
	return true
}

// Keep explicit zero distinct from absence, and reject unknown metering fields
// rather than interpreting an extension or a new cache TTL as free.
func (c haikuCounts) read(obj haikuObject, scope string) bool {
	for name, raw := range obj {
		if strings.Contains(name, ".") {
			return false
		}
		path := scope + name
		var key string
		switch path {
		case "prompt_tokens_details", "input_tokens_details", "completion_tokens_details", "output_tokens_details", "native.output_tokens_details",
			"cache_creation", "native.cache_creation", "prompt_tokens_details.cache_creation", "input_tokens_details.cache_creation":
			if string(raw) == "null" && (strings.HasSuffix(path, "_tokens_details") || strings.HasSuffix(path, "cache_creation")) {
				continue
			}
			var nested haikuObject
			if common.Unmarshal(raw, &nested) != nil || nested == nil || !c.read(nested, path+".") {
				return false
			}
			continue
		case "server_tool_use", "native.server_tool_use":
			if string(raw) == "null" {
				continue
			}
			var tools haikuObject
			if common.Unmarshal(raw, &tools) != nil || tools == nil {
				return false
			}
			for toolKey, toolVal := range tools {
				if toolKey != "web_search_requests" || string(toolVal) != "0" {
					return false
				}
			}
			continue
		case "service_tier", "native.service_tier", "speed", "native.speed":
			if string(raw) != `"standard"` && string(raw) != "null" {
				return false
			}
			continue
		case "inference_geo", "native.inference_geo":
			if string(raw) != `"not_available"` && string(raw) != `"global"` && string(raw) != `""` && string(raw) != "null" {
				return false
			}
			continue
		case "usage_semantic":
			if string(raw) != `"openai"` {
				return false
			}
			continue
		case "usage_source":
			if string(raw) != `"anthropic"` && string(raw) != `"upstream_reported"` {
				return false
			}
			continue
		case "prompt_tokens", "input_tokens", "native.input_tokens":
			key = "input"
		case "completion_tokens", "native.output_tokens":
			key = "output"
		case "output_tokens":
			key = "output_alias"
		case "total_tokens":
			key = "total"
		case "prompt_cache_miss_tokens":
			key = "miss"
		case "prompt_tokens_details.cached_tokens", "input_tokens_details.cached_tokens", "cached_tokens", "prompt_cache_hit_tokens", "native.cache_read_input_tokens":
			key = "read"
		case "prompt_tokens_details.cache_write_tokens", "input_tokens_details.cache_write_tokens", "prompt_tokens_details.cached_creation_tokens", "input_tokens_details.cached_creation_tokens", "cached_creation_tokens", "native.cache_creation_input_tokens":
			key = "write"
		case "claude_cache_creation_5_m_tokens", "cache_write_5m_tokens", "native.claude_cache_creation_5_m_tokens", "cache_creation.ephemeral_5m_input_tokens", "native.cache_creation.ephemeral_5m_input_tokens", "prompt_tokens_details.cache_creation.ephemeral_5m_input_tokens", "input_tokens_details.cache_creation.ephemeral_5m_input_tokens":
			key = "5m"
		case "claude_cache_creation_1_h_tokens", "cache_write_1h_tokens", "native.claude_cache_creation_1_h_tokens", "cache_creation.ephemeral_1h_input_tokens", "native.cache_creation.ephemeral_1h_input_tokens", "prompt_tokens_details.cache_creation.ephemeral_1h_input_tokens", "input_tokens_details.cache_creation.ephemeral_1h_input_tokens":
			key = "1h"
		case "native.output_tokens_details.thinking_tokens", "completion_tokens_details.reasoning_tokens", "output_tokens_details.reasoning_tokens":
			key = "thinking"
		case "prompt_tokens_details.text_tokens", "prompt_tokens_details.image_tokens", "prompt_tokens_details.audio_tokens", "input_tokens_details.text_tokens", "input_tokens_details.image_tokens", "input_tokens_details.audio_tokens", "completion_tokens_details.text_tokens", "completion_tokens_details.image_tokens", "completion_tokens_details.audio_tokens", "output_tokens_details.text_tokens", "output_tokens_details.image_tokens", "output_tokens_details.audio_tokens":
			if string(raw) != "0" {
				return false
			}
			continue
		default:
			return false
		}
		n, err := strconv.ParseInt(string(raw), 10, 64)
		if err != nil || n < 0 || n > math.MaxInt64/8 || !c.put(key, n) {
			return false
		}
	}
	return true
}

func (p *HTTPProvider) haikuQuantities(raw json.RawMessage) (HaikuQuoteEvidence, bool) {
	var q HaikuQuoteEvidence
	var obj haikuObject
	if common.Unmarshal(raw, &obj) != nil || len(obj) == 0 {
		return q, false
	}
	c := haikuCounts{}
	scope := ""
	if p.native {
		scope = "native."
	}
	wrapped, hasWrapped := obj["billing_usage"]
	delete(obj, "billing_usage")
	if !c.read(obj, scope) {
		return q, false
	}
	if hasWrapped {
		var wrapper haikuObject
		var native haikuObject
		if p.native || common.Unmarshal(wrapped, &wrapper) != nil || len(wrapper) != 3 || string(wrapper["source"]) != `"claude_messages"` || string(wrapper["semantic"]) != `"anthropic"` || common.Unmarshal(wrapper["claude_usage"], &native) != nil {
			return q, false
		}
		n := haikuCounts{}
		if !n.read(native, "native.") {
			return q, false
		}
		for _, k := range []string{"input", "output", "write", "read"} {
			if _, ok := n[k]; !ok {
				return q, false
			}
		}
		inclusive := n["input"] + n["write"] + n["read"]
		top, hasTop := c["input"]
		if hasTop && top != n["input"] && top != inclusive {
			return q, false
		}
		total, hasTotal := c["total"]
		if hasTotal && (hasTop && total != top+n["output"] || !hasTop && total != inclusive+n["output"] && total != n["input"]+n["output"]) {
			return q, false
		}
		if alias, ok := c["output_alias"]; ok && alias != n["output"] {
			// Only the redundant zero alias of an otherwise corroborated
			// Xcloud Claude receipt can disagree with native output.
			if alias != 0 || c["output"] != n["output"] || !hasTotal || !hasTop {
				return q, false
			}
		}
		delete(c, "total")
		delete(c, "output_alias")
		c["input"] = inclusive
		for _, k := range []string{"read", "write", "5m", "1h", "output", "thinking"} {
			if value, ok := n[k]; ok && !c.put(k, value) {
				return q, false
			}
		}
		q.Protocol = "chat_completions.claude_messages"
	} else if p.native {
		if _, ok := c["write"]; !ok {
			return q, false
		}
		q.Protocol = "messages"
	} else {
		// Responses/native counters alone do not prove the chat input scope.
		if _, ok := obj["prompt_tokens"]; !ok {
			return q, false
		}
		if alias, ok := c["output_alias"]; ok && !c.put("output", alias) {
			return q, false
		}
		q.Protocol = "chat_completions"
	}
	in, hasIn := c["input"]
	out, hasOut := c["output"]
	read, hasRead := c["read"]
	w5, has5 := c["5m"]
	w1, has1 := c["1h"]
	write, hasWrite := c["write"]
	if !hasIn || !hasOut || !hasRead || ((!has5 || !has1) && !(hasWrite && write == w5+w1)) || hasWrite && write != w5+w1 {
		return q, false
	}
	// Thinking is already part of the quoted output, never a new charge.
	if c["thinking"] > out {
		return q, false
	}
	if p.native {
		in += read + w5 + w1
	}
	if total, ok := c["total"]; ok && total != in+out {
		return q, false
	}
	if miss, ok := c["miss"]; ok && miss != in-read {
		return q, false
	}
	q.UncachedInput, q.Read, q.Write5m, q.Write1h, q.Output = in-read-w5-w1, read, w5, w1, out
	return q, q.UncachedInput >= 0
}

func (p *HTTPProvider) haikuResult(body []byte, out ProviderResult) (ProviderResult, error) {
	type block struct{ Type, Text string }
	var reply struct {
		ID, Type, Role, Model string
		Content               []block
		Choices               []struct {
			Message struct{ Content json.RawMessage }
		}
		Usage json.RawMessage
	}
	if common.Unmarshal(body, &reply) != nil || (reply.Model != "" && reply.Model != HaikuModel) {
		out.Outcome = "invalid_response"
		return out, errors.New("invalid Haiku response")
	}
	if out.UpstreamRequestID == "" && safeUpstreamID.MatchString(reply.ID) {
		out.UpstreamRequestID = reply.ID
	}
	var visible string
	if p.native && reply.Type == "message" && reply.Role == "assistant" {
		for _, b := range reply.Content {
			if b.Type == "text" {
				visible += b.Text
			}
		}
	} else if !p.native && len(reply.Choices) == 1 {
		raw := reply.Choices[0].Message.Content
		if common.Unmarshal(raw, &visible) != nil {
			var parts []block
			if common.Unmarshal(raw, &parts) == nil {
				for _, b := range parts {
					if b.Type == "text" {
						visible += b.Text
					}
				}
			}
		}
	}
	out.Content = Redact(visible)
	if len(reply.Usage) == 0 || string(reply.Usage) == "null" {
		out.Outcome = "usage_missing"
		return out, errHaikuUsage
	}
	q, ok := p.haikuQuantities(reply.Usage)
	if !ok || strings.TrimSpace(out.Content) != "" && q.Output == 0 {
		out.Outcome = "usage_conflict"
		return out, errHaikuUsage
	}
	input := q.UncachedInput + q.Read + q.Write5m + q.Write1h
	out.InputTokens, out.OutputTokens, out.CacheReadTokens = &input, &q.Output, &q.Read
	out.CacheWrite5mTokens, out.CacheWrite1hTokens = &q.Write5m, &q.Write1h
	q.Schema, q.Source, q.Group, q.CredentialScope = "haiku_quote_v1", p.cfg.QuoteEvidence, p.cfg.Group, "dedicated"
	q.InputRate, q.ReadRate, q.Write5mRate, q.Write1hRate, q.OutputRate = p.input.String(), p.cache.String(), p.write5m.String(), p.write1h.String(), p.output.String()
	q.GroupMultiplier, q.CashPerCredit = p.group.String(), p.cash.String()
	b, err := common.Marshal(q)
	if err != nil {
		return out, errors.New("cannot freeze Haiku quote")
	}
	out.QuoteEvidence = string(b)
	creditText, amount, representable := q.amounts()
	// The existing finance reader accepts at most twelve decimal places.
	// Never publish a rounded-down or unreadable quote as exact.
	if !representable {
		out.Outcome = "quote_unrepresentable"
		return out, errors.New("Haiku quote exceeds support finance precision")
	}
	out.UpstreamCredit, out.QuoteCostU = &creditText, &amount
	if strings.TrimSpace(out.Content) == "" {
		out.Outcome = "empty_output"
		return out, errors.New("no visible Haiku reply")
	}
	out.Outcome = "completed"
	return out, nil
}

var haikuAmountPattern = regexp.MustCompile(`^(0|[1-9][0-9]{0,11})(\.[0-9]{1,12})?$`)
