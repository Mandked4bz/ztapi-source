package service

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	constant2 "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

const (
	maxRelayRemoteMedia   = 16
	claudeRemoteImagesKey = "relay_claude_remote_images"
)

// AdmitRelayRemoteMedia runs before token estimation, including when CountToken is disabled.
// Count URL occurrences, not distinct hosts or URLs, and never resolve or fetch a reference here.
func AdmitRelayRemoteMedia(c *gin.Context, request dto.Request) error {
	count := 0
	var claudeImages map[string]struct{}
	add := func(ref string, claudeImage bool) {
		if ref == "" || count > maxRelayRemoteMedia {
			return
		}
		count++
		if claudeImage {
			if claudeImages == nil {
				claudeImages = make(map[string]struct{})
			}
			claudeImages[ref] = struct{}{}
		}
	}
	addURI := func(ref string) {
		if isRemoteMediaURI(ref) {
			add(ref, false)
		}
	}
	geminiParts := func(content dto.GeminiChatContent) {
		for _, part := range content.Parts {
			if part.FileData != nil {
				// Native fileData can refer to provider storage, not an HTTP origin.
				add(part.FileData.FileUri, false)
			}
			if part.InlineData != nil {
				addURI(part.InlineData.Data)
			}
		}
	}
	claudePart := func(part dto.ClaudeMediaMessage) {
		if source := part.Source; source != nil {
			if source.Type == "url" {
				add(source.Url, part.Type == "image")
			} else if source := part.ToFileSource(); source != nil && isRemoteMediaURI(source.GetRawData()) {
				add(source.GetRawData(), part.Type == "image")
			}
		}
	}
	claudeParts := func(parts []dto.ClaudeMediaMessage) {
		for _, part := range parts {
			claudePart(part)
			if part.Type == "tool_result" {
				for _, child := range part.ParseMediaContent() {
					claudePart(child)
				}
			}
		}
	}
	switch r := request.(type) {
	case *dto.GeneralOpenAIRequest:
		for i := range r.Messages {
			for _, part := range r.Messages[i].ParseContent() {
				if source := part.ToFileSource(); source != nil {
					addURI(source.GetRawData())
				}
			}
		}
	case *dto.OpenAIResponsesRequest:
		visitResponsesMedia(r.Input, addURI)
	case *dto.OpenAIResponsesCompactionRequest:
		visitResponsesMedia(r.Input, addURI)
	case *dto.ClaudeRequest:
		if r.System != nil && !r.IsStringSystem() {
			claudeParts(r.ParseSystem())
		}
		for _, message := range r.Messages {
			if !message.IsStringContent() {
				parts, _ := message.ParseContent()
				claudeParts(parts)
			}
		}
	case *dto.GeminiChatRequest:
		for _, content := range r.Contents {
			geminiParts(content)
		}
		if r.SystemInstructions != nil {
			geminiParts(*r.SystemInstructions)
		}
	case *dto.GeminiEmbeddingRequest:
		geminiParts(r.Content)
	case *dto.GeminiBatchEmbeddingRequest:
		for _, req := range r.Requests {
			if req != nil {
				geminiParts(req.Content)
			}
		}
	case *dto.ImageRequest:
		for _, value := range []json.RawMessage{r.Image, r.Images, r.Mask} {
			visitMediaJSON(value, addURI)
		}
		for _, key := range []string{"image_url", "image_urls", "image_prompt", "input_image"} {
			visitMediaJSON(r.Extra[key], addURI)
		}
	case *dto.AudioRequest:
		visitMediaJSON(r.RefAudio, addURI)
	}
	if count > maxRelayRemoteMedia {
		return fmt.Errorf("requests support at most %d remote media references", maxRelayRemoteMedia)
	}
	if c != nil && len(claudeImages) != 0 {
		c.Set(claudeRemoteImagesKey, claudeImages)
	}
	return nil
}

func isRemoteMediaURI(value string) bool {
	scheme, _, found := strings.Cut(value, "://")
	if !found {
		return false
	}
	switch strings.ToLower(scheme) {
	case "http", "https", "gs", "s3":
		return true
	}
	return false
}

