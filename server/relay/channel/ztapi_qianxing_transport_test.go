package channel

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestZTAPIQianxingStripsOnlyOutboundControls(t *testing.T) {
	for _, target := range []string{"https://fast.qianxing.pro/v1/responses", "https://qianxing.pro/v1/chat/completions"} {
		t.Run(target, func(t *testing.T) {
			wire := []byte(`{"model":"gpt-6.2-astra","service_tier":"fast","prompt_cache_retention":"24h","prompt_cache_options":{"ttl":"12h"},"metadata":{"service_tier":"priority","prompt_cache_retention":"24h"},"input":"<>&"}`)
			original := sha256.Sum256(wire)
			req, err := http.NewRequest(http.MethodPost, target, strings.NewReader(string(wire)))
			require.NoError(t, err)
			req.Header.Set("Content-Type", "application/json")
			require.True(t, isQianxingTextTransport(req))
			require.Nil(t, stripQianxingOutboundControls(req, true))
			data, err := io.ReadAll(req.Body)
			require.NoError(t, err)
			require.Equal(t, original, sha256.Sum256(wire))
			require.False(t, gjson.GetBytes(data, "service_tier").Exists())
			require.False(t, gjson.GetBytes(data, "prompt_cache_retention").Exists())
			require.False(t, gjson.GetBytes(data, "prompt_cache_options").Exists())
			require.Equal(t, "priority", gjson.GetBytes(data, "metadata.service_tier").String())
			require.Equal(t, "24h", gjson.GetBytes(data, "metadata.prompt_cache_retention").String())
			require.Equal(t, "<>&", gjson.GetBytes(data, "input").String())
			require.Equal(t, int64(len(data)), req.ContentLength)
			replay, err := req.GetBody()
			require.NoError(t, err)
			defer replay.Close()
			again, err := io.ReadAll(replay)
			require.NoError(t, err)
			require.Equal(t, data, again)
		})
	}
}
func build41CustomToolsJSON(t *testing.T, explicitCustomType bool) string {
	t.Helper()
	tools := make([]map[string]any, 41)
	for i := 0; i < 41; i++ {
		item := map[string]any{
			"name":        fmt.Sprintf("mcp__ztapi_tool_%02d", i+1),
			"description": fmt.Sprintf("Workbench local client function %02d", i+1),
			"input_schema": map[string]any{
				"type":       "object",
				"properties": map[string]any{"path": map[string]any{"type": "string"}},
				"required":   []string{"path"},
			},
		}
		if explicitCustomType {
			item["type"] = "custom"
		}
		if i == 40 {
			item["cache_control"] = map[string]any{"type": "ephemeral", "ttl": "5m"}
			item["strict"] = true
		}
		tools[i] = item
	}
	raw, err := json.Marshal(tools)
	require.NoError(t, err)
	return string(raw)
}

func TestZTAPIClaude56ToolFreeProof(t *testing.T) {
	tools41 := build41CustomToolsJSON(t, false)
	tools41Custom := build41CustomToolsJSON(t, true)
	for _, c := range []struct {
		name  string
		extra string
		ok    bool
	}{
		{"no_tools", "", true},
		{"empty_tools", `,"tools":[]`, true},
		{"empty_tools_choice_none", `,"tools":[],"tool_choice":{"type":"none"}`, true},
		{"custom_41_implicit", `,"tools":` + tools41, true},
		{"custom_41_explicit_custom_type", `,"tools":` + tools41Custom, true},
		{"custom_41_choice_auto", `,"tools":` + tools41 + `,"tool_choice":{"type":"auto","disable_parallel_tool_use":false}`, true},
		{"custom_41_choice_any", `,"tools":` + tools41 + `,"tool_choice":{"type":"any","disable_parallel_tool_use":true}`, true},
		{"custom_41_choice_named_tool", `,"tools":` + tools41 + `,"tool_choice":{"type":"tool","name":"mcp__ztapi_tool_01"}`, true},
		{"server_web_search_20250305", `,"tools":[{"type":"web_search_20250305","name":"web_search"}]`, false},
		{"server_web_search_bare", `,"tools":[{"type":"web_search"}]`, false},
		{"server_web_search_mixed_with_custom", `,"tools":[{"name":"mcp__ztapi_tool_01","input_schema":{"type":"object"}},{"type":"web_search_20250305","name":"web_search"}]`, false},
		{"server_web_fetch", `,"tools":[{"type":"web_fetch_20250910","name":"web_fetch"}]`, false},
		{"server_code_execution", `,"tools":[{"type":"code_execution_20250522","name":"code_execution"}]`, false},
		{"server_bash", `,"tools":[{"type":"bash_20250124","name":"bash"}]`, false},
		{"server_text_editor", `,"tools":[{"type":"text_editor_20250728","name":"str_replace_based_edit_tool"}]`, false},
		{"server_computer", `,"tools":[{"type":"computer_20250124","name":"computer"}]`, false},
		{"missing_input_schema", `,"tools":[{"name":"web_search"}]`, false},
		{"non_object_input_schema", `,"tools":[{"name":"lookup","input_schema":"object"}]`, false},
		{"server_max_uses_field", `,"tools":[{"name":"lookup","input_schema":{"type":"object"},"max_uses":2}]`, false},
		{"duplicate_tool_name", `,"tools":[{"name":"lookup","input_schema":{"type":"object"}},{"name":"lookup","input_schema":{"type":"object"}}]`, false},
		{"duplicate_top_tools", `,"tools":[],"tools":[]`, false},
		{"uppercase_tools_key", `,"Tools":[]`, false},
		{"empty_tool_choice", `,"tool_choice":{}`, false},
		{"auto_choice_without_tools", `,"tools":[],"tool_choice":{"type":"auto"}`, false},
		{"undeclared_tool_choice", `,"tools":` + tools41 + `,"tool_choice":{"type":"tool","name":"not_declared"}`, false},
		{"mcp_servers_top_level", `,"mcp_servers":[{"name":"remote","url":"https://example.com/sse"}]`, false},
		{"container_top_level", `,"container":"cntr_123"`, false},
		{"web_search_top_level", `,"web_search":true`, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			wire := []byte(`{"model":"claude-sonnet-5-6","messages":[{"role":"user","content":"hello"}]` + c.extra + "}")
			require.Equal(t, c.ok, qianxingToolFreeWire(wire, "claude-sonnet-5-6"))
		})
	}
}

