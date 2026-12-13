package service

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestRelayRemoteMediaAdmissionAcrossProtocols(t *testing.T) {
	const uri = `https://media.example.test/asset`
	const chatImage = `{"type":"image_url","image_url":{"url":"` + uri + `"}}`
	const chatVideo = `{"type":"video_url","video_url":"` + uri + `"}`
	const responseImage = `{"type":"input_image","image_url":"` + uri + `"}`
	const responseFile = `{"type":"input_file","file_url":{"url":"` + uri + `"}}`
	const claudeImage = `{"type":"image","source":{"type":"url","url":"` + uri + `"}}`
	const claudeDoc = `{"type":"document","source":{"type":"url","url":"` + uri + `"}}`
	const geminiFile = `{"fileData":{"fileUri":"gs://example-bucket/asset","mimeType":"video/mp4"}}`
	const geminiInline = `{"inlineData":{"mimeType":"image/png","data":"` + uri + `"}}`
	for _, tc := range []struct {
		name, template, first, last string
		newRequest                  func() dto.Request
	}{
		{"chat", `{"messages":[{"role":"user","content":[%s]},{"role":"user","content":[%s]}]}`, chatImage, chatVideo, func() dto.Request { return &dto.GeneralOpenAIRequest{} }},
		{"responses", `{"input":[{"type":"message","role":"user","content":[%s]},{"type":"function_call_output","output":[%s]}]}`, responseImage, responseFile, func() dto.Request { return &dto.OpenAIResponsesRequest{} }},
		{"responses compaction", `{"input":[%s,%s]}`, responseImage, responseFile, func() dto.Request { return &dto.OpenAIResponsesCompactionRequest{} }},
		{"claude", `{"messages":[{"role":"user","content":[%s,{"type":"tool_result","content":[%s]}]}]}`, claudeImage, claudeDoc, func() dto.Request { return &dto.ClaudeRequest{} }},
		{"gemini", `{"contents":[{"parts":[%s]}],"systemInstruction":{"parts":[%s]}}`, geminiFile, geminiInline, func() dto.Request { return &dto.GeminiChatRequest{} }},
		{"gemini embedding", `{"requests":[{"content":{"parts":[%s]}},{"content":{"parts":[%s]}}]}`, geminiFile, geminiInline, func() dto.Request { return &dto.GeminiBatchEmbeddingRequest{} }},
		{"image edits", `{"images":[%s],"mask":%s}`, `{"image_url":"` + uri + `"}`, `"` + uri + `"`, func() dto.Request { return &dto.ImageRequest{} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, n := range []int{15, 16} {
				payload := fmt.Sprintf(tc.template, strings.Repeat(tc.first+",", n-1)+tc.first, tc.last)
				request := tc.newRequest()
				require.NoError(t, common.UnmarshalJsonStr(payload, request))
				err := AdmitRelayRemoteMedia(nil, request)
				if n == 15 {
					require.NoError(t, err)
				} else {
					require.ErrorContains(t, err, "at most 16 remote media references")
				}
			}
		})
	}
	request := &dto.GeneralOpenAIRequest{}
	const localPart = `{"type":"image_url","image_url":{"url":"data:image/png;base64,aW5saW5l"}},{"type":"text","text":"` + uri + `"}`
	require.NoError(t, common.UnmarshalJsonStr(`{"messages":[{"role":"user","content":[`+strings.Repeat(localPart+",", 17)+chatImage+`]}]}`, request))
	require.NoError(t, AdmitRelayRemoteMedia(nil, request), "inline data and text are not remote references")
}

