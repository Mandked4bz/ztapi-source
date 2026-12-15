// Copyright (C) 2026 QuantumNous. SPDX-License-Identifier: AGPL-3.0-or-later
package support

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
)

const (
	QianxingGPT62Sol     = "gpt-6.2-sol"
	qianxingSupportQuote = "qianxing_codex_dedicated_20261215:USD0.20_CNYperU6.63"
)

func (c ProviderConfig) IsQianxingGPT62Sol() bool {
	return c.Supplier == "qianxing" && c.Endpoint == "https://fast.qianxing.pro/v1/responses" &&
		c.Model == QianxingGPT62Sol && c.ChannelID == 13 && c.VisionEnabled &&
		c.Group == "codex-\u7a33\u5b9a-\u514d\u8d39fast\u6a21\u5f0f" && c.QuoteEvidence == qianxingSupportQuote &&
		c.GroupMultiplier == "" && c.CashPerCredit == "" && c.InputCreditPerMillion == "" &&
		c.OutputCreditPerMillion == "" && c.CacheReadCreditPerMillion == "" &&
		c.CacheWrite5mCreditPerMillion == "" && c.CacheWrite1hCreditPerMillion == ""
}

func (p *HTTPProvider) qianxingRequest(in ProviderInput) ([]byte, error) {
	type part struct {
		Type     string `json:"type"`
		Text     string `json:"text,omitempty"`
		ImageURL string `json:"image_url,omitempty"`
		Detail   string `json:"detail,omitempty"`
	}
	type item struct {
		Role    string `json:"role"`
		Content any    `json:"content"`
	}
	var instructions []string
	input := make([]item, 0, len(in.Messages))
	for i, message := range in.Messages {
		text, ok := message.Content.(string)
		if !ok {
			return nil, errors.New("invalid support prompt content")
		}
		switch message.Role {
		case "system":
			if len(input) != 0 {
				return nil, errors.New("invalid support instructions position")
			}
			instructions = append(instructions, text)
		case "user", "assistant":
			var content any = text
			if in.Image != nil && i == len(in.Messages)-1 && message.Role == "user" {
				var parts []part
				if text != "" {
					parts = append(parts, part{Type: "input_text", Text: text})
				}
				parts = append(parts, part{Type: "input_image", Detail: "auto",
					ImageURL: "data:" + in.Image.MIMEType + ";base64," + in.Image.DataBase64})
				content = parts
			}
			input = append(input, item{Role: message.Role, Content: content})
		default:
			return nil, errors.New("invalid support prompt role")
		}
	}
	if len(input) == 0 || input[len(input)-1].Role != "user" {
		return nil, errors.New("support prompt needs a current user message")
	}
	return common.Marshal(struct {
		Model        string            `json:"model"`
		Instructions string            `json:"instructions"`
		Input        []item            `json:"input"`
		Store        bool              `json:"store"`
		Stream       bool              `json:"stream"`
		MaxOutput    int               `json:"max_output_tokens"`
		Reasoning    map[string]string `json:"reasoning"`
	}{Model: p.cfg.Model, Instructions: strings.Join(instructions, "\n\n"), Input: input,
		MaxOutput: 1024, Reasoning: map[string]string{"effort": "low"}})
}

type qianxingUsage struct {
	Input        *int64          `json:"input_tokens"`
	Output       *int64          `json:"output_tokens"`
	Total        *int64          `json:"total_tokens"`
	Write        json.RawMessage `json:"cache_write_tokens"`
	WriteDetails json.RawMessage `json:"cache_write_tokens_details"`
	InputDetails struct {
		Cached       *int64          `json:"cached_tokens"`
		Write        json.RawMessage `json:"cache_write_tokens"`
		WriteDetails json.RawMessage `json:"cache_write_tokens_details"`
	} `json:"input_tokens_details"`
	OutputDetails json.RawMessage `json:"output_tokens_details"`
	Attribution   json.RawMessage `json:"attribution"`
}

func boundedQianxingTokens(n *int64) bool {
	return n != nil && *n >= 0 && *n <= 1_000_000_000
}

func qianxingFields(raw json.RawMessage, allowed ...string) (map[string]json.RawMessage, bool) {
	var fields map[string]json.RawMessage
	if common.Unmarshal(raw, &fields) != nil || fields == nil {
		return nil, false
	}
	for key := range fields {
		if !slices.Contains(allowed, key) {
			return nil, false
		}
	}
	return fields, true
}

// Zero-only optional write buckets are explicit; null and unknown remain errors.
func qianxingZeroWrites(write, details json.RawMessage) bool {
	if len(write) != 0 && string(write) != "0" {
		return false
	}
	if len(details) == 0 {
		return true
	}
	var d map[string]json.RawMessage
	if common.Unmarshal(details, &d) != nil || d == nil || len(d) != 2 {
		return false
	}
	return string(d["ttl_30m_tokens"]) == "0" && string(d["ttl_12h_tokens"]) == "0"
}

func qianxingAttributionHasOnlyZeroCacheCharges(node any) bool {
	switch value := node.(type) {
	case map[string]any:
		for key, child := range value {
			key = strings.ToLower(key)
			if strings.Contains(key, "cache_write") || strings.Contains(key, "ttl_") || strings.Contains(key, "ephemeral_") {
				number, ok := child.(json.Number)
				if !ok {
					return false
				}
				exact, err := decimal.NewFromString(number.String())
				if err != nil || !exact.IsZero() {
					return false
				}
			} else if !qianxingAttributionHasOnlyZeroCacheCharges(child) {
				return false
			}
		}
	case []any:
		for _, child := range value {
			if !qianxingAttributionHasOnlyZeroCacheCharges(child) {
				return false
			}
		}
	}
	return true
}

