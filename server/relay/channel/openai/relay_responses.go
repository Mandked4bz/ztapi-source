package openai

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

func OaiResponsesHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	defer service.CloseResponseBodyGracefully(resp)
	terminal, writeState := "missing", "not_completed"
	defer func() { relaycommon.CaptureZTAPIResponseCompletion(info, terminal, writeState) }()

	// read response body
	var responsesResponse dto.OpenAIResponsesResponse
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, types.NewOpenAIError(err, types.ErrorCodeReadResponseBodyFailed, http.StatusInternalServerError)
	}
	usage := &dto.Usage{}
	if observed := relaycommon.ObserveZTAPIOpenAIUsage(c, info, responseBody); observed != nil {
		usage = observed
		relaycommon.CaptureZTAPIUpstreamUsageEvidence(info, responseBody, "nonstream")
	}
	err = common.Unmarshal(responseBody, &responsesResponse)
	if err != nil {
		return usage, types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusInternalServerError, types.ErrOptionWithSkipRetry())
	}
	var status string
	if common.Unmarshal(responsesResponse.Status, &status) == nil {
		switch status {
		case "completed", "failed", "incomplete":
			terminal = status
		}
	}
	if (info == nil || info.ZTAPIPublicationSnapshot == nil) && responsesResponse.Usage != nil {
		usage.PromptTokens = responsesResponse.Usage.InputTokens
		usage.CompletionTokens = responsesResponse.Usage.OutputTokens
		usage.TotalTokens = responsesResponse.Usage.TotalTokens
		if responsesResponse.Usage.InputTokensDetails != nil {
			usage.PromptTokensDetails.CachedTokens = responsesResponse.Usage.InputTokensDetails.CachedTokens
		}
	}
	if responsesResponse.HasImageGenerationCall() {
		c.Set("image_generation_call", true)
		c.Set("image_generation_call_quality", responsesResponse.GetQuality())
		c.Set("image_generation_call_size", responsesResponse.GetSize())
	}
	captureNativeHostedCalls(info, responsesResponse.Output, make(map[string]string))

	// 解析 Tools 用量
	if info != nil && info.ZTAPIPublicationSnapshot == nil && info.ResponsesUsageInfo != nil && info.ResponsesUsageInfo.BuiltInTools != nil {
		for _, tool := range responsesResponse.Tools {
			toolType := common.Interface2String(tool["type"])
			// Client-executed tools consume model tokens, not hosted-tool call fees.
			if toolType == "function" || toolType == "custom" {
				continue
			}
			buildToolinfo, ok := info.ResponsesUsageInfo.BuiltInTools[toolType]
			if !ok || buildToolinfo == nil {
				logger.LogError(c, fmt.Sprintf("BuiltInTools not found for tool type: %v", tool["type"]))
				continue
			}
			buildToolinfo.CallCount++
		}
	}
	if apiErr := nativeResponsesFailure(&responsesResponse); apiErr != nil {
		return usage, apiErr
	}
	if c.Writer != nil {
		service.CopyUpstreamResponseHeaders(c, resp.Header)
		c.Writer.Header().Set("Content-Length", fmt.Sprintf("%d", len(responseBody)))
		c.Writer.WriteHeader(resp.StatusCode)
		n, err := c.Writer.Write(responseBody)
		if err == nil && n != len(responseBody) {
			err = io.ErrShortWrite
		}
		if err == nil {
			err = helper.FlushWriter(c)
		}
		if err != nil {
			writeState = "failed"
			return usage, types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
		}
		writeState = "complete"
	}
	return usage, nil
}

