package openai

import (
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service/openaicompat"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

// ResponsesRenderer shares the Responses wire format with the Chat bridge,
// but leaves receipt validation and accounting to the native adapter.
type ResponsesRenderer struct{ stream responsesViaChatStream }

func NewResponsesRenderer(c *gin.Context, info *relaycommon.RelayInfo, conversion *openaicompat.ResponsesChatConversion, stream bool) *ResponsesRenderer {
	r := &ResponsesRenderer{stream: responsesViaChatStream{
		c: c, info: info, silent: !stream, customTools: conversion.CustomTools, toolNames: conversion.ToolNames,
		id: newResponsesViaChatID("resp_"), createdAt: time.Now().Unix(), calls: map[int]*responsesViaChatItem{},
	}}
	if stream {
		helper.SetEventStreamHeaders(c)
		r.stream.start()
	}
	return r
}

func (r *ResponsesRenderer) Text(reasoning bool, delta string) {
	kind := "message"
	if reasoning {
		kind = "reasoning"
	}
	r.stream.text(kind, delta)
}

func (r *ResponsesRenderer) EndText() { r.stream.closeOpen() }

func (r *ResponsesRenderer) Tool(id, name, args string) {
	r.stream.toolCall(dto.ToolCallResponse{ID: id, Function: dto.FunctionResponse{Name: name, Arguments: args}})
	r.stream.closeCalls()
}

func (r *ResponsesRenderer) HasOutput() bool { return hasDeliverableResponsesOutput(r.stream.output) }

func (r *ResponsesRenderer) Finish(truncated bool, usage *dto.Usage, apiErr *types.NewAPIError) {
	s := &r.stream
	if s.c.Request.Context().Err() != nil {
		return
	}
	status := "completed"
	var details map[string]any
	if apiErr != nil {
		if s.silent {
			return
		}
		status = "failed"
	} else if truncated {
		status, details = responsesViaChatStatus("length")
	}
	response := responsesViaChatEnvelope(s.info, s.id, s.createdAt, status, details, s.output, usage)
	if apiErr != nil {
		response["error"] = map[string]any{"code": string(apiErr.GetErrorCode()), "message": "The upstream stream did not complete successfully."}
	}
	if s.silent {
		s.c.JSON(http.StatusOK, response)
	} else {
		s.emit("response."+status, map[string]any{"response": response})
	}
}