func TestRelayRemoteMediaEstimationLeavesNativeReferencesUnread(t *testing.T) {
	oldCount, oldMedia, oldNonStream := constant.CountToken, constant.GetMediaToken, constant.GetMediaTokenNotStream
	constant.CountToken, constant.GetMediaToken, constant.GetMediaTokenNotStream = true, true, true
	t.Cleanup(func() {
		constant.CountToken, constant.GetMediaToken, constant.GetMediaTokenNotStream = oldCount, oldMedia, oldNonStream
	})
	for _, format := range []types.RelayFormat{types.RelayFormatClaude, types.RelayFormatOpenAIResponses, types.RelayFormatGemini} {
		t.Run(string(format), func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/", nil).WithContext(ctx)
			common.SetContextKey(c, constant.ContextKeyOriginalModel, "gpt-4o")
			const ref = "https://media.example.test:0/forwarded-reference"
			meta := &types.TokenCountMeta{Files: []*types.FileMeta{
				types.NewFileMeta(types.FileTypeImage, types.NewURLFileSource(ref)),
				types.NewFileMeta(types.FileTypeFile, types.NewURLFileSource(ref)),
			}}
			tokens, err := EstimateRequestToken(c, meta, &relaycommon.RelayInfo{RelayFormat: format, IsStream: true})
			require.NoError(t, err)
			require.Positive(t, tokens)
			for _, file := range meta.Files {
				require.False(t, file.Source.HasCache())
			}
		})
	}
}

func TestRelayClaudeRemoteMediaStrictExtractionWithoutTokenCount(t *testing.T) {
	old := constant.CountToken
	constant.CountToken = false
	t.Cleanup(func() { constant.CountToken = old })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/", nil).WithContext(ctx)
	const ref = "https://media.example.test/asset?X-Amz-Signature=fixture-value"
	imageSource := &dto.ClaudeMessageSource{Type: "url", Url: ref}
	request := &dto.ClaudeRequest{Messages: []dto.ClaudeMessage{{Role: "user", Content: []dto.ClaudeMediaMessage{
		{Type: "image", Source: imageSource},
	}}}}
	require.NoError(t, AdmitRelayRemoteMedia(c, request))
	source := types.NewURLFileSource(ref)
	wrongCache := types.NewMemoryCachedData("dGV4dA==", "text/plain", 4)
	source.SetCache(wrongCache)
	c.Set(getContextCacheKey(ref), wrongCache)
	_, _, err := GetBase64Data(c, source, "formatting image for Claude")
	require.ErrorIs(t, err, context.Canceled, "actual extraction must not use the unvalidated generic cache")
	require.NotContains(t, err.Error(), "fixture-value")
	require.NotContains(t, err.Error(), ref)
}

func TestRelayRemoteMediaCappedBodyAndUnsignedErrors(t *testing.T) {
	for _, tc := range []struct {
		body string
		err  error
	}{{"abc", nil}, {"abcd", errRemoteMediaTooLarge}} {
		body := &cappedRemoteMediaBody{ReadCloser: io.NopCloser(strings.NewReader(tc.body)), remaining: 3}
		data, err := io.ReadAll(body)
		require.ErrorIs(t, err, tc.err)
		require.Equal(t, "abc", string(data))
	}
	reader := bytes.NewReader([]byte("fixture body"))
	resp := &http.Response{StatusCode: http.StatusOK, ContentLength: remoteMediaMaxBytes + 1,
		Header: http.Header{"Content-Type": {"image/png"}}, Body: io.NopCloser(reader)}
	_, _, err := readRemoteFile(resp, "", true)
	require.ErrorContains(t, err, "exceeds")
	require.Equal(t, len("fixture body"), reader.Len())
	resp.ContentLength = int64(reader.Len())
	resp.Header.Set("Content-Type", "text/plain")
	_, _, err = readRemoteFile(resp, "", true)
	require.ErrorContains(t, err, "unsupported Claude remote image Content-Type")
	require.Equal(t, len("fixture body"), reader.Len())
	const ref = "https://media.example.test:0/path?X-Amz-Signature=fixture-value"
	_, err = DoDownloadRequest(ref)
	require.ErrorContains(t, err, "invalid remote media port")
	require.NotContains(t, err.Error(), "fixture-value")
	require.NotContains(t, err.Error(), ref)
}