func isClaudeRemoteImage(c *gin.Context, source types.FileSource) bool {
	if c == nil || source == nil || !source.IsURL() {
		return false
	}
	images, _ := common.GetContextKeyType[map[string]struct{}](c, claudeRemoteImagesKey)
	_, ok := images[source.GetRawData()]
	return ok
}

func visitResponsesMedia(raw json.RawMessage, visit func(string)) {
	type item struct {
		Type     string          `json:"type"`
		Content  json.RawMessage `json:"content"`
		Output   json.RawMessage `json:"output"`
		ImageURL json.RawMessage `json:"image_url"`
		FileURL  json.RawMessage `json:"file_url"`
	}
	part := func(input item) {
		switch input.Type {
		case "input_image":
			visitMediaJSON(input.ImageURL, visit)
		case "input_file":
			visitMediaJSON(input.FileURL, visit)
		}
	}
	var inputs []json.RawMessage
	if common.GetJsonType(raw) != "array" || common.Unmarshal(raw, &inputs) != nil {
		return
	}
	for _, rawInput := range inputs {
		var input item
		if common.Unmarshal(rawInput, &input) != nil {
			continue
		}
		part(input)
		var nested json.RawMessage
		switch input.Type {
		case "", "message":
			nested = input.Content
		case "function_call_output", "custom_tool_call_output":
			nested = input.Output
		}
		var parts []json.RawMessage
		if common.GetJsonType(nested) == "array" && common.Unmarshal(nested, &parts) == nil {
			for _, rawPart := range parts {
				var content item
				if common.Unmarshal(rawPart, &content) == nil {
					part(content)
				}
			}
		}
	}
}

func visitMediaJSON(raw json.RawMessage, visit func(string)) {
	switch common.GetJsonType(raw) {
	case "string":
		var url string
		if common.Unmarshal(raw, &url) == nil {
			visit(url)
		}
	case "object":
		var fields map[string]json.RawMessage
		if common.Unmarshal(raw, &fields) == nil {
			for _, key := range []string{"url", "image_url", "file_url"} {
				if value := fields[key]; common.GetJsonType(value) == "string" {
					visitMediaJSON(value, visit)
				}
			}
		}
	case "array":
		var entries []json.RawMessage
		if common.Unmarshal(raw, &entries) == nil {
			for _, entry := range entries {
				if common.GetJsonType(entry) != "array" {
					visitMediaJSON(entry, visit)
				}
			}
		}
	}
}

