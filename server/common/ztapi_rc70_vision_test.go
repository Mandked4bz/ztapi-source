package common

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestZTAPIRC70WireHasImage(t *testing.T) {
	for _, wire := range []string{
		`{"messages":[{"role":"user","content":[{"type":"image_url","image_url":{"url":"https://example.test/a"}}]}]}`,
		`{"input":[{"type":"input_image","file_id":"file-1"}]}`,
		`{"input":[{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,AA=="}]}]}`,
		`{"messages":[{"role":"user","content":[{"type":"tool_result","content":[{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AA=="}}]}]}]}`,
		`{"input":[{"type":"function_call_output","output":[{"type":"input_image","image_url":"https://example.test/a"}]}]}`,
		`{"input":[{"type":"input_file","file_data":"data:image/webp;base64,AA=="}]}`,
	} {
		require.True(t, ZTAPIRC70WireHasImage([]byte(wire)), wire)
	}
	for _, wire := range []string{
		`{"messages":[{"role":"user","content":"Explain the image_url key"}]}`,
		`{"input":[{"type":"message","content":[{"type":"input_text","text":"input_image"}]}],"tools":[{"type":"function","parameters":{"properties":{"image":{"type":"string"}}}}]}`,
		`{"messages":[{"content":[{"type":"tool_use","input":{"text":"hi","type":"image"}}]}]}`,
		`{"input":[{"type":"input_file","file_data":"data:application/pdf;base64,AA=="}]}`,
	} {
		require.False(t, ZTAPIRC70WireHasImage([]byte(wire)), wire)
	}
}

func TestZTAPIRC70VisionIdentity19(t *testing.T) {
	require.Len(t, ztapiRC70VisionAliases, 19)
	for source, public := range ztapiRC70VisionAliases {
		require.True(t, ZTAPIRC70SupportsVision(public, source))
		require.False(t, ZTAPIRC70TextOnlyPublic(public))
		require.False(t, ZTAPIRC70SupportsVision(public, source+"-other"))
	}
	require.True(t, ZTAPIRC70SupportsVision("zt-gpt-6.3-astra", "gpt-6.3-astra"))
	for _, name := range []string{"zt-claude-haiku-5.5", "zt-gpt-6-luna", "zt-gpt-6.2-astra", "zt-gpt-5.6-luna", "zt-glm-5", "zt-glm-5.1", "zt-glm-5.2", "zt-glm-5.3", "zt-glm-5.3-flash", "zt-kimi-k3", "zt-kimi-k3.1-pro", "zt-kimi-k3.1-pro-highspeed", "zt-deepseek-v4-flash", "zt-deepseek-v4-pro", "zt-deepseek-v4.1-flash"} {
		require.True(t, ZTAPIRC70TextOnlyPublic(name))
	}
}