func qianxingQuantities(raw json.RawMessage) (qianxingUsage, bool) {
	var u qianxingUsage
	fields, ok := qianxingFields(raw, "input_tokens", "output_tokens", "total_tokens", "cache_write_tokens",
		"cache_write_tokens_details", "input_tokens_details", "output_tokens_details", "attribution")
	if !ok {
		return u, false
	}
	if _, ok = qianxingFields(fields["input_tokens_details"], "cached_tokens", "cache_write_tokens", "cache_write_tokens_details"); !ok {
		return u, false
	}
	// Decode the known billable structure strictly. Attribution is documented
	// by the frozen Qianxing receipt and does not add separate billable tokens.
	if common.DecodeJsonStrict(bytes.NewReader(raw), &u) != nil || !boundedQianxingTokens(u.Input) ||
		!boundedQianxingTokens(u.Output) || !boundedQianxingTokens(u.Total) ||
		!boundedQianxingTokens(u.InputDetails.Cached) || *u.InputDetails.Cached > *u.Input ||
		*u.Total != *u.Input+*u.Output || !qianxingZeroWrites(u.Write, u.WriteDetails) ||
		!qianxingZeroWrites(u.InputDetails.Write, u.InputDetails.WriteDetails) {
		return u, false
	}
	if len(u.OutputDetails) != 0 {
		var d map[string]json.RawMessage
		var reasoning *int64
		if common.Unmarshal(u.OutputDetails, &d) != nil || len(d) != 1 ||
			common.Unmarshal(d["reasoning_tokens"], &reasoning) != nil ||
			!boundedQianxingTokens(reasoning) || *reasoning > *u.Output {
			return u, false
		}
	}
	if a := bytes.TrimSpace(u.Attribution); len(a) != 0 && !bytes.Equal(a, []byte("null")) {
		// Keep diagnostic shapes open while rejecting hidden cache charges.
		// DecodeJsonStrict uses json.Number, so a tiny nonzero value cannot underflow to zero.
		var diagnostics map[string]any
		if common.DecodeJsonStrict(bytes.NewReader(a), &diagnostics) != nil || diagnostics == nil ||
			!qianxingAttributionHasOnlyZeroCacheCharges(diagnostics) {
			return u, false
		}
	}
	return u, true
}

func qianxingSupportCost(input, cached, output int64) string {
	// Frozen ztapiQianxingBaseQuote for gpt-6.2-sol, before the 0.20 multiplier.
	inRate, readRate, outRate := "2", "0.2", "10"
	if input > 272_000 {
		inRate, readRate, outRate = "4", "0.4", "20"
	}
	cost := decimal.NewFromInt(input - cached).Mul(decimal.RequireFromString(inRate)).
		Add(decimal.NewFromInt(cached).Mul(decimal.RequireFromString(readRate))).
		Add(decimal.NewFromInt(output).Mul(decimal.RequireFromString(outRate)))
	return cost.Mul(decimal.RequireFromString("0.20")).Shift(-6).
		DivRound(decimal.RequireFromString("6.63"), 12).String()
}

func (p *HTTPProvider) qianxingResult(raw []byte, out ProviderResult) (ProviderResult, error) {
	var reply struct {
		ID     string          `json:"id"`
		Status string          `json:"status"`
		Usage  json.RawMessage `json:"usage"`
		Output []struct {
			Type    string `json:"type"`
			Role    string `json:"role"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"output"`
	}
	if common.Unmarshal(raw, &reply) != nil {
		out.Outcome = "invalid_response"
		return out, errors.New("invalid Qianxing response")
	}
	if out.UpstreamRequestID == "" && safeUpstreamID.MatchString(reply.ID) && !strings.Contains(reply.ID, p.cfg.APIKey) {
		out.UpstreamRequestID = reply.ID
	}
	var parts []string
	for _, item := range reply.Output {
		if item.Type != "message" || item.Role != "assistant" {
			continue
		}
		for _, part := range item.Content {
			if part.Type == "output_text" {
				parts = append(parts, part.Text)
			}
		}
	}
	if len(reply.Usage) == 0 || string(reply.Usage) == "null" {
		out.Outcome = "usage_missing"
		return out, errors.New("missing Qianxing usage")
	}
	u, ok := qianxingQuantities(reply.Usage)
	text := strings.TrimSpace(strings.Join(parts, "\n"))
	if !ok || text != "" && *u.Output == 0 {
		out.Outcome = "usage_conflict"
		return out, errors.New("conflicting Qianxing usage")
	}
	out.InputTokens, out.OutputTokens, out.CacheReadTokens = u.Input, u.Output, u.InputDetails.Cached
	quote := qianxingSupportCost(*u.Input, *u.InputDetails.Cached, *u.Output)
	out.QuoteCostU = &quote // UpstreamCredit is reserved for Xcloud.
	if reply.Status != "completed" {
		out.Outcome = "incomplete_response"
		return out, errors.New("incomplete Qianxing response")
	}
	if text == "" {
		out.Outcome = "empty_output"
		return out, errors.New("no visible Qianxing reply")
	}
	out.Content = Redact(strings.ReplaceAll(text, p.cfg.APIKey, "[REDACTED]"))
	out.Outcome = "completed"
	return out, nil
}