func TestZTAPIClaude56OutboundAttestationCoversBetaAndRejectsServerTools(t *testing.T) {
	tools41 := build41CustomToolsJSON(t, false)
	makeInfo := func() *relaycommon.RelayInfo {
		return &relaycommon.RelayInfo{
			ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 14},
			ZTAPIPublicationSnapshot: &relaycommon.ZTAPIPublicationSnapshot{
				PublicName:           "zt-claude-opus-5.6",
				SourceModel:          "claude-opus-5-6",
				Modality:             "text",
				QianxingCostSourceID: 1992,
			},
			ZTAPIMetering: &relaycommon.ZTAPIMeteringEvidence{Version: 1},
		}
	}
	for _, target := range []string{"https://fast.qianxing.pro/v1/messages", "https://fast.qianxing.pro/v1/messages?beta=true"} {
		t.Run(target, func(t *testing.T) {
			wire := `{"model":"claude-opus-5-6","max_tokens":4096,"stream":true,"messages":[{"role":"user","content":"inspect workspace"}],"tools":` + tools41 + `}`
			req, err := http.NewRequest(http.MethodPost, target, strings.NewReader(wire))
			require.NoError(t, err)
			req.Header.Set("Content-Type", "application/json")
			require.True(t, isQianxingTextTransport(req))
			info := makeInfo()
			require.Nil(t, stripQianxingOutboundControls(req, true, info))
			require.Len(t, info.ZTAPIMetering.QianxingNoToolsWireSHA256, 64)

			// Explicit server web_search tool must never receive attestation.
			serverWire := `{"model":"claude-opus-5-6","max_tokens":4096,"stream":true,"messages":[{"role":"user","content":"search latest news"}],"tools":[{"type":"web_search_20250305","name":"web_search"}]}`
			reqBad, err := http.NewRequest(http.MethodPost, target, strings.NewReader(serverWire))
			require.NoError(t, err)
			reqBad.Header.Set("Content-Type", "application/json")
			infoBad := makeInfo()
			require.Nil(t, stripQianxingOutboundControls(reqBad, true, infoBad))
			require.Empty(t, infoBad.ZTAPIMetering.QianxingNoToolsWireSHA256)

			// Fast-mode beta header must also withhold attestation.
			reqFast, err := http.NewRequest(http.MethodPost, target, strings.NewReader(wire))
			require.NoError(t, err)
			reqFast.Header.Set("Content-Type", "application/json")
			reqFast.Header.Set("Anthropic-Beta", "fast-mode-2026-01-01")
			infoFast := makeInfo()
			require.Nil(t, stripQianxingOutboundControls(reqFast, true, infoFast))
			require.Empty(t, infoFast.ZTAPIMetering.QianxingNoToolsWireSHA256)
		})
	}
}

func TestZTAPIQianxingRemovesPerPartCacheTTL(t *testing.T) {
	wire := `{"input":[{"role":"developer","content":[{"type":"input_text","text":"<>&","prompt_cache_breakpoint":{"mode":"explicit","ttl":"12h"}}]},{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,abc="}]}],"tools":[{"parameters":{"properties":{"prompt_cache_breakpoint":{"type":"string"}}}}]}`
	req, err := http.NewRequest(http.MethodPost, "https://fast.qianxing.pro/v1/responses", strings.NewReader(wire))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	require.Nil(t, stripQianxingOutboundControls(req, false))
	require.Nil(t, req.GetBody, "the unsafe transport must not retain a rewind factory")
	data, err := io.ReadAll(req.Body)
	require.NoError(t, err)
	require.False(t, gjson.GetBytes(data, "input.0.content.0.prompt_cache_breakpoint").Exists())
	require.Equal(t, "<>&", gjson.GetBytes(data, "input.0.content.0.text").String())
	require.Equal(t, "data:image/png;base64,abc=", gjson.GetBytes(data, "input.1.content.0.image_url").String())
	require.Equal(t, "string", gjson.GetBytes(data, "tools.0.parameters.properties.prompt_cache_breakpoint.type").String())
}

func TestZTAPIQianxingTierFilterFailsClosed(t *testing.T) {
	for _, input := range []string{`{"service_tier":"fast","SERVICE_TIER":"priority"}`, `{"prompt_cache_retention":"24h","PROMPT_CACHE_RETENTION":"in_memory"}`, `{"service_tier":`, `["fast"]`} {
		req, err := http.NewRequest(http.MethodPost, "https://fast.qianxing.pro/v1/responses", strings.NewReader(input))
		require.NoError(t, err)
		req.Header.Set("Content-Type", "application/json")
		apiErr := stripQianxingOutboundControls(req, true)
		require.NotNil(t, apiErr, "%s", input)
		require.Equal(t, http.StatusBadRequest, apiErr.StatusCode)
	}
	for _, target := range []string{"https://fast.qianxing.pro.example.com/v1/responses", "https://fast.qianxing.pro/v1/images/edits", "https://api.openai.com/v1/responses"} {
		req, err := http.NewRequest(http.MethodPost, target, nil)
		require.NoError(t, err)
		require.False(t, isQianxingTextTransport(req))
	}
}
