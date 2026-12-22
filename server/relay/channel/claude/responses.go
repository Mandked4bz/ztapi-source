package claude

import (
	"errors"
	"math"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel/openai"
	rc "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service/openaicompat"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

func ClaudeMessagesToResponsesStreamHandler(c *gin.Context, info *rc.RelayInfo, resp *http.Response, conversion *openaicompat.ResponsesChatConversion) (*dto.Usage, *types.NewAPIError) {
	return messagesToResponses(c, info, resp, conversion, true)
}

func ClaudeMessagesToResponsesNonStreamHandler(c *gin.Context, info *rc.RelayInfo, resp *http.Response, conversion *openaicompat.ResponsesChatConversion) (*dto.Usage, *types.NewAPIError) {
	return messagesToResponses(c, info, resp, conversion, false)
}

type messagesBridge struct {
	receipt                                ClaudeResponseInfo
	output                                 *openai.ResponsesRenderer
	block                                  *dto.ClaudeMediaMessage
	nextIndex                              int
	args                                   strings.Builder
	started, finalUsage, tool, partialTool bool
	stop                                   string
}

func bridgeError(code types.ErrorCode) *types.NewAPIError {
	return types.NewErrorWithStatusCode(errors.New("incomplete or invalid upstream Messages stream"), code, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
}

func messagesToResponses(c *gin.Context, info *rc.RelayInfo, resp *http.Response, conversion *openaicompat.ResponsesChatConversion, stream bool) (*dto.Usage, *types.NewAPIError) {
	if drain := info.ZTAPIResponsesReceiptDrain; drain != nil {
		drain.SetArmed(true)
	}
	b := messagesBridge{output: openai.NewResponsesRenderer(c, info, conversion, stream)}
	var apiErr *types.NewAPIError
	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		var event dto.ClaudeResponse
		if common.UnmarshalJsonStr(data, &event) != nil || event.Error != nil || !b.accept(c, info, &event, data) {
			apiErr = bridgeError(types.ErrorCodeBadResponseBody)
			sr.Stop(apiErr)
		} else if b.receipt.MessageStopped {
			sr.Done()
		}
	})

	// A final usage delta is independent of message_stop and client delivery.
	// Never use message_start.output_tokens or estimates as a final receipt.
	var usage, display *dto.Usage
	if b.finalUsage {
		usage = b.receipt.Usage
		usage.UsageSource = "upstream_reported"
		public := *usage
		public.PromptTokens += usage.PromptTokensDetails.CachedTokens + max(usage.PromptTokensDetails.CachedCreationTokens,
			usage.ClaudeCacheCreation5mTokens+usage.ClaudeCacheCreation1hTokens)
		public.TotalTokens = public.PromptTokens + public.CompletionTokens
		display = &public
	}
	truncated := b.stop == "max_tokens"
	if apiErr == nil {
		switch {
		case c.Request.Context().Err() != nil || !b.receipt.MessageStopped || !info.StreamStatus.IsNormalEnd() || info.StreamStatus.HasErrors():
			apiErr = bridgeError(types.ErrorCodeBadResponse)
		case !truncated && (b.partialTool || (b.stop == "tool_use" && !b.tool) ||
			(b.stop != "end_turn" && b.stop != "stop_sequence" && b.stop != "tool_use")):
			apiErr = bridgeError(types.ErrorCodeBadResponseBody)
		case !b.output.HasOutput() && !(truncated && usage != nil && usage.CompletionTokens > 0):
			apiErr = bridgeError(types.ErrorCodeEmptyResponse)
		case usage == nil:
			apiErr = bridgeError(types.ErrorCodeBadResponseBody)
		}
	}
	b.output.Finish(truncated, display, apiErr)
	terminal, delivery := "missing", "failed"
	if b.receipt.MessageStopped {
		terminal = "message_stop"
	}
	if c.Request.Context().Err() != nil {
		delivery = "disconnected"
	} else if apiErr == nil {
		delivery = "complete"
	}
	rc.CaptureZTAPIResponseCompletion(info, terminal, delivery)
	return usage, apiErr
}

func (b *messagesBridge) accept(c *gin.Context, info *rc.RelayInfo, e *dto.ClaudeResponse, data string) bool {
	switch e.Type {
	case "ping":
		return true
	case "message_start":
		if b.started || e.Message == nil || e.Message.Usage == nil || !b.meter(c, info, e, e.Message.Usage, data, "message.usage") {
			return false
		}
		b.started = true
		return true
	case "error", "":
		return false
	}
	if !b.started {
		return false
	}
	switch e.Type {
	case "content_block_start", "content_block_delta", "content_block_stop":
		if b.stop != "" || e.Index == nil || *e.Index != b.nextIndex {
			return false
		}
		return b.content(e)
	case "message_delta":
		if b.block != nil || b.stop != "" || e.Delta == nil {
			b.finalUsage = false
			return false
		}
		if e.Delta.StopReason != nil {
			b.stop = *e.Delta.StopReason
			maybeMarkClaudeRefusal(c, b.stop)
		}
		if e.Usage != nil {
			if !b.meter(c, info, e, e.Usage, data, "usage") {
				return false
			}
			b.finalUsage = b.stop != ""
		}
		return true
	case "message_stop":
		if b.block != nil || b.stop == "" {
			return false
		}
		FormatClaudeResponseInfo(e, nil, &b.receipt)
	}
	return true
}