func getImageToken(c *gin.Context, fileMeta *types.FileMeta, model string, stream, allowRemote bool) (int, error) {
	if fileMeta == nil || fileMeta.Source == nil {
		return 0, fmt.Errorf("image_url_is_nil")
	}

	// Defaults for 4o/4.1/4.5 family unless overridden below
	baseTokens := 85
	tileTokens := 170

	// Model classification
	lowerModel := strings.ToLower(model)

	// Special cases from existing behavior
	if strings.HasPrefix(lowerModel, "glm-4") {
		return 1047, nil
	}

	// Patch-based models (32x32 patches, capped at 1536, with multiplier)
	isPatchBased := false
	multiplier := 1.0
	switch {
	case strings.Contains(lowerModel, "gpt-4.1-mini"):
		isPatchBased = true
		multiplier = 1.62
	case strings.Contains(lowerModel, "gpt-4.1-nano"):
		isPatchBased = true
		multiplier = 2.46
	case strings.HasPrefix(lowerModel, "o4-mini"):
		isPatchBased = true
		multiplier = 1.72
	case strings.HasPrefix(lowerModel, "gpt-5-mini"):
		isPatchBased = true
		multiplier = 1.62
	case strings.HasPrefix(lowerModel, "gpt-5-nano"):
		isPatchBased = true
		multiplier = 2.46
	}

	// Tile-based model tokens and bases per doc
	if !isPatchBased {
		if strings.HasPrefix(lowerModel, "gpt-4o-mini") {
			baseTokens = 2833
			tileTokens = 5667
		} else if strings.HasPrefix(lowerModel, "gpt-5-chat-latest") || (strings.HasPrefix(lowerModel, "gpt-5") && !strings.Contains(lowerModel, "mini") && !strings.Contains(lowerModel, "nano")) {
			baseTokens = 70
			tileTokens = 140
		} else if strings.HasPrefix(lowerModel, "o1") || strings.HasPrefix(lowerModel, "o3") || strings.HasPrefix(lowerModel, "o1-pro") {
			baseTokens = 75
			tileTokens = 150
		} else if strings.Contains(lowerModel, "computer-use-preview") {
			baseTokens = 65
			tileTokens = 129
		} else if strings.Contains(lowerModel, "4.1") || strings.Contains(lowerModel, "4o") || strings.Contains(lowerModel, "4.5") {
			baseTokens = 85
			tileTokens = 170
		}
	}

	// Respect existing feature flags/short-circuits
	if fileMeta.Detail == "low" && !isPatchBased {
		return baseTokens, nil
	}

	// Whether to count image tokens at all
	if !constant.GetMediaToken || (fileMeta.Source.IsURL() && !allowRemote) {
		return 3 * baseTokens, nil
	}

	if !constant.GetMediaTokenNotStream && !stream {
		return 3 * baseTokens, nil
	}
	// Normalize detail
	if fileMeta.Detail == "auto" || fileMeta.Detail == "" {
		fileMeta.Detail = "high"
	}

	// Remote image estimation must use the strict reader even on a compatibility route.
	var cachedData *types.CachedFileData
	var err error
	if fileMeta.Source.IsURL() {
		cachedData, err = loadStrictRemoteImageSource(c, fileMeta.Source, "get_image_config")
	} else {
		cachedData, err = LoadFileSource(c, fileMeta.Source, "get_image_config")
	}
	if err != nil {
		return 0, err
	}
	config, format, err := imageConfigFromCache(cachedData)
	if err != nil {
		return 0, err
	}
	if config.Width == 0 || config.Height == 0 {
		// not an image, but might be a valid file
		if format != "" {
			// file type
			return 3 * baseTokens, nil
		}
		return 0, errors.New("failed to decode image config")
	}

	width := config.Width
	height := config.Height
	logger.LogDebug(c, "image token input: format=%s, width=%d, height=%d", format, width, height)

	if isPatchBased {
		// 32x32 patch-based calculation with 1536 cap and model multiplier
		ceilDiv := func(a, b int) int { return (a + b - 1) / b }
		rawPatchesW := ceilDiv(width, 32)
		rawPatchesH := ceilDiv(height, 32)
		rawPatches := rawPatchesW * rawPatchesH
		if rawPatches > 1536 {
			// scale down
			area := float64(width * height)
			r := math.Sqrt(float64(32*32*1536) / area)
			wScaled := float64(width) * r
			hScaled := float64(height) * r
			// adjust to fit whole number of patches after scaling
			adjW := math.Floor(wScaled/32.0) / (wScaled / 32.0)
			adjH := math.Floor(hScaled/32.0) / (hScaled / 32.0)
			adj := math.Min(adjW, adjH)
			if !math.IsNaN(adj) && adj > 0 {
				r = r * adj
			}
			wScaled = float64(width) * r
			hScaled = float64(height) * r
			patchesW := math.Ceil(wScaled / 32.0)
			patchesH := math.Ceil(hScaled / 32.0)
			imageTokens := int(patchesW * patchesH)
			if imageTokens > 1536 {
				imageTokens = 1536
			}
			return int(math.Round(float64(imageTokens) * multiplier)), nil
		}
		// below cap
		imageTokens := rawPatches
		return int(math.Round(float64(imageTokens) * multiplier)), nil
	}

	// Tile-based calculation for 4o/4.1/4.5/o1/o3/etc.
	// Step 1: fit within 2048x2048 square
	maxSide := math.Max(float64(width), float64(height))
	fitScale := 1.0
	if maxSide > 2048 {
		fitScale = maxSide / 2048.0
	}
	fitW := int(math.Round(float64(width) / fitScale))
	fitH := int(math.Round(float64(height) / fitScale))

	// Step 2: scale so that shortest side is exactly 768
	minSide := math.Min(float64(fitW), float64(fitH))
	if minSide == 0 {
		return baseTokens, nil
	}
	shortScale := 768.0 / minSide
	finalW := int(math.Round(float64(fitW) * shortScale))
	finalH := int(math.Round(float64(fitH) * shortScale))

	// Count 512px tiles
	tilesW := (finalW + 512 - 1) / 512
	tilesH := (finalH + 512 - 1) / 512
	tiles := tilesW * tilesH

	logger.LogDebug(c, "image token scaled size: width=%d, height=%d, tiles=%d", finalW, finalH, tiles)

	return tiles*tileTokens + baseTokens, nil
}

