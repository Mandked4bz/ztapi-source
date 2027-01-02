package service

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

const workbenchCacheCheckKey = "ztapi_workbench_cache_check"

func BindZTAPIWorkbenchCacheCheck(c *gin.Context, check func(*relaycommon.ZTAPIPublicationSnapshot) bool) {
	c.Set(workbenchCacheCheckKey, check)
}

func ZTAPIWorkbenchCacheReserveAllowed(c *gin.Context, price *relaycommon.ZTAPIPublicationSnapshot, stage string, body []byte) bool {
	marked, allowed := workbenchCacheWire(c, price, body)
	return allowed && (!marked || stage == "main")
}

// Only the new 5.6 contract changes. Normal wire validation (including
// exact keys, tools and images) still runs after this additional gate.
func workbenchCacheWire(c *gin.Context, price *relaycommon.ZTAPIPublicationSnapshot, body []byte) (marked, allowed bool) {
	if price.PublicName != "zt-claude-opus-5.6" && price.PublicName != "zt-claude-sonnet-5.6" {
		return false, true
	}
	if !bytes.Contains(body, []byte("cache_control")) && !bytes.Contains(body, []byte(`\u`)) {
		return false, true
	}
	var wire struct {
		Model    string          `json:"model"`
		Cache    json.RawMessage `json:"cache_control"`
		System   json.RawMessage `json:"system"`
		Messages []struct {
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
		Tools []struct {
			Cache json.RawMessage `json:"cache_control"`
		} `json:"tools"`
	}
	if common.RejectDuplicateJsonObjectMembers(bytes.NewReader(body)) != nil || common.Unmarshal(body, &wire) != nil ||
		wire.Model != price.PublicName || wire.Cache != nil {
		return false, false
	}
	for _, tool := range wire.Tools {
		if tool.Cache != nil {
			return false, false
		}
	}
	for _, msg := range wire.Messages {
		if len(msg.Content) == 0 || msg.Content[0] != '[' {
			continue
		}
		var parts []struct {
			Cache json.RawMessage `json:"cache_control"`
		}
		if common.Unmarshal(msg.Content, &parts) != nil {
			return false, false
		}
		for _, part := range parts {
			if part.Cache != nil {
				return false, false
			}
		}
	}
	if len(wire.System) == 0 || wire.System[0] != '[' {
		return false, true
	}
	var parts []struct {
		Type  string          `json:"type"`
		Text  string          `json:"text"`
		Cache json.RawMessage `json:"cache_control"`
	}
	if common.Unmarshal(wire.System, &parts) != nil {
		return false, false
	}
	for _, part := range parts {
		if part.Cache == nil {
			continue
		}
		var control map[string]string
		if marked || part.Type != "text" || strings.TrimSpace(part.Text) == "" ||
			common.Unmarshal(part.Cache, &control) != nil || len(control) != 1 || control["type"] != "ephemeral" {
			return true, false
		}
		marked = true
	}
	if !marked {
		return false, true
	}
	value, _ := c.Get(workbenchCacheCheckKey)
	check, _ := value.(func(*relaycommon.ZTAPIPublicationSnapshot) bool)
	return true, check != nil && check(price)
}