func captureNativeHostedCalls(info *relaycommon.RelayInfo, output []dto.ResponsesOutput, seen map[string]string) {
	if info == nil || info.ZTAPIPublicationSnapshot == nil {
		return
	}
	if info.ResponsesUsageInfo == nil {
		info.ResponsesUsageInfo = &relaycommon.ResponsesUsageInfo{}
	}
	if info.ResponsesUsageInfo.BuiltInTools == nil {
		info.ResponsesUsageInfo.BuiltInTools = make(map[string]*relaycommon.BuildInToolInfo)
	}
	for _, item := range output {
		name := ""
		switch item.Type {
		case "function_call", "custom_tool_call":
			continue
		case "file_search_call":
			name = "file_search"
		case "web_search_call":
			name = "web_search_preview"
			if _, ok := info.ResponsesUsageInfo.BuiltInTools["web_search"]; ok {
				name = "web_search"
			}
		default:
			if !strings.HasSuffix(item.Type, "_call") {
				continue
			}
			name = "responses_hosted_usage_unconfirmed"
		}
		identity, state := "state\x00"+item.ID, item.Type+"\x00"+item.Status
		marker := "unconfirmed\x00" + item.ID
		known := name != "responses_hosted_usage_unconfirmed"
		progress := item.Status == "in_progress" || item.Status == "searching"
		if prior, ok := seen[identity]; item.ID != "" && ok {
			if prior == state {
				continue
			}
			priorProgress := prior == item.Type+"\x00in_progress" || prior == item.Type+"\x00searching"
			if !known || !priorProgress || (!progress && item.Status != "completed") || seen[marker] != "progress" {
				name = "responses_hosted_usage_unconfirmed"
				seen[marker] = "invalid"
			} else if item.Status == "completed" {
				// Replace this call's provisional unknown marker, not another call's.
				if unresolved := info.ResponsesUsageInfo.BuiltInTools["responses_hosted_usage_unconfirmed"]; unresolved != nil && unresolved.CallCount > 0 {
					unresolved.CallCount--
				}
				delete(seen, marker)
				delete(seen, "counted\x00"+item.ID)
			}
		}
		if item.ID == "" || item.Status != "completed" {
			name = "responses_hosted_usage_unconfirmed"
		}
		if name == "responses_hosted_usage_unconfirmed" {
			if prior, exists := seen[marker]; exists && prior != "invalid" {
				seen[identity] = state
				continue
			}
			if seen["counted\x00"+item.ID] == "1" {
				continue
			}
			if item.ID != "" && known && progress && seen[marker] != "invalid" {
				seen[marker] = "progress"
			} else {
				seen[marker] = "invalid"
			}
			seen["counted\x00"+item.ID] = "1"
		}
		seen[identity] = state
		tool := info.ResponsesUsageInfo.BuiltInTools[name]
		if tool == nil {
			tool = &relaycommon.BuildInToolInfo{ToolName: name}
			info.ResponsesUsageInfo.BuiltInTools[name] = tool
		}
		tool.CallCount++
	}
}

