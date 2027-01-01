package model

import (
	"context"
	"github.com/QuantumNous/new-api/types"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

const (
	ZTAPIWorkbenchInlineImageInputs      = "inline-base64-v1"
	ZTAPIWorkbenchMaxInputTokensPerImage = 1000000
	ZTAPIWorkbenchNativeSonnetModel      = "zt-claude-sonnet-5.5"
	ZTAPIWorkbenchNativeSonnetSource     = "claude-sonnet-5-5"
	ZTAPIWorkbenchNativeSonnetChannel    = 4
	ZTAPIWorkbenchDeepSeekModel          = "zt-deepseek-v4-pro"
	ZTAPIWorkbenchDeepSeekSource         = "deepseek-v4-pro"
	ZTAPIWorkbenchDeepSeekChannel        = 2
	ZTAPIWorkbenchDeepSeekOrigin         = ZTAPIWorkbenchOpusBetaOrigin
	ZTAPIWorkbenchKimiResponsesModel     = "zt-kimi-k2.7-code"
	ZTAPIWorkbenchKimiResponsesSource    = "kimi-k2.7-code"
	ZTAPIWorkbenchKimiResponsesChannel   = 2
	ZTAPIWorkbenchKimiResponsesOrigin    = "https://ai.yunxinapi.com/hub"
	ZTAPIWorkbenchXcloudOrigin           = "https://www.xcloudtoken.com"
)

type approvedWorkbenchRouteSpec struct {
	ChannelID        int
	Origin           string
	ClientProtocol   string
	UpstreamProtocol string
	SourceModel      string
	UpstreamModel    string
	ProviderFamily   string
	AllowImages      bool
	RequireImages    bool
}

type workbenchRouteKey struct {
	public  string
	channel int
}

// RC39 selects only from these original single-route entries for its probes.
var approvedJointWorkbenchRoutes = map[string]approvedWorkbenchRouteSpec{
	// Claude via Yunxin Chat Completions bridge (ch=2)
	"zt-claude-fable-5":    {2, ZTAPIWorkbenchOpusBetaOrigin, "messages", "chat-completions", "claude-fable-5", "claude-fable-5-hc", ZTAPIProviderAnthropic, true, false},
	"zt-claude-haiku-4.5":  {2, ZTAPIWorkbenchOpusBetaOrigin, "messages", "chat-completions", "claude-haiku-4-5-20251001", "claude-haiku-4-5-20251001-hc", ZTAPIProviderAnthropic, true, false},
	"zt-claude-opus-4.6":   {2, ZTAPIWorkbenchOpusBetaOrigin, "messages", "chat-completions", "claude-opus-4-6", "claude-opus-4-6-hc", ZTAPIProviderAnthropic, true, false},
	"zt-claude-opus-4.7":   {2, ZTAPIWorkbenchOpusBetaOrigin, "messages", "chat-completions", "claude-opus-4-7", "claude-opus-4-7-hc", ZTAPIProviderAnthropic, true, false},
	"zt-claude-opus-4.8":   {2, ZTAPIWorkbenchOpusBetaOrigin, "messages", "chat-completions", "claude-opus-4-8", "claude-opus-4-8-hc", ZTAPIProviderAnthropic, true, false},
	"zt-claude-opus-5":     {2, ZTAPIWorkbenchOpusBetaOrigin, "messages", "chat-completions", "claude-opus-5", "claude-opus-5-hc", ZTAPIProviderAnthropic, true, false},
	"zt-claude-opus-5.5":   {2, ZTAPIWorkbenchOpusBetaOrigin, "messages", "chat-completions", "claude-opus-5-5", "claude-opus-5-5-hc", ZTAPIProviderAnthropic, true, false},
	"zt-claude-sonnet-4.6": {2, ZTAPIWorkbenchOpusBetaOrigin, "messages", "chat-completions", "claude-sonnet-4-6", "claude-sonnet-4-6-hc", ZTAPIProviderAnthropic, true, false},
	"zt-claude-sonnet-5":   {2, ZTAPIWorkbenchOpusBetaOrigin, "messages", "chat-completions", "claude-sonnet-5", "claude-sonnet-5-hc", ZTAPIProviderAnthropic, true, false},
	// Claude via Xcloud Chat Completions bridge (ch=4)
	"zt-claude-fable-5-1": {4, ZTAPIWorkbenchXcloudOrigin, "messages", "chat-completions", "claude-fable-5-1", "claude-fable-5-1", ZTAPIProviderAnthropic, true, false},
	// Claude via Xcloud Native Anthropic Messages (ch=4)
	"zt-claude-fable-5-2":  {4, ZTAPIWorkbenchXcloudOrigin, "messages", "messages", "claude-fable-5-2", "claude-fable-5-2", ZTAPIProviderAnthropic, true, false},
	"zt-claude-haiku-5.5":  {4, ZTAPIWorkbenchXcloudOrigin, "messages", "messages", "claude-haiku-5-5", "claude-haiku-5-5", ZTAPIProviderAnthropic, true, false},
	"zt-claude-sonnet-5.5": {4, ZTAPIWorkbenchXcloudOrigin, "messages", "messages", "claude-sonnet-5-5", "claude-sonnet-5-5", ZTAPIProviderAnthropic, true, false},
	// OpenAI GPT Native Responses (ch=2 & ch=7)
	"zt-gpt-5.6-luna":  {2, ZTAPIWorkbenchOpusBetaOrigin, "responses", "responses", "gpt-5.6-luna", "gpt-5.6-luna-hc", ZTAPIProviderOpenAI, true, false},
	"zt-gpt-6-astra":   {2, ZTAPIWorkbenchOpusBetaOrigin, "responses", "responses", "gpt-6-astra", "gpt-6-astra-hc", ZTAPIProviderOpenAI, true, false},
	"zt-gpt-6-sol":     {2, ZTAPIWorkbenchOpusBetaOrigin, "responses", "responses", "gpt-6-sol", "gpt-6-sol-hc", ZTAPIProviderOpenAI, true, false},
	"zt-gpt-6.1-sol":   {2, ZTAPIWorkbenchOpusBetaOrigin, "responses", "responses", "gpt-6.1-sol", "gpt-6.1-sol-hc", ZTAPIProviderOpenAI, true, true},
	"zt-gpt-6.1-terra": {7, ZTAPIWorkbenchXcloudOrigin, "responses", "responses", "gpt-6.1-terra", "gpt-6.1-terra", ZTAPIProviderOpenAI, true, false},
	"zt-gpt-6.2-astra": {7, ZTAPIWorkbenchXcloudOrigin, "responses", "responses", "gpt-6.2-astra", "gpt-6.2-astra", ZTAPIProviderOpenAI, true, false},
	"zt-gpt-6.2-sol":   {7, ZTAPIWorkbenchXcloudOrigin, "responses", "responses", "gpt-6.2-sol", "gpt-6.2-sol", ZTAPIProviderOpenAI, true, false},
	// DeepSeek V4 / V4.1 Native Responses with Reasoning Replay (ch=2 & ch=8)
	"zt-deepseek-v4-flash":   {2, ZTAPIWorkbenchOpusBetaOrigin, "responses", "responses", "deepseek-v4-flash", "deepseek-v4-flash", ZTAPIProviderDeepSeek, false, false},
	"zt-deepseek-v4-pro":     {2, ZTAPIWorkbenchOpusBetaOrigin, "responses", "responses", "deepseek-v4-pro", "deepseek-v4-pro", ZTAPIProviderDeepSeek, false, false},
	"zt-deepseek-v4.1-flash": {8, ZTAPIWorkbenchXcloudOrigin, "responses", "responses", "deepseek-v4.1-flash", "deepseek-v4.1-flash", ZTAPIProviderDeepSeek, false, false},
	// GLM-5 Family (ch=2)
	"zt-glm-5":   {2, ZTAPIWorkbenchOpusBetaOrigin, "responses", "chat-completions", "glm-5", "glm-5", ZTAPIProviderGLM, false, false},
	"zt-glm-5.1": {2, ZTAPIWorkbenchOpusBetaOrigin, "responses", "chat-completions", "glm-5.1", "glm-5.1", ZTAPIProviderGLM, false, false},
	"zt-glm-5.3": {2, ZTAPIWorkbenchOpusBetaOrigin, "responses", "responses", "glm-5.3", "glm-5.3", ZTAPIProviderGLM, false, false},
	// Kimi K2.5 - K2.7 Family via Responses-over-Chat-Completions (ch=2)
	"zt-kimi-k2.5":      {2, ZTAPIWorkbenchOpusBetaOrigin, "responses", "chat-completions", "kimi-k2.5", "kimi-k2.5", ZTAPIProviderMoonshot, true, false},
	"zt-kimi-k2.6":      {2, ZTAPIWorkbenchOpusBetaOrigin, "responses", "chat-completions", "kimi-k2.6", "kimi-k2.6", ZTAPIProviderMoonshot, false, false},
	"zt-kimi-k2.7-code": {2, ZTAPIWorkbenchOpusBetaOrigin, "responses", "chat-completions", "kimi-k2.7-code", "kimi-k2.7-code", ZTAPIProviderMoonshot, false, false},
	// Future bridge specs; these do not establish a publication or live channel binding.
	"zt-gemini-3-flash-preview": {2, ZTAPIWorkbenchOpusBetaOrigin, "responses", "chat-completions", "gemini-3-flash-preview", "gemini-3-flash-preview", ZTAPIProviderGoogle, true, false},
	"zt-gemini-3.1-pro-preview": {2, ZTAPIWorkbenchOpusBetaOrigin, "responses", "chat-completions", "gemini-3.1-pro-preview", "gemini-3.1-pro-preview", ZTAPIProviderGoogle, true, false},
	"zt-gemini-3.5-flash":       {2, ZTAPIWorkbenchOpusBetaOrigin, "responses", "chat-completions", "gemini-3.5-flash", "gemini-3.5-flash", ZTAPIProviderGoogle, true, false},
	"zt-gemini-4-neon":          {4, ZTAPIWorkbenchXcloudOrigin, "responses", "chat-completions", "gemini-4-neon", "gemini-4-neon", ZTAPIProviderGoogle, true, false},
	"zt-qwen-3.7-max":           {2, ZTAPIWorkbenchOpusBetaOrigin, "responses", "chat-completions", "qwen3.7-max", "qwen3.7-max", ZTAPIProviderQwen, true, false},
	"zt-qwen-3.8-max":           {2, ZTAPIWorkbenchOpusBetaOrigin, "responses", "chat-completions", "qwen3.8-max", "qwen3.8-max", ZTAPIProviderQwen, true, false},
}

type workbenchAlternateRouteKey struct {
	public   string
	channel  int
	upstream string
}

// Additional joint-platform pins are never considered by the RC39 probe selector.
var approvedAlternateJointWorkbenchRoutes = map[workbenchAlternateRouteKey]approvedWorkbenchRouteSpec{
	{"zt-claude-sonnet-5.5", 2, "claude-sonnet-5-5-hc"}:                {2, ZTAPIWorkbenchOpusBetaOrigin, "messages", "chat-completions", "claude-sonnet-5-5", "claude-sonnet-5-5-hc", ZTAPIProviderAnthropic, true, false},
	{"zt-claude-fable-5-1", 2, "claude-fable-5-1-hc"}:                  {2, ZTAPIWorkbenchOpusBetaOrigin, "messages", "chat-completions", "claude-fable-5-1", "claude-fable-5-1-hc", ZTAPIProviderAnthropic, false, false},
	{"zt-claude-haiku-5.5", 2, "claude-haiku-5-5-hc"}:                  {2, ZTAPIWorkbenchOpusBetaOrigin, "messages", "chat-completions", "claude-haiku-5-5", "claude-haiku-5-5-hc", ZTAPIProviderAnthropic, false, false},
	{"zt-deepseek-v4-flash", 2, "deepseek-v4-flash-prime"}:             {2, ZTAPIWorkbenchOpusBetaOrigin, "responses", "chat-completions", "deepseek-v4-flash", "deepseek-v4-flash-prime", ZTAPIProviderDeepSeek, false, false},
	{"zt-deepseek-v4-pro", 2, "deepseek-v4-pro-prime"}:                 {2, ZTAPIWorkbenchOpusBetaOrigin, "responses", "chat-completions", "deepseek-v4-pro", "deepseek-v4-pro-prime", ZTAPIProviderDeepSeek, false, false},
	{"zt-glm-5.2", 2, "glm-5.2"}:                                       {2, ZTAPIWorkbenchOpusBetaOrigin, "responses", "chat-completions", "glm-5.2", "glm-5.2", ZTAPIProviderGLM, false, false},
	{"zt-glm-5.3-flash", 2, "glm-5.3-flash"}:                           {2, ZTAPIWorkbenchOpusBetaOrigin, "responses", "chat-completions", "glm-5.3-flash", "glm-5.3-flash", ZTAPIProviderGLM, false, false},
	{"zt-gpt-5.6-sol", 2, "gpt-5.6-sol-hc"}:                            {2, ZTAPIWorkbenchOpusBetaOrigin, "responses", "responses", "gpt-5.6-sol", "gpt-5.6-sol-hc", ZTAPIProviderOpenAI, true, false},
	{"zt-gpt-5.6-terra", 2, "gpt-5.6-terra-hc"}:                        {2, ZTAPIWorkbenchOpusBetaOrigin, "responses", "responses", "gpt-5.6-terra", "gpt-5.6-terra-hc", ZTAPIProviderOpenAI, true, false},
	{"zt-gpt-6-luna", 2, "gpt-6-luna-hc"}:                              {2, ZTAPIWorkbenchOpusBetaOrigin, "responses", "responses", "gpt-6-luna", "gpt-6-luna-hc", ZTAPIProviderOpenAI, true, false},
	{"zt-gpt-6.1-terra", 2, "gpt-6.1-terra-hc"}:                        {2, ZTAPIWorkbenchOpusBetaOrigin, "responses", "responses", "gpt-6.1-terra", "gpt-6.1-terra-hc", ZTAPIProviderOpenAI, true, false},
	{"zt-gpt-6.2-astra", 2, "gpt-6.2-astra-hc"}:                        {2, ZTAPIWorkbenchOpusBetaOrigin, "responses", "responses", "gpt-6.2-astra", "gpt-6.2-astra-hc", ZTAPIProviderOpenAI, true, false},
	{"zt-gpt-6.2-sol", 2, "gpt-6.2-sol-hc"}:                            {2, ZTAPIWorkbenchOpusBetaOrigin, "responses", "responses", "gpt-6.2-sol", "gpt-6.2-sol-hc", ZTAPIProviderOpenAI, true, false},
	{"zt-kimi-k3", 2, "kimi-k3-prime"}:                                 {2, ZTAPIWorkbenchOpusBetaOrigin, "responses", "chat-completions", "kimi-k3", "kimi-k3-prime", ZTAPIProviderMoonshot, false, false},
	{"zt-kimi-k3.1-pro", 2, "kimi-k3.1-pro-prime"}:                     {2, ZTAPIWorkbenchOpusBetaOrigin, "responses", "chat-completions", "kimi-k3.1-pro", "kimi-k3.1-pro-prime", ZTAPIProviderMoonshot, false, false},
	{"zt-kimi-k3.1-pro-highspeed", 2, "kimi-k3.1-pro-highspeed-prime"}: {2, ZTAPIWorkbenchOpusBetaOrigin, "responses", "chat-completions", "kimi-k3.1-pro-highspeed", "kimi-k3.1-pro-highspeed-prime", ZTAPIProviderMoonshot, false, false},
}

func ApprovedJointPlatformPin(publicModel string, channelID int, origin, clientProto, upstreamProto, sourceModel, upstreamModel string, inlineImages bool) (string, bool) {
	if origin == ztapiWorkbenchQianxingOrigin {
		return approvedQianxingWorkbenchRoute(publicModel, channelID, origin, clientProto, upstreamProto, sourceModel, upstreamModel)
	}
	spec, ok := approvedJointWorkbenchRoutes[publicModel]
	if !ok || spec.ChannelID != channelID || spec.UpstreamModel != upstreamModel || spec.UpstreamProtocol != upstreamProto {
		spec, ok = approvedAlternateJointWorkbenchRoutes[workbenchAlternateRouteKey{publicModel, channelID, upstreamModel}]
	}
	if !ok || spec.ChannelID != channelID || spec.Origin != origin ||
		spec.ClientProtocol != clientProto || spec.UpstreamProtocol != upstreamProto ||
		spec.SourceModel != sourceModel || spec.UpstreamModel != upstreamModel {
		return "", false
	}
	if inlineImages && !spec.AllowImages || !inlineImages && spec.RequireImages {
		return "", false
	}
	return spec.ProviderFamily, true
}

// ApprovedJointPlatformExecutionPin checks the fixed route, including its image
// capability. The platform policy separately checks the vision attestation.
func ApprovedJointPlatformExecutionPin(publicModel string, channelID int, origin string, e ZTAPIWorkbenchExecution) (string, bool) {
	if e.Role != "project" || e.IsRC39VisionMetering() || (e.PinnedChannelID != 0 && e.PinnedChannelID != channelID) {
		return "", false
	}
	inlineImages := e.UsesInlineImages()
	if !inlineImages && !e.noImagePolicy() {
		return "", false
	}
	return ApprovedJointPlatformPin(publicModel, channelID, origin, e.ClientProtocol, e.UpstreamProtocol,
		e.SourceModel, e.UpstreamModel, inlineImages)
}

// ZTAPIWorkbenchExecution is a trusted deployment pin, never client input.
// ReceiptSHA256 identifies the independently reviewed route/accounting receipt.
type ZTAPIWorkbenchExecution struct {
	Role                   string `json:"role"`
	ClientProtocol         string `json:"client_protocol"`
	UpstreamProtocol       string `json:"upstream_protocol"`
	SourceModel            string `json:"source_model"`
	UpstreamModel          string `json:"upstream_model"`
	PriceSourceID          int64  `json:"price_source_id"`
	PriceSourceVersion     uint64 `json:"price_source_version"`
	ReceiptSHA256          string `json:"receipt_sha256"`
	ImageInputs            string `json:"image_inputs,omitempty"`
	MaxInputTokensPerImage int    `json:"max_input_tokens_per_image,omitempty"`
	ImageReceiptSHA256     string `json:"image_receipt_sha256,omitempty"`
	ImageProbeBodySHA256   string `json:"image_probe_body_sha256,omitempty"`
	PinnedChannelID        int    `json:"-"`
	PinnedUpstreamOrigin   string `json:"-"`
	rc39VisionBatchID      string
}

func (e ZTAPIWorkbenchExecution) UsesInlineImages() bool {
	return e.ImageInputs == ZTAPIWorkbenchInlineImageInputs &&
		(e.IsRC39VisionMetering() || e.ClientProtocol == "responses" && e.UpstreamProtocol == "responses" || e.UsesNativeClaudeMessages() ||
			(e.bridgesClaude() || e.bridgesResponses()) && e.ImageProbeBodySHA256 == "" &&
				e.hasIndependentImageReceipt()) &&
		e.MaxInputTokensPerImage >= 1 && e.MaxInputTokensPerImage <= ZTAPIWorkbenchMaxInputTokensPerImage
}

func (e ZTAPIWorkbenchExecution) MatchesAllowedChannels(ids []int) bool {
	if e.PinnedChannelID > 0 {
		return slices.Contains(ids, e.PinnedChannelID)
	}
	// Legacy internal callers supply a snapshot already narrowed to one channel.
	return len(ids) == 1 && ids[0] > 0
}

func (e ZTAPIWorkbenchExecution) UsesNativeClaudeMessages() bool {
	return e.Role == "project" && e.ClientProtocol == "messages" && e.UpstreamProtocol == "messages" &&
		(e.SourceModel == ZTAPIWorkbenchNativeSonnetSource || e.SourceModel == "claude-haiku-5-5" || e.SourceModel == "claude-fable-5-2" || e.usesQianxingNativeMessages()) &&
		e.UpstreamModel == e.SourceModel
}

func (e ZTAPIWorkbenchExecution) UsesNativeSonnetMessages() bool {
	return e.UsesNativeClaudeMessages() && e.SourceModel == ZTAPIWorkbenchNativeSonnetSource
}

func (e ZTAPIWorkbenchExecution) UsesBridgedClaudeMessages() bool {
	return e.bridgesClaude() && (e.UsesInlineImages() || e.noImagePolicy())
}

func (e ZTAPIWorkbenchExecution) bridgesClaude() bool {
	return e.Role == "project" && e.ClientProtocol == "messages" && e.UpstreamProtocol == "chat-completions" &&
		(strings.HasPrefix(e.SourceModel, "claude-") || e.PinnedChannelID == types.QianxingGeminiChannel && e.PinnedUpstreamOrigin == types.QianxingGeminiOrigin && e.SourceModel == e.UpstreamModel && types.IsQianxingGemini(e.SourceModel))
}

func (e ZTAPIWorkbenchExecution) UsesNativeDeepSeekResponses() bool {
	return e.Role == "project" && e.ClientProtocol == "responses" && e.UpstreamProtocol == "responses" &&
		(e.SourceModel == ZTAPIWorkbenchDeepSeekSource || e.SourceModel == "deepseek-v4-flash" || e.SourceModel == "deepseek-v4.1-flash") &&
		e.UpstreamModel == e.SourceModel &&
		e.ImageInputs == "" && e.MaxInputTokensPerImage == 0 && e.ImageReceiptSHA256 == "" && e.ImageProbeBodySHA256 == ""
}

func (e ZTAPIWorkbenchExecution) UsesBridgedResponsesViaChat() bool {
	return e.bridgesResponses() && (e.UsesInlineImages() || e.noImagePolicy())
}

func (e ZTAPIWorkbenchExecution) bridgesResponses() bool {
	sameOrPrime := e.UpstreamModel == e.SourceModel ||
		((strings.HasPrefix(e.SourceModel, "kimi-k3") || e.SourceModel == "deepseek-v4-pro" || e.SourceModel == "deepseek-v4-flash") &&
			e.UpstreamModel == e.SourceModel+"-prime")
	return e.Role == "project" && e.ClientProtocol == "responses" && e.UpstreamProtocol == "chat-completions" &&
		sameOrPrime &&
		(!strings.HasPrefix(e.SourceModel, "kimi-") || e.SourceModel == "kimi-k2.5" || e.noImagePolicy())
}

func (e ZTAPIWorkbenchExecution) noImagePolicy() bool {
	return e.ImageInputs == "" && e.MaxInputTokensPerImage == 0 && e.ImageReceiptSHA256 == "" && e.ImageProbeBodySHA256 == ""
}

type workbenchExecutionContextKey struct{}

func WithZTAPIWorkbenchExecution(ctx context.Context, execution ZTAPIWorkbenchExecution) context.Context {
	return context.WithValue(ctx, workbenchExecutionContextKey{}, execution)
}

func ZTAPIWorkbenchExecutionFromContext(ctx context.Context) (ZTAPIWorkbenchExecution, bool) {
	execution, ok := ctx.Value(workbenchExecutionContextKey{}).(ZTAPIWorkbenchExecution)
	return execution, ok
}

// ZTAPIWorkbenchCurrentDirectChannel checks current database state rather
// than accepting a stale publication/ability cache as execution authority.
func ZTAPIWorkbenchCurrentDirectChannel(ctx context.Context, pub *ZTAPIRuntimePublication, group string, channelID int) (*Channel, error) {
	if DB == nil || pub == nil || group == "" || group == "auto" || !slices.Contains(pub.AllowedChannelIDs, channelID) {
		return nil, ErrZTAPIModelNotPublic
	}
	db := workbenchCatalogDB(ctx)
	var snapshot ZTAPIModelPublicationSnapshot
	err := db.Table("ztapi_model_publication_snapshots AS s").Select("s.*").
		Joins(`JOIN ztapi_model_configs AS c ON c.publication_snapshot_id = s.id
			AND c.id = s.model_config_id AND c.version = s.model_version AND c.public_name = s.public_name
			AND c.source_model = s.source_model AND c.protocol = s.protocol AND c.provider_family = s.provider_family`).
		Joins("JOIN ztapi_model_price_sources AS p ON p.id = s.price_source_id").
		Where("s.id = ? AND c.published = ? AND p.version = ?", pub.SnapshotID, true, pub.PriceSourceVersion).Take(&snapshot).Error
	if err != nil {
		return nil, err
	}
	retail, err := ztapiQianxingRetailSnapshot(db, &snapshot)
	if err != nil {
		return nil, err
	}
	var price ZTAPIModelPriceSource
	if err := db.Select("model_config_id", "source_model", "version").First(&price, retail.PriceSourceID).Error; err != nil {
		return nil, err
	}
	if price.ModelConfigID != retail.ModelConfigID || price.SourceModel != retail.SourceModel || price.Version != pub.PriceSourceVersion ||
		snapshot.QianxingCostSourceID != pub.QianxingCostSourceID || snapshot.XcloudCostSourceID != pub.XcloudCostSourceID {
		return nil, ErrZTAPIModelNotPublic
	}
	if snapshot.ModelConfigID != pub.ModelConfigID || snapshot.ModelVersion != pub.Version ||
		snapshot.PublicName != pub.PublicName || snapshot.SourceModel != pub.SourceModel ||
		snapshot.Protocol != pub.Protocol || snapshot.ProviderFamily != pub.ProviderFamily ||
		snapshot.PriceSourceID != pub.PriceSourceID || !slices.Contains(snapshot.ChannelIDs(), channelID) ||
		!ztapiGroupAllowed(snapshot.Groups(), group) {
		return nil, ErrZTAPIModelNotPublic
	}
	var ability Ability
	if err := db.Where(commonGroupCol+" = ? AND model = ? AND channel_id = ? AND enabled = ?",
		group, pub.SourceModel, channelID, true).Take(&ability).Error; err != nil {
		return nil, err
	}
	if ability.Group != group || ability.Model != pub.SourceModel {
		return nil, ErrZTAPIModelGroupForbidden
	}
	var channel Channel
	if err := db.Where("id = ? AND status = ?", channelID, common.ChannelStatusEnabled).Take(&channel).Error; err != nil {
		return nil, err
	}
	return &channel, nil
}

// ZTAPIWorkbenchMappedModel resolves the same chain used by the relay, but
// rejects ambiguous JSON rather than treating it as evidence for execution.
func ZTAPIWorkbenchMappedModel(raw, source string) string {
	if raw = strings.TrimSpace(raw); raw == "" {
		return source
	}
	mapping := map[string]string{}
	if common.RejectDuplicateJsonObjectMembers(strings.NewReader(raw)) != nil ||
		common.DecodeJsonStrict(strings.NewReader(raw), &mapping) != nil || mapping == nil {
		return ""
	}
	seen := map[string]bool{}
	for current := source; !seen[current]; current = mapping[current] {
		if next := mapping[current]; next == "" || next == current {
			return current
		}
		seen[current] = true
	}
	return ""
}