func EstimateRequestToken(c *gin.Context, meta *types.TokenCountMeta, info *relaycommon.RelayInfo) (int, error) {
	// 是否统计token
	if !constant.CountToken {
		return 0, nil
	}

	if meta == nil {
		return 0, errors.New("token count meta is nil")
	}

	if info.RelayFormat == types.RelayFormatOpenAIRealtime {
		return 0, nil
	}
	if info.RelayMode == constant2.RelayModeAudioTranscription || info.RelayMode == constant2.RelayModeAudioTranslation {
		multiForm, err := common.ParseMultipartFormReusable(c)
		if err != nil {
			return 0, fmt.Errorf("error parsing multipart form: %v", err)
		}
		fileHeaders := multiForm.File["file"]
		totalAudioToken := 0
		for _, fileHeader := range fileHeaders {
			file, err := fileHeader.Open()
			if err != nil {
				return 0, fmt.Errorf("error opening audio file: %v", err)
			}
			defer file.Close()
			// get ext and io.seeker
			ext := filepath.Ext(fileHeader.Filename)
			duration, err := common.GetAudioDuration(c.Request.Context(), file, ext)
			if err != nil {
				return 0, fmt.Errorf("error getting audio duration: %v", err)
			}
			// 一分钟 1000 token，与 $price / minute 对齐
			totalAudioToken += int(math.Round(math.Ceil(duration) / 60.0 * 1000))
		}
		return totalAudioToken, nil
	}

	model := common.GetContextKeyString(c, constant.ContextKeyOriginalModel)
	tkm := 0

	if meta.TokenType == types.TokenTypeTextNumber {
		tkm += utf8.RuneCountInString(meta.CombineText)
	} else {
		tkm += CountTextToken(meta.CombineText, model)
	}

	if info.RelayFormat == types.RelayFormatOpenAI {
		tkm += meta.ToolsCount * 8
		tkm += meta.MessagesCount * 3 // 每条消息的格式化token数量
		tkm += meta.NameCount * 3
		tkm += 3
	}

	shouldFetchFiles := true

	if info.RelayFormat == types.RelayFormatGemini {
		shouldFetchFiles = false
	}

	// 是否本地计算媒体token数量
	if !constant.GetMediaToken {
		shouldFetchFiles = false
	}

	// 是否在非流模式下本地计算媒体token数量
	if !constant.GetMediaTokenNotStream && !info.IsStream {
		shouldFetchFiles = false
	}

	// Never pre-read a remote document, audio or native URI just to guess its type.
	// Only OpenAI chat dimension estimation can need an actual remote image download here.
	for _, file := range meta.Files {
		if file == nil || file.Source == nil || file.Source.IsURL() {
			continue
		}

		if file.FileType == "" {
			cachedData, err := LoadFileSource(c, file.Source, "token_counter")
			if err != nil {
				if shouldFetchFiles {
					return 0, fmt.Errorf("error getting file type: %v", err)
				}
				continue
			}
			file.FileType = DetectFileType(cachedData.MimeType)
		}
	}

	for i, file := range meta.Files {
		if file == nil || file.Source == nil {
			continue
		}
		switch file.FileType {
		case types.FileTypeImage:
			if common.IsOpenAITextModel(model) {
				token, err := getImageToken(c, file, model, info.IsStream, info.RelayFormat == types.RelayFormatOpenAI)
				if err != nil {
					return 0, fmt.Errorf("error counting image token at media index %d: %w", i, err)
				}
				tkm += token
			} else {
				tkm += 520
			}
		case types.FileTypeAudio:
			tkm += 256
		case types.FileTypeVideo:
			tkm += 4096 * 2
		case types.FileTypeFile:
			tkm += 4096
		default:
			tkm += 4096 // Default case for unknown file types
		}
	}

	common.SetContextKey(c, constant.ContextKeyPromptTokens, tkm)
	return tkm, nil
}

