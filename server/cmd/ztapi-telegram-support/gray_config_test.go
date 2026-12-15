package main

import (
	"testing"

	"github.com/QuantumNous/new-api/support"
)

func TestGrayConfigCannotReusePrimaryOrActivateGlobally(t *testing.T) {
	base := runtimeConfig{Provider: support.ProviderConfig{APIKey: t.Name()}, Bridge: &bridgeConfig{}}
	if err := base.validateGray(); err != nil {
		t.Fatal("legacy configuration must work")
	}
	g := &grayConfig{ChatID: -321, Provider: support.ProviderConfig{ChannelID: 4, Endpoint: "https://www.xcloudtoken.com/v1/messages", Model: "claude-haiku-5-5", Group: "claude-max", Supplier: "xcloud", APIKey: t.Name() + "-dedicated", VisionEnabled: true}}
	base.Gray = g
	if err := base.validateGray(); err != nil {
		t.Fatal("valid canary identity rejected")
	}
	for _, mutate := range []func(*runtimeConfig){
		func(c *runtimeConfig) { c.Gray.ChatID = 0 },
		func(c *runtimeConfig) { c.Gray.ChatID = 321 },
		func(c *runtimeConfig) { c.Bridge = nil },
		func(c *runtimeConfig) { c.Gray.Provider.APIKey = c.Provider.APIKey },
		func(c *runtimeConfig) { c.Gray.Provider.APIKey = "" },
		func(c *runtimeConfig) { c.Gray.Provider.Model = "other" },
		func(c *runtimeConfig) { c.Gray.Provider.Group = "other" },
		func(c *runtimeConfig) { c.Gray.Provider.ChannelID = 8 },
		func(c *runtimeConfig) { c.Gray.Provider.Endpoint = "https://www.xcloudtoken.com/v1/chat/completions" },
		func(c *runtimeConfig) { c.Gray.Provider.Supplier = "other" },
		func(c *runtimeConfig) { c.Gray.Provider.VisionEnabled = false },
	} {
		c := base
		v := *g
		c.Gray = &v
		mutate(&c)
		if c.validateGray() == nil {
			t.Fatal("unsafe gray identity accepted")
		}
	}
}

func TestGrayQianxingAcceptsDedicatedKeyOnBothRoutes(t *testing.T) {
	p := support.ProviderConfig{Supplier: "qianxing", Endpoint: "https://fast.qianxing.pro/v1/responses",
		Model: support.QianxingGPT62Sol, ChannelID: 13, APIKey: "synthetic-dedicated-key-1",
		Group: "codex-\u7a33\u5b9a-\u514d\u8d39fast\u6a21\u5f0f", VisionEnabled: true,
		QuoteEvidence: "qianxing_codex_dedicated_20261215:USD0.20_CNYperU6.63"}
	cfg := runtimeConfig{Provider: p, Gray: &grayConfig{ChatID: -42, Provider: p}, Bridge: &bridgeConfig{}}
	if err := cfg.validateGray(); err != nil {
		t.Fatal(err)
	}
	cfg.Gray.Provider.APIKey = ""
	if cfg.validateGray() == nil {
		t.Fatal("empty dedicated key accepted")
	}
}
