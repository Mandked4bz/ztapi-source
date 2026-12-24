package common

import (
	"strings"

	"github.com/tidwall/gjson"
)

// RC70 vision declarations are pinned to the physically verified public
// identities. In particular, the newly published 6.3 Astra is included.
var ztapiRC70VisionAliases = map[string]string{
	"claude-opus-5-6":   "zt-claude-opus-5.6",
	"claude-sonnet-5-6": "zt-claude-sonnet-5.6",
	"claude-opus-5-5":   "zt-claude-opus-5.5",
	"claude-opus-5":     "zt-claude-opus-5",
	"claude-opus-4-8":   "zt-claude-opus-4.8",
	"claude-opus-4-7":   "zt-claude-opus-4.7",
	"claude-opus-4-6":   "zt-claude-opus-4.6",
	"claude-sonnet-5-5": "zt-claude-sonnet-5.5",
	"claude-sonnet-5":   "zt-claude-sonnet-5",
	"claude-sonnet-4-6": "zt-claude-sonnet-4.6",
	"claude-fable-5":    "zt-claude-fable-5",
	"claude-fable-5-1":  "zt-claude-fable-5-1",
	"claude-fable-5-2":  "zt-claude-fable-5-2",
	"gpt-6.3-astra":     "zt-gpt-6.3-astra",
	"gpt-6.2-sol":       "zt-gpt-6.2-sol",
	"gpt-6.1-terra":     "zt-gpt-6.1-terra",
	"gpt-6.1-sol":       "zt-gpt-6.1-sol",
	"gpt-6-astra":       "zt-gpt-6-astra",
	"gpt-6-sol":         "zt-gpt-6-sol",
	"gpt-5.6-terra":     "zt-gpt-5.6-terra",
	"gpt-5.6-sol":       "zt-gpt-5.6-sol",
}

func ZTAPIRC70SupportsVision(public, source string) bool {
	alias, ok := ztapiRC70VisionAliases[source]
	return ok && alias == public
}

func ZTAPIRC70TextOnlyPublic(public string) bool {
	switch public {
	case "zt-claude-haiku-5.5", "zt-gpt-6-luna", "zt-gpt-6.2-astra", "zt-gpt-5.6-luna",
		"zt-glm-5", "zt-glm-5.1", "zt-glm-5.2", "zt-glm-5.3", "zt-glm-5.3-flash",
		"zt-kimi-k3", "zt-kimi-k3.1-pro", "zt-kimi-k3.1-pro-highspeed",
		"zt-deepseek-v4-flash", "zt-deepseek-v4-pro", "zt-deepseek-v4.1-flash":
		return true
	}
	return false
}

// Only visit message/input content trees, not tool schemas, metadata, or text
// strings that happen to mention image field names. Never decode or fetch media.
func ZTAPIRC70WireHasImage(data []byte) bool {
	root := gjson.ParseBytes(data)
	for _, key := range []string{"messages", "input", "system", "instructions"} {
		if rc70ContentHasImage(root.Get(key), 0) {
			return true
		}
	}
	return false
}

func rc70ContentHasImage(node gjson.Result, depth int) bool {
	if !node.IsArray() && !node.IsObject() {
		return false
	}
	if depth >= 64 {
		return true
	}
	if node.IsArray() {
		found := false
		node.ForEach(func(_, child gjson.Result) bool {
			found = rc70ContentHasImage(child, depth+1)
			return !found
		})
		return found
	}
	switch node.Get("type").String() {
	case "image", "image_url", "input_image":
		return true
	}
	for _, key := range []string{"image_url", "input_image", "image"} {
		if v := node.Get(key); v.Exists() && v.Type != gjson.Null {
			return true
		}
	}
	for _, key := range []string{"media_type", "mime_type", "source.media_type", "source.mime_type", "inline_data.mime_type"} {
		if strings.HasPrefix(strings.ToLower(node.Get(key).String()), "image/") {
			return true
		}
	}
	for _, key := range []string{"file_data", "file.file_data", "file_url"} {
		if strings.HasPrefix(strings.ToLower(node.Get(key).String()), "data:image/") {
			return true
		}
	}
	for _, key := range []string{"content", "output"} {
		if rc70ContentHasImage(node.Get(key), depth+1) {
			return true
		}
	}
	return false
}