func nativeResponsesFailure(response *dto.OpenAIResponsesResponse) *types.NewAPIError {
	if response == nil {
		return nil
	}
	if oaiError := response.GetOpenAIError(); oaiError != nil && (oaiError.Type != "" || oaiError.Message != "" || oaiError.Code != nil) {
		return types.WithOpenAIError(*oaiError, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	var status string
	_ = common.Unmarshal(response.Status, &status)
	if status == "failed" || status == "incomplete" && !response.IsMeteredTruncation() {
		return types.NewOpenAIError(fmt.Errorf("responses ended with status %s", status), types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	return nil
}

func nativeResponsesStreamError(err types.OpenAIError) *types.NewAPIError {
	status := http.StatusBadGateway
	if isNativeResponsesRateLimit(err) {
		status = http.StatusTooManyRequests
		err.Type = "rate_limit_error"
	}
	return types.WithOpenAIError(err, status, types.ErrOptionWithSkipRetry())
}

func isNativeResponsesRateLimit(err types.OpenAIError) bool {
	code, _ := err.Code.(string)
	return code == "rate_limit_exceeded" || code == "rate_limit_error" || err.Type == "rate_limit_error"
}

func OaiResponsesStreamHandler(c *gin.Context, info *relaycommon.RelayInfo, resp *http.Response) (*dto.Usage, *types.NewAPIError) {
	if resp == nil || resp.Body == nil {
		logger.LogError(c, "invalid response or response body")
		return nil, types.NewError(fmt.Errorf("invalid response"), types.ErrorCodeBadResponse)
	}

	defer service.CloseResponseBodyGracefully(resp)

	var usage = &dto.Usage{}
	var responseTextBuilder strings.Builder
	var streamErr, downstreamErr *types.NewAPIError
	var reportedUsage, completed bool
	clientCtx := c.Request.Context()
	drain := info.ZTAPIResponsesReceiptDrain
	var seenFrame bool
	var failedBeforeOutput bool
	seenHosted := make(map[string]string)
	terminal := "missing"
	var responseID string
	defer func() {
		writeState := "not_completed"
		if clientCtx.Err() == context.Canceled {
			writeState = "disconnected"
		} else if downstreamErr != nil {
			writeState = "failed"
		} else if completed && streamErr == nil && (info.StreamStatus == nil || info.StreamStatus.IsNormalEnd() && !info.StreamStatus.HasErrors()) {
			writeState = "complete"
		}
		relaycommon.CaptureZTAPIResponseCompletion(info, terminal, writeState)
		if info.ZTAPIMetering != nil {
			info.ZTAPIMetering.ResponsesFailedBeforeOutput = failedBeforeOutput
		}
		if info.ZTAPIMetering != nil && streamErr != nil && streamErr.StatusCode == http.StatusTooManyRequests {
			info.ZTAPIMetering.UpstreamFailure = "rate_limit"
		}
	}()

	helper.StreamScannerHandler(c, resp, info, func(data string, sr *helper.StreamResult) {
		var event struct {
			Type  string `json:"type"`
			Error any    `json:"error"`
		}
		if err := common.UnmarshalJsonStr(data, &event); err != nil {
			streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
			sr.Error(err)
			return
		}
		if drain != nil && clientCtx.Err() != nil && drain.Remaining(clientCtx) <= 0 {
			sr.Stop(clientCtx.Err())
			return
		}
		switch event.Type {
		case "response.metadata":
			return
		case dto.ResponsesCodexMetadata, dto.ResponsesWebsocketTiming:
			// Do not feed supplier diagnostics to DTO coercion, usage,
			// request-ID binding, or the client-facing stream.
			var obj map[string]json.RawMessage
			if !utf8.ValidString(data) || common.RejectDuplicateJsonObjectMembers(strings.NewReader(data)) != nil ||
				common.UnmarshalJsonStr(data, &obj) != nil ||
				!dto.ValidResponsesVendorTelemetry(event.Type, obj) {
				streamErr = types.NewOpenAIError(fmt.Errorf("invalid responses telemetry"), types.ErrorCodeBadResponseBody, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
				sr.Stop(streamErr)
			}
			return
		}
		var streamResponse dto.ResponsesStreamResponse
		decodeErr := common.UnmarshalJsonStr(data, &streamResponse)
		if decodeErr == nil && streamResponse.Response != nil {
			switch streamResponse.Type {
			case "response.created", "response.queued", "response.in_progress", "response.completed", "response.incomplete":
				if id := streamResponse.Response.ID; id != "" {
					if responseID != "" && responseID != id {
						streamErr = types.NewOpenAIError(fmt.Errorf("inconsistent responses identity"), types.ErrorCodeBadResponseBody, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
						sr.Stop(streamErr)
						return
					}
					responseID = id
				}
			}
		}
		// Preserve raw metering evidence even if an unrelated DTO field fails to decode.
		if observed := relaycommon.ObserveZTAPIOpenAIUsage(c, info, []byte(data)); observed != nil {
			usage, reportedUsage = observed, true
			relaycommon.CaptureZTAPIUpstreamUsageEvidence(info, []byte(data), "stream")
		}
		if err := decodeErr; err != nil {
			logger.LogError(c, "failed to unmarshal stream response: "+err.Error())
			streamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponseBody, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
			sr.Error(err)
			return
		}
		if drain != nil && clientCtx.Err() == nil {
			switch streamResponse.Type {
			case "response.output_text.done", "response.function_call_arguments.done",
				"response.custom_tool_call_input.done", "response.reasoning_summary_text.done",
				"response.reasoning_text.done", "response.content_part.done", "response.output_item.done":
				drain.SetArmed(true)
			}
		}
		failedBeforeOutput = !seenFrame && streamResponse.Type == "response.failed" &&
			streamResponse.Response != nil && len(streamResponse.Response.Output) == 0
		seenFrame = true
		if streamResponse.Response != nil {
			captureNativeHostedCalls(info, streamResponse.Response.Output, seenHosted)
		}
		switch streamResponse.Type {
		case "response.completed":
			if streamResponse.Response != nil {
				if info.ZTAPIPublicationSnapshot == nil && streamResponse.Response.Usage != nil {
					reportedUsage = true
					usage.PromptTokens = streamResponse.Response.Usage.InputTokens
					usage.CompletionTokens = streamResponse.Response.Usage.OutputTokens
					usage.TotalTokens = streamResponse.Response.Usage.TotalTokens
					if streamResponse.Response.Usage.InputTokensDetails != nil {
						usage.PromptTokensDetails.CachedTokens = streamResponse.Response.Usage.InputTokensDetails.CachedTokens
					}
				}
				if streamResponse.Response.HasImageGenerationCall() {
					c.Set("image_generation_call", true)
					c.Set("image_generation_call_quality", streamResponse.Response.GetQuality())
					c.Set("image_generation_call_size", streamResponse.Response.GetSize())
				}
			}
			if apiErr := nativeResponsesFailure(streamResponse.Response); apiErr != nil {
				terminal = "invalid"
				streamErr = apiErr
				sr.Stop(apiErr)
				return
			}
			var status string
			if streamResponse.Response == nil || (len(streamResponse.Response.Status) > 0 && (common.Unmarshal(streamResponse.Response.Status, &status) != nil || status != "completed")) {
				terminal = "invalid"
				streamErr = types.NewOpenAIError(fmt.Errorf("invalid responses completion"), types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
				sr.Stop(streamErr)
				return
			}
			completed = true
			terminal = "response.completed"
			sr.Done()
		case "error", "response.error", "response.failed", "response.incomplete":
			terminal = streamResponse.Type
			if streamResponse.Type == "response.incomplete" && event.Error == nil && streamResponse.Response.IsMeteredTruncation() {
				completed = true
				sr.Done()
				break
			}
			streamErr = nativeResponsesFailure(streamResponse.Response)
			if streamErr != nil {
				upstream := streamErr.ToOpenAIError()
				if isNativeResponsesRateLimit(upstream) {
					streamErr = nativeResponsesStreamError(upstream)
				}
			}
			if streamErr == nil {
				var failure struct {
					Error any `json:"error"`
					types.OpenAIError
				}
				_ = common.UnmarshalJsonStr(data, &failure)
				if oaiError := dto.GetOpenAIError(failure.Error); oaiError != nil {
					streamErr = nativeResponsesStreamError(*oaiError)
				} else {
					if failure.Message == "" {
						failure.Message = fmt.Sprintf("responses stream error: %s", streamResponse.Type)
					}
					streamErr = nativeResponsesStreamError(failure.OpenAIError)
				}
			}
			sr.Stop(streamErr)
		case "response.output_text.delta":
			// 处理输出文本
			if info.ZTAPIPublicationSnapshot == nil && clientCtx.Err() == nil {
				responseTextBuilder.WriteString(streamResponse.Delta)
			}
		case dto.ResponsesOutputTypeItemDone:
			// 函数调用处理
			if streamResponse.Item != nil {
				if info != nil && info.ZTAPIPublicationSnapshot != nil {
					captureNativeHostedCalls(info, []dto.ResponsesOutput{*streamResponse.Item}, seenHosted)
					break
				}
				switch streamResponse.Item.Type {
				case dto.BuildInCallWebSearchCall:
					if info != nil && info.ResponsesUsageInfo != nil && info.ResponsesUsageInfo.BuiltInTools != nil {
						if webSearchTool, exists := info.ResponsesUsageInfo.BuiltInTools[dto.BuildInToolWebSearchPreview]; exists && webSearchTool != nil {
							webSearchTool.CallCount++
						}
					}
				}
			}
		}
		forward := streamErr == nil
		switch streamResponse.Type {
		case "error", "response.error", "response.failed", "response.incomplete":
			forward = true
		}
		if downstreamErr == nil && forward && (drain == nil || clientCtx.Err() == nil) {
			publicData := data
			if !completed || streamResponse.Type != "response.incomplete" {
				publicData = types.PublicStreamErrorPayload(data)
			}
			payload := fmt.Sprintf("event: %s\ndata: %s\n\n", streamResponse.Type, publicData)
			n, err := c.Writer.Write([]byte(payload))
			if err == nil && n != len(payload) {
				err = io.ErrShortWrite
			}
			if err == nil {
				err = helper.FlushWriter(c)
			}
			if err != nil {
				downstreamErr = types.NewOpenAIError(err, types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
				sr.Error(err)
				// Read remaining billing receipts, but never send a later success terminal.
			} else if completed && (streamResponse.Type == "response.completed" || streamResponse.Type == "response.incomplete") {
				relaycommon.ConfirmZTAPINativeResponsesStreamTerminal(c, data)
			}
		}
	})

	if streamErr != nil {
		return usage, streamErr
	}
	if drain != nil && clientCtx.Err() != nil {
		return usage, types.NewOpenAIError(clientCtx.Err(), types.ErrorCodeBadResponse, 499,
			types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
	}
	if downstreamErr != nil {
		return usage, downstreamErr
	}
	if !completed || info.StreamStatus != nil && (!info.StreamStatus.IsNormalEnd() || info.StreamStatus.HasErrors()) {
		return usage, types.NewOpenAIError(fmt.Errorf("responses stream ended without a valid completion"), types.ErrorCodeBadResponse, http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	if !reportedUsage && info.ZTAPIPublicationSnapshot == nil {
		if usage.CompletionTokens == 0 {
			// 计算输出文本的 token 数量
			tempStr := responseTextBuilder.String()
			if len(tempStr) > 0 {
				// 非正常结束，使用输出文本的 token 数量
				completionTokens := service.CountTextToken(tempStr, info.UpstreamModelName)
				usage.CompletionTokens = completionTokens
			}
		}

		if usage.PromptTokens == 0 && usage.CompletionTokens != 0 {
			usage.PromptTokens = info.GetEstimatePromptTokens()
		}
	}
	if info.ZTAPIPublicationSnapshot == nil {
		usage.TotalTokens = usage.PromptTokens + usage.CompletionTokens
	}

	return usage, nil
}