func (b *messagesBridge) content(e *dto.ClaudeResponse) bool {
	switch e.Type {
	case "content_block_start":
		if b.block != nil || e.ContentBlock == nil {
			return false
		}
		b.block = e.ContentBlock
		switch b.block.Type {
		case "text":
			b.output.Text(false, b.block.GetText())
		case "thinking":
			if b.block.Thinking != nil {
				b.output.Text(true, *b.block.Thinking)
			}
		case "tool_use":
			return b.block.Id != "" && b.block.Name != ""
		}
	case "content_block_delta":
		d := e.Delta
		if b.block == nil || d == nil {
			return false
		}
		switch d.Type {
		case "thinking_delta":
			if b.block.Type != "thinking" || d.Thinking == nil {
				return false
			}
			b.output.Text(true, *d.Thinking)
		case "text_delta":
			if b.block.Type != "text" || d.Text == nil {
				return false
			}
			b.output.Text(false, *d.Text)
		case "input_json_delta":
			if b.block.Type == "tool_use" && d.PartialJson != nil {
				b.args.WriteString(*d.PartialJson)
			}
		}
	case "content_block_stop":
		if b.block == nil {
			return false
		}
		if b.block.Type == "tool_use" {
			// A streamed tool normally starts with input:{}; only use that
			// value if no incremental JSON followed. Never run a partial call.
			args := b.args.String()
			if args == "" {
				args = "{}"
				if b.block.Input != nil {
					raw, err := common.Marshal(b.block.Input)
					if err != nil {
						return false
					}
					args = string(raw)
				}
			}
			if !gjson.Valid(args) || !gjson.Parse(args).IsObject() || common.RejectDuplicateJsonObjectMembers(strings.NewReader(args)) != nil {
				b.partialTool = true
			} else {
				b.output.Tool(b.block.Id, b.block.Name, args)
				b.tool = true
			}
			b.args.Reset()
		}
		b.output.EndText()
		b.block = nil
		b.nextIndex++
	}
	return true
}

// Validate presence before the DTO erases missing vs explicit zero, and merge
// cumulative output (never add the provisional count from message_start).
func (b *messagesBridge) meter(c *gin.Context, info *rc.RelayInfo, e *dto.ClaudeResponse, u *dto.ClaudeUsage, data, path string) bool {
	raw := gjson.Get(data, path)
	required := "input_tokens"
	if e.Type == "message_delta" {
		required = "output_tokens"
	}
	valid := raw.Get(required).Type == gjson.Number && common.RejectDuplicateJsonObjectMembers(strings.NewReader(data)) == nil
	raw.ForEach(func(k, v gjson.Result) bool {
		switch name := strings.ToLower(k.String()); name {
		case "input_tokens", "output_tokens", "cache_read_input_tokens", "cache_creation_input_tokens":
			valid = valid && k.String() == name && v.Type == gjson.Number
		case "cache_creation":
			valid = valid && k.String() == name && (v.IsObject() || v.Type == gjson.Null)
			v.ForEach(func(tier, qty gjson.Result) bool {
				valid = valid && qty.Type == gjson.Number && (tier.String() == "ephemeral_5m_input_tokens" ||
					tier.String() == "ephemeral_1h_input_tokens" || qty.Raw == "0")
				return valid
			})
		default:
			if strings.Contains(name, "cache") || strings.Contains(name, "ephemeral_") {
				valid = valid && v.Raw == "0"
			}
		}
		return valid
	})
	for _, n := range []int{u.InputTokens, u.OutputTokens, u.CacheReadInputTokens, u.CacheCreationInputTokens, u.GetCacheCreation5mTokens(), u.GetCacheCreation1hTokens()} {
		valid = valid && n >= 0 && n <= math.MaxInt/8
	}
	if u.CacheCreation != nil && raw.Get("cache_creation_input_tokens").Exists() &&
		u.CacheCreationInputTokens != u.GetCacheCreation5mTokens()+u.GetCacheCreation1hTokens() {
		valid = false
	}
	if !valid {
		rc.RecordZTAPIUsageIntegrityFailure(c, info, "usage_invalid_quantity")
		return false
	}
	captureClaudeStreamUsageEvidence(info, data, e.Type)
	captureClaudeWebSearchUsage(c, info, &b.receipt, u)
	FormatClaudeResponseInfo(e, nil, &b.receipt)
	b.receipt.Usage.CompletionTokens = u.OutputTokens
	return true
}
