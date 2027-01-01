package model

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
)

const ztapiWorkbenchQianxingOrigin = "https://fast.qianxing.pro"

type qianxingWorkbenchReceipt struct {
	public, imageLogID string
}

// Each route is backed by a successful streaming image receipt on the
// independently metered supplier probe, not a response header identifier.
var qianxingWorkbenchReceipts = map[string]qianxingWorkbenchReceipt{
	"gpt-5.6-sol":       {"zt-gpt-5.6-sol", "202612141756586828576918268d9d6e4Bj5kaN"},
	"gpt-5.6-terra":     {"zt-gpt-5.6-terra", "202612141757399045745268268d9d6uytj15Uk"},
	"gpt-6-astra":       {"zt-gpt-6-astra", "202612141758120550181478268d9d6NaNSp17e"},
	"gpt-6-sol":         {"zt-gpt-6-sol", "202612141758410705742808268d9d6qKZd3kmY"},
	"gpt-6.1-sol":       {"zt-gpt-6.1-sol", "202612141759159881241358268d9d6Utd7Cmq7"},
	"gpt-6.2-astra":     {"zt-gpt-6.2-astra", "202612141759435270089148268d9d6Ytj2vPWV"},
	"gpt-6.2-sol":       {"zt-gpt-6.2-sol", "202612141800103620520958268d9d67z4phDMz"},
	"gpt-6.3-astra":     {"zt-gpt-6.3-astra", "202612141800370348122608268d9d6Vro45C6A"},
	"claude-fable-5":    {"zt-claude-fable-5", "202612141800428355077328268d9d6WJWfToWV"},
	"claude-fable-5-1":  {"zt-claude-fable-5-1", "202612141804207848796248268d9d6FCFMLrsf"},
	"claude-opus-4-6":   {"zt-claude-opus-4.6", "202612141804284868691328268d9d6SXKeDooS"},
	"claude-opus-4-7":   {"zt-claude-opus-4.7", "202612141801027855980898268d9d6hIWfyVkK"},
	"claude-opus-4-8":   {"zt-claude-opus-4.8", "202612141801084781969818268d9d6Rfihp8Yf"},
	"claude-opus-5":     {"zt-claude-opus-5", "202612141804358144558988268d9d6JpxQNHha"},
	"claude-opus-5-6":   {"zt-claude-opus-5.6", "202612241403158209260288268d9d6vQe0eJ0C"},
	"claude-sonnet-5-6": {"zt-claude-sonnet-5.6", "202612241403223733698978268d9d6p5B7tYlB"},
	"claude-opus-5-5":   {"zt-claude-opus-5.5", "202612141801208338027328268d9d679I3ZhlZ"},
	"claude-sonnet-4-6": {"zt-claude-sonnet-4.6", "202612141801269155668068268d9d6t2VdOzRJ"},
}

func QianxingWorkbenchImageReceipt(source string) string {
	// S-89: SHA-256 of the independently matched supplier log response for
	// each streaming vision probe (live-redacted.json, kind=visionstream).
	switch source {
	case "gemini-4-hydrogen":
		return "5298ea96604697e49c7ca16b8d46420cc35d46df61566bfe983ca162aab6ae83"
	case "gemini-4-neon":
		return "bc081815b38bac9d968ae551368911e389143e6be2c94d69a0401b1953ff6ecf"
	case "gemini-helium":
		return "66d828062ff326e1ad62d8a03d756f490953bed9d6226efd0fd99bdcda6ca5d7"
	}
	if r, ok := qianxingWorkbenchReceipts[source]; ok {
		return common.HashZTAPIKey("qianxing-20261215:stream-vision:" + source + ":" + r.imageLogID)
	}
	return ""
}

func approvedQianxingWorkbenchRoute(public string, channel int, origin, client, upstreamProtocol, source, physical string) (string, bool) {
	if channel == types.QianxingGeminiChannel {
		return ZTAPIProviderGoogle, types.QianxingGeminiBinding(source, public, []int{channel}) && physical == source && origin == types.QianxingGeminiOrigin && (client == "messages" || client == "responses") && upstreamProtocol == "chat-completions"
	}
	r, ok := qianxingWorkbenchReceipts[source]
	if !ok || origin != ztapiWorkbenchQianxingOrigin || channel <= 8 || (types.IsZTAPIQianxingClaude56(source) && channel != 14) || source != physical ||
		r.public != public || client != upstreamProtocol {
		return "", false
	}
	switch {
	case types.IsZTAPIQianxingCodexModel(source) && client == "responses":
		return ZTAPIProviderOpenAI, true
	case types.IsZTAPIQianxingClaudeModel(source) && client == "messages":
		return ZTAPIProviderAnthropic, true
	default:
		return "", false
	}
}

func (e ZTAPIWorkbenchExecution) AllowsQianxingResponsesControls(public string) bool {
	family, ok := approvedQianxingWorkbenchRoute(public, e.PinnedChannelID, e.PinnedUpstreamOrigin,
		e.ClientProtocol, e.UpstreamProtocol, e.SourceModel, e.UpstreamModel)
	return ok && family == ZTAPIProviderOpenAI && e.Role == "project" && e.ImageProbeBodySHA256 == "" && !e.IsRC39VisionMetering()
}

func (e ZTAPIWorkbenchExecution) usesQianxingNativeMessages() bool {
	r := qianxingWorkbenchReceipts[e.SourceModel]
	family, ok := approvedQianxingWorkbenchRoute(r.public, e.PinnedChannelID, e.PinnedUpstreamOrigin,
		e.ClientProtocol, e.UpstreamProtocol, e.SourceModel, e.UpstreamModel)
	return ok && family == ZTAPIProviderAnthropic
}