func CountTokenRealtime(info *relaycommon.RelayInfo, request dto.RealtimeEvent, model string) (int, int, error) {
	audioToken := 0
	textToken := 0
	switch request.Type {
	case dto.RealtimeEventTypeSessionUpdate:
		if request.Session != nil {
			msgTokens := CountTextToken(request.Session.Instructions, model)
			textToken += msgTokens
		}
	case dto.RealtimeEventResponseAudioDelta:
		// count audio token
		atk, err := CountAudioTokenOutput(request.Delta, info.OutputAudioFormat)
		if err != nil {
			return 0, 0, fmt.Errorf("error counting audio token: %v", err)
		}
		audioToken += atk
	case dto.RealtimeEventResponseAudioTranscriptionDelta, dto.RealtimeEventResponseFunctionCallArgumentsDelta:
		// count text token
		tkm := CountTextToken(request.Delta, model)
		textToken += tkm
	case dto.RealtimeEventInputAudioBufferAppend:
		// count audio token
		atk, err := CountAudioTokenInput(request.Audio, info.InputAudioFormat)
		if err != nil {
			return 0, 0, fmt.Errorf("error counting audio token: %v", err)
		}
		audioToken += atk
	case dto.RealtimeEventConversationItemCreated:
		if request.Item != nil {
			switch request.Item.Type {
			case "message":
				for _, content := range request.Item.Content {
					if content.Type == "input_text" {
						tokens := CountTextToken(content.Text, model)
						textToken += tokens
					}
				}
			}
		}
	case dto.RealtimeEventTypeResponseDone:
		// count tools token
		if !info.IsFirstRequest {
			if info.RealtimeTools != nil && len(info.RealtimeTools) > 0 {
				for _, tool := range info.RealtimeTools {
					toolTokens := CountTokenInput(tool, model)
					textToken += 8
					textToken += toolTokens
				}
			}
		}
	}
	return textToken, audioToken, nil
}

func CountTokenInput(input any, model string) int {
	switch v := input.(type) {
	case string:
		return CountTextToken(v, model)
	case []string:
		text := ""
		for _, s := range v {
			text += s
		}
		return CountTextToken(text, model)
	case []interface{}:
		text := ""
		for _, item := range v {
			text += fmt.Sprintf("%v", item)
		}
		return CountTextToken(text, model)
	}
	return CountTokenInput(fmt.Sprintf("%v", input), model)
}

func CountAudioTokenInput(audioBase64 string, audioFormat string) (int, error) {
	if audioBase64 == "" {
		return 0, nil
	}
	duration, err := parseAudio(audioBase64, audioFormat)
	if err != nil {
		return 0, err
	}
	return int(duration / 60 * 100 / 0.06), nil
}

func CountAudioTokenOutput(audioBase64 string, audioFormat string) (int, error) {
	if audioBase64 == "" {
		return 0, nil
	}
	duration, err := parseAudio(audioBase64, audioFormat)
	if err != nil {
		return 0, err
	}
	return int(duration / 60 * 200 / 0.24), nil
}

// CountTextToken 统计文本的token数量，仅OpenAI模型使用tokenizer，其余模型使用估算
func CountTextToken(text string, model string) int {
	if text == "" {
		return 0
	}
	if common.IsOpenAITextModel(model) {
		tokenEncoder := getTokenEncoder(model)
		return getTokenNum(tokenEncoder, text)
	} else {
		// 非openai模型，使用tiktoken-go计算没有意义，使用估算节省资源
		return EstimateTokenByModel(model, text)
	}
}
