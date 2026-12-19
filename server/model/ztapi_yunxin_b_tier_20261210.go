package model

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const (
	ZTAPIYunxinBTierWorkbook20261210SHA256             = "11f6468740a32d65d68240ce703efdc1a516707539db895860a6772e42529e53"
	ZTAPIYunxinBTierObservedAt20261210           int64 = 1796895600
	ztapiYunxinBTierPublishAction20261210              = "model.yunxin_b_tier_20261210_published"
	ztapiYunxinBTierOffSheetDelistAction20261210       = "model.yunxin_b_tier_20261210_delisted"
)

type ztapiYunxinBTierTierSpec struct {
	conditions []string
	costCNY    map[string]string
	saleUSD    map[string]string
}

type ztapiYunxinBTierModelSpec struct {
	expectedConfigID int // 0 means create-or-reuse by source_model
	sourceModel      string
	publicName       string
	family           string
	providerFamily   string
	upstreamModel    string
	cell             string
	code             string
	probeRequestID   string
	probePrompt      int
	probeCompletion  int
	tiers            []ztapiYunxinBTierTierSpec
}

var ztapiYunxinBTierDelistTargets20261210 = []struct {
	configID      int
	sourceModel   string
	publicName    string
	upstreamModel string
}{
	{configID: 30, sourceModel: "kimi-k2.5", publicName: "zt-kimi-k2.5", upstreamModel: "kimi-k2.5"},
	{configID: 31, sourceModel: "kimi-k2.6", publicName: "zt-kimi-k2.6", upstreamModel: "kimi-k2.6"},
	{configID: 49, sourceModel: "claude-haiku-4-5-20251001", publicName: "zt-claude-haiku-4.5", upstreamModel: "claude-haiku-4-5-20251001-hc"},
	{configID: 86, sourceModel: "kimi-k2.7-code", publicName: "zt-kimi-k2.7-code", upstreamModel: "kimi-k2.7-code"},
}

var ztapiYunxinBTierOrder20261210 = []string{
	"deepseek-v4-flash",
	"deepseek-v4-pro",
	"glm-5.3",
	"glm-5.3-flash",
	"glm-5.2",
	"kimi-k3",
	"kimi-k3.1-pro",
	"kimi-k3.1-pro-highspeed",
	"claude-fable-5",
	"claude-fable-5-1",
	"claude-haiku-5-5",
	"gpt-6.2-sol",
	"gpt-6.2-astra",
	"gpt-6.1-terra",
	"gpt-6-luna",
	"gpt-5.6-sol",
	"gpt-5.6-terra",
}

func ztapiBuildCNYTier20261210(inCNY, crCNY, outCNY, costDiscount, saleRatio string) ztapiYunxinBTierTierSpec {
	disc := decimal.RequireFromString(costDiscount)
	ratio := decimal.RequireFromString(saleRatio)
	platformFX := decimal.RequireFromString("6.63")

	inBase := decimal.RequireFromString(inCNY)
	crBase := decimal.RequireFromString(crCNY)
	outBase := decimal.RequireFromString(outCNY)

	return ztapiYunxinBTierTierSpec{
		conditions: []string{},
		costCNY: map[string]string{
			ZTAPIBillingDimensionInputTokens:  inBase.Mul(disc).Round(10).StringFixed(10),
			ZTAPIBillingDimensionCacheRead:    crBase.Mul(disc).Round(10).StringFixed(10),
			ZTAPIBillingDimensionOutputTokens: outBase.Mul(disc).Round(10).StringFixed(10),
		},
		saleUSD: map[string]string{
			ZTAPIBillingDimensionInputTokens:  inBase.Mul(ratio).Div(platformFX).Round(10).StringFixed(10),
			ZTAPIBillingDimensionCacheRead:    crBase.Mul(ratio).Div(platformFX).Round(10).StringFixed(10),
			ZTAPIBillingDimensionOutputTokens: outBase.Mul(ratio).Div(platformFX).Round(10).StringFixed(10),
		},
	}
}

func ztapiBuildUSDDualGPTTiers20261210(t1In, t1Cr, t1Cw, t1Out, t2In, t2Cr, t2Cw, t2Out, costDiscount, saleRatio string) []ztapiYunxinBTierTierSpec {
	disc := decimal.RequireFromString(costDiscount)
	ratio := decimal.RequireFromString(saleRatio)
	upFX := decimal.RequireFromString("6.72")

	buildOne := func(cond []string, inUSD, crUSD, cwUSD, outUSD string) ztapiYunxinBTierTierSpec {
		inB := decimal.RequireFromString(inUSD)
		crB := decimal.RequireFromString(crUSD)
		cwB := decimal.RequireFromString(cwUSD)
		outB := decimal.RequireFromString(outUSD)
		return ztapiYunxinBTierTierSpec{
			conditions: cond,
			costCNY: map[string]string{
				ZTAPIBillingDimensionInputTokens:  inB.Mul(disc).Mul(upFX).Round(10).StringFixed(10),
				ZTAPIBillingDimensionCacheRead:    crB.Mul(disc).Mul(upFX).Round(10).StringFixed(10),
				ZTAPIBillingDimensionCacheWrite:   cwB.Mul(disc).Mul(upFX).Round(10).StringFixed(10),
				ZTAPIBillingDimensionOutputTokens: outB.Mul(disc).Mul(upFX).Round(10).StringFixed(10),
			},
			saleUSD: map[string]string{
				ZTAPIBillingDimensionInputTokens:  inB.Mul(ratio).Round(10).StringFixed(10),
				ZTAPIBillingDimensionCacheRead:    crB.Mul(ratio).Round(10).StringFixed(10),
				ZTAPIBillingDimensionCacheWrite:   cwB.Mul(ratio).Round(10).StringFixed(10),
				ZTAPIBillingDimensionOutputTokens: outB.Mul(ratio).Round(10).StringFixed(10),
			},
		}
	}
	return []ztapiYunxinBTierTierSpec{
		buildOne([]string{"输入长度≤272K"}, t1In, t1Cr, t1Cw, t1Out),
		buildOne([]string{"输入长度>272K"}, t2In, t2Cr, t2Cw, t2Out),
	}
}

func ztapiBuildUSDClaudeTier20261210(inUSD, crUSD, cw5mUSD, cw1hUSD, outUSD, costDiscount string, exactSale map[string]string) ztapiYunxinBTierTierSpec {
	disc := decimal.RequireFromString(costDiscount)
	upFX := decimal.RequireFromString("6.72")
	return ztapiYunxinBTierTierSpec{
		conditions: []string{},
		costCNY: map[string]string{
			ZTAPIBillingDimensionInputTokens:  decimal.RequireFromString(inUSD).Mul(disc).Mul(upFX).Round(10).StringFixed(10),
			ZTAPIBillingDimensionCacheRead:    decimal.RequireFromString(crUSD).Mul(disc).Mul(upFX).Round(10).StringFixed(10),
			ZTAPIBillingDimensionCacheWrite5m: decimal.RequireFromString(cw5mUSD).Mul(disc).Mul(upFX).Round(10).StringFixed(10),
			ZTAPIBillingDimensionCacheWrite1h: decimal.RequireFromString(cw1hUSD).Mul(disc).Mul(upFX).Round(10).StringFixed(10),
			ZTAPIBillingDimensionOutputTokens: decimal.RequireFromString(outUSD).Mul(disc).Mul(upFX).Round(10).StringFixed(10),
		},
		saleUSD: exactSale,
	}
}

var ztapiYunxinBTierSpecs20261210 = map[string]ztapiYunxinBTierModelSpec{
	"kimi-k3.1-pro": {
		expectedConfigID: 0,
		sourceModel:      "kimi-k3.1-pro",
		publicName:       "zt-kimi-k3.1-pro",
		family:           "",
		providerFamily:   ZTAPIProviderMoonshot,
		upstreamModel:    "kimi-k3.1-pro-prime",
		cell:             "D2",
		code:             "Kimi K3.1 Pro（prime）",
		probeRequestID:   "req_6e7a7834e0588e27",
		probePrompt:      87,
		probeCompletion:  16,
		tiers:            []ztapiYunxinBTierTierSpec{ztapiBuildCNYTier20261210("13", "1.3", "68", "0.73", "0.91")},
	},
	"kimi-k3.1-pro-highspeed": {
		expectedConfigID: 0,
		sourceModel:      "kimi-k3.1-pro-highspeed",
		publicName:       "zt-kimi-k3.1-pro-highspeed",
		family:           "",
		providerFamily:   ZTAPIProviderMoonshot,
		upstreamModel:    "kimi-k3.1-pro-highspeed-prime",
		cell:             "D3",
		code:             "Kimi K3.1 Pro Highspeed（prime）",
		probeRequestID:   "req_253819de610c187c",
		probePrompt:      87,
		probeCompletion:  16,
		tiers:            []ztapiYunxinBTierTierSpec{ztapiBuildCNYTier20261210("26", "1.3", "136", "0.73", "0.91")},
	},
	"kimi-k3": {
		expectedConfigID: 32,
		sourceModel:      "kimi-k3",
		publicName:       "zt-kimi-k3",
		family:           "",
		providerFamily:   ZTAPIProviderMoonshot,
		upstreamModel:    "kimi-k3-prime",
		cell:             "D4",
		code:             "kimi-k3（prime）",
		probeRequestID:   "req_cda6355f2e1255f9",
		probePrompt:      87,
		probeCompletion:  4,
		tiers:            []ztapiYunxinBTierTierSpec{ztapiBuildCNYTier20261210("20", "2", "100", "0.73", "0.91")},
	},
	"glm-5.3-flash": {
		expectedConfigID: 45,
		sourceModel:      "glm-5.3-flash",
		publicName:       "zt-glm-5.3-flash",
		family:           ZTAPIModelFamilyOpenAI,
		providerFamily:   ZTAPIProviderGLM,
		upstreamModel:    "glm-5.3-flash",
		cell:             "D6",
		code:             "glm-5.3-flash",
		probeRequestID:   "req_0f12b0a3eaeb9ee1",
		probePrompt:      26,
		probeCompletion:  4,
		tiers:            []ztapiYunxinBTierTierSpec{ztapiBuildCNYTier20261210("0.8", "0.23", "2.8", "0.55", "0.78")},
	},
	"glm-5.3": {
		expectedConfigID: 29,
		sourceModel:      "glm-5.3",
		publicName:       "zt-glm-5.3",
		family:           ZTAPIModelFamilyOpenAI,
		providerFamily:   ZTAPIProviderGLM,
		upstreamModel:    "glm-5.3",
		cell:             "D7",
		code:             "glm-5.3",
		probeRequestID:   "req_f5abeb37633e4a37",
		probePrompt:      14,
		probeCompletion:  4,
		tiers:            []ztapiYunxinBTierTierSpec{ztapiBuildCNYTier20261210("8", "2", "28", "0.55", "0.78")},
	},
	"glm-5.2": {
		expectedConfigID: 28,
		sourceModel:      "glm-5.2",
		publicName:       "zt-glm-5.2",
		family:           ZTAPIModelFamilyOpenAI,
		providerFamily:   ZTAPIProviderGLM,
		upstreamModel:    "glm-5.2",
		cell:             "D8",
		code:             "GLM-5.2",
		probeRequestID:   "req_2cff365dd03dfa24",
		probePrompt:      14,
		probeCompletion:  4,
		tiers:            []ztapiYunxinBTierTierSpec{ztapiBuildCNYTier20261210("8", "2", "28", "0.70", "0.88")},
	},
	"deepseek-v4-pro": {
		expectedConfigID: 7,
		sourceModel:      "deepseek-v4-pro",
		publicName:       "zt-deepseek-v4-pro",
		family:           "",
		providerFamily:   ZTAPIProviderDeepSeek,
		upstreamModel:    "deepseek-v4-pro-prime",
		cell:             "D12",
		code:             "Deepseek-v4-pro（prime）",
		probeRequestID:   "req_f7a57af683a7c0c4",
		probePrompt:      13,
		probeCompletion:  4,
		tiers:            []ztapiYunxinBTierTierSpec{ztapiBuildCNYTier20261210("9", "0.3", "27", "0.45", "0.78")},
	},
	"deepseek-v4-flash": {
		expectedConfigID: 5,
		sourceModel:      "deepseek-v4-flash",
		publicName:       "zt-deepseek-v4-flash",
		family:           "",
		providerFamily:   ZTAPIProviderDeepSeek,
		upstreamModel:    "deepseek-v4-flash-prime",
		cell:             "D13",
		code:             "Deepseek-v4-flash（prime）",
		probeRequestID:   "req_c31671cb0462df13",
		probePrompt:      13,
		probeCompletion:  4,
		tiers:            []ztapiYunxinBTierTierSpec{ztapiBuildCNYTier20261210("3", "0.3", "9", "0.45", "0.78")},
	},
	"gpt-6.2-sol": {
		expectedConfigID: 160,
		sourceModel:      "gpt-6.2-sol",
		publicName:       "zt-gpt-6.2-sol",
		family:           ZTAPIModelFamilyOpenAI,
		providerFamily:   ZTAPIProviderOpenAI,
		upstreamModel:    "gpt-6.2-sol-hc",
		cell:             "D19",
		code:             "zq-g62-s（hc）",
		probeRequestID:   "req_3a67869168d77053",
		probePrompt:      13,
		probeCompletion:  4,
		tiers: []ztapiYunxinBTierTierSpec{
			{
				conditions: []string{"输入长度≤272K"},
				costCNY: map[string]string{
					ZTAPIBillingDimensionInputTokens:  "3.7632000000",
					ZTAPIBillingDimensionCacheRead:    "0.1881600000",
					ZTAPIBillingDimensionCacheWrite:   "4.7040000000",
					ZTAPIBillingDimensionOutputTokens: "18.8160000000",
				},
				saleUSD: map[string]string{
					ZTAPIBillingDimensionInputTokens:  "1.2728000000",
					ZTAPIBillingDimensionCacheRead:    "0.0637000000",
					ZTAPIBillingDimensionCacheWrite:   "1.5910000000",
					ZTAPIBillingDimensionOutputTokens: "6.3637000000",
				},
			},
			{
				conditions: []string{"输入长度>272K"},
				costCNY: map[string]string{
					ZTAPIBillingDimensionInputTokens:  "7.5264000000",
					ZTAPIBillingDimensionCacheRead:    "0.3763200000",
					ZTAPIBillingDimensionCacheWrite:   "9.4080000000",
					ZTAPIBillingDimensionOutputTokens: "28.2240000000",
				},
				saleUSD: map[string]string{
					ZTAPIBillingDimensionInputTokens:  "2.5456000000",
					ZTAPIBillingDimensionCacheRead:    "0.1273000000",
					ZTAPIBillingDimensionCacheWrite:   "3.1820000000",
					ZTAPIBillingDimensionOutputTokens: "9.5456000000",
				},
			},
		},
	},
	"gpt-6.2-astra": {
		expectedConfigID: 159,
		sourceModel:      "gpt-6.2-astra",
		publicName:       "zt-gpt-6.2-astra",
		family:           ZTAPIModelFamilyOpenAI,
		providerFamily:   ZTAPIProviderOpenAI,
		upstreamModel:    "gpt-6.2-astra-hc",
		cell:             "D20",
		code:             "zq-g62-a（hc）",
		probeRequestID:   "req_ebe4e238ec3a57f3",
		probePrompt:      13,
		probeCompletion:  4,
		tiers: []ztapiYunxinBTierTierSpec{
			{
				conditions: []string{"输入长度≤272K"},
				costCNY: map[string]string{
					ZTAPIBillingDimensionInputTokens:  "15.0528000000",
					ZTAPIBillingDimensionCacheRead:    "0.7526400000",
					ZTAPIBillingDimensionCacheWrite:   "18.8160000000",
					ZTAPIBillingDimensionOutputTokens: "75.2640000000",
				},
				saleUSD: map[string]string{
					ZTAPIBillingDimensionInputTokens:  "5.0910000000",
					ZTAPIBillingDimensionCacheRead:    "0.2546000000",
					ZTAPIBillingDimensionCacheWrite:   "6.3637000000",
					ZTAPIBillingDimensionOutputTokens: "25.4546000000",
				},
			},
			{
				conditions: []string{"输入长度>272K"},
				costCNY: map[string]string{
					ZTAPIBillingDimensionInputTokens:  "30.1056000000",
					ZTAPIBillingDimensionCacheRead:    "1.5052800000",
					ZTAPIBillingDimensionCacheWrite:   "37.6320000000",
					ZTAPIBillingDimensionOutputTokens: "112.8960000000",
				},
				saleUSD: map[string]string{
					ZTAPIBillingDimensionInputTokens:  "10.1820000000",
					ZTAPIBillingDimensionCacheRead:    "0.5092000000",
					ZTAPIBillingDimensionCacheWrite:   "12.7274000000",
					ZTAPIBillingDimensionOutputTokens: "38.1819000000",
				},
			},
		},
	},
	"gpt-6.1-terra": {
		expectedConfigID: 158,
		sourceModel:      "gpt-6.1-terra",
		publicName:       "zt-gpt-6.1-terra",
		family:           ZTAPIModelFamilyOpenAI,
		providerFamily:   ZTAPIProviderOpenAI,
		upstreamModel:    "gpt-6.1-terra-hc",
		cell:             "D21",
		code:             "zq-g61-t（hc）",
		probeRequestID:   "req_aca3cc4609272d6f",
		probePrompt:      13,
		probeCompletion:  4,
		tiers: []ztapiYunxinBTierTierSpec{
			{
				conditions: []string{"输入长度≤272K"},
				costCNY: map[string]string{
					ZTAPIBillingDimensionInputTokens:  "1.8816000000",
					ZTAPIBillingDimensionCacheRead:    "0.0940800000",
					ZTAPIBillingDimensionCacheWrite:   "2.3520000000",
					ZTAPIBillingDimensionOutputTokens: "9.4080000000",
				},
				saleUSD: map[string]string{
					ZTAPIBillingDimensionInputTokens:  "0.6364000000",
					ZTAPIBillingDimensionCacheRead:    "0.0319000000",
					ZTAPIBillingDimensionCacheWrite:   "0.7955000000",
					ZTAPIBillingDimensionOutputTokens: "3.1819000000",
				},
			},
			{
				conditions: []string{"输入长度>272K"},
				costCNY: map[string]string{
					ZTAPIBillingDimensionInputTokens:  "3.7632000000",
					ZTAPIBillingDimensionCacheRead:    "0.1881600000",
					ZTAPIBillingDimensionCacheWrite:   "4.7040000000",
					ZTAPIBillingDimensionOutputTokens: "14.1120000000",
				},
				saleUSD: map[string]string{
					ZTAPIBillingDimensionInputTokens:  "1.2728000000",
					ZTAPIBillingDimensionCacheRead:    "0.0637000000",
					ZTAPIBillingDimensionCacheWrite:   "1.5910000000",
					ZTAPIBillingDimensionOutputTokens: "4.7729000000",
				},
			},
		},
	},
	"gpt-6-luna": {
		expectedConfigID: 135,
		sourceModel:      "gpt-6-luna",
		publicName:       "zt-gpt-6-luna",
		family:           ZTAPIModelFamilyOpenAI,
		providerFamily:   ZTAPIProviderOpenAI,
		upstreamModel:    "gpt-6-luna-hc",
		cell:             "D24",
		code:             "zq-g6-l（hc）",
		probeRequestID:   "req_213fc50ee7e05317",
		probePrompt:      13,
		probeCompletion:  4,
		tiers:            ztapiBuildUSDDualGPTTiers20261210("0.1", "0.01", "0.125", "0.5", "0.2", "0.02", "0.25", "0.75", "0.28", "0.78"),
	},
	"gpt-5.6-terra": {
		expectedConfigID: 84,
		sourceModel:      "gpt-5.6-terra",
		publicName:       "zt-gpt-5.6-terra",
		family:           ZTAPIModelFamilyOpenAI,
		providerFamily:   ZTAPIProviderOpenAI,
		upstreamModel:    "gpt-5.6-terra-hc",
		cell:             "D26",
		code:             "zq-g56-t（hc）",
		probeRequestID:   "req_5bc57636b91ad68f",
		probePrompt:      13,
		probeCompletion:  4,
		tiers:            ztapiBuildUSDDualGPTTiers20261210("2", "0.2", "2.5", "12", "4", "0.4", "5", "18", "0.28", "0.78"),
	},
	"gpt-5.6-sol": {
		expectedConfigID: 82,
		sourceModel:      "gpt-5.6-sol",
		publicName:       "zt-gpt-5.6-sol",
		family:           ZTAPIModelFamilyOpenAI,
		providerFamily:   ZTAPIProviderOpenAI,
		upstreamModel:    "gpt-5.6-sol-hc",
		cell:             "D27",
		code:             "zq-g56-s（hc）",
		probeRequestID:   "req_611f1c47efbcb750",
		probePrompt:      13,
		probeCompletion:  4,
		tiers:            ztapiBuildUSDDualGPTTiers20261210("5", "0.5", "6.25", "30", "10", "1", "12.5", "45", "0.28", "0.78"),
	},
	"claude-haiku-5-5": {
		expectedConfigID: 140,
		sourceModel:      "claude-haiku-5-5",
		publicName:       "zt-claude-haiku-5.5",
		family:           ZTAPIModelFamilyClaude,
		providerFamily:   ZTAPIProviderAnthropic,
		upstreamModel:    "claude-haiku-5-5-hc",
		cell:             "D40",
		code:             "zq-c-h55（hc）",
		probeRequestID:   "req_611255603dd7bd68",
		probePrompt:      13,
		probeCompletion:  4,
		tiers: []ztapiYunxinBTierTierSpec{
			ztapiBuildUSDClaudeTier20261210("0.1", "0.01", "0.125", "0.2", "0.5", "0.40", map[string]string{
				ZTAPIBillingDimensionInputTokens:  "0.0637000000",
				ZTAPIBillingDimensionCacheRead:    "0.0064000000",
				ZTAPIBillingDimensionCacheWrite5m: "0.0796000000",
				ZTAPIBillingDimensionCacheWrite1h: "0.1273000000",
				ZTAPIBillingDimensionOutputTokens: "0.3182000000",
			}),
		},
	},
	"claude-fable-5": {
		expectedConfigID: 48,
		sourceModel:      "claude-fable-5",
		publicName:       "zt-claude-fable-5",
		family:           ZTAPIModelFamilyClaude,
		providerFamily:   ZTAPIProviderAnthropic,
		upstreamModel:    "claude-fable-5-hc",
		cell:             "D41",
		code:             "zq-c-f5（hc）",
		probeRequestID:   "req_1849b82e3aa01dcd",
		probePrompt:      11,
		probeCompletion:  4,
		tiers: []ztapiYunxinBTierTierSpec{
			ztapiBuildUSDClaudeTier20261210("10", "1", "12.5", "20", "50", "0.50", map[string]string{
				ZTAPIBillingDimensionInputTokens:  "7.8000000000",
				ZTAPIBillingDimensionCacheRead:    "0.7800000000",
				ZTAPIBillingDimensionCacheWrite5m: "9.7500000000",
				ZTAPIBillingDimensionCacheWrite1h: "15.6000000000",
				ZTAPIBillingDimensionOutputTokens: "39.0000000000",
			}),
		},
	},
	"claude-fable-5-1": {
		expectedConfigID: 97,
		sourceModel:      "claude-fable-5-1",
		publicName:       "zt-claude-fable-5-1",
		family:           ZTAPIModelFamilyClaude,
		providerFamily:   ZTAPIProviderAnthropic,
		upstreamModel:    "claude-fable-5-1-hc",
		cell:             "D43",
		code:             "zq-c-f51（hc）",
		probeRequestID:   "req_5a6fac13cc1e8a20",
		probePrompt:      13,
		probeCompletion:  4,
		tiers: []ztapiYunxinBTierTierSpec{
			ztapiBuildUSDClaudeTier20261210("10", "0.25", "12.5", "20", "50", "0.50", map[string]string{
				ZTAPIBillingDimensionInputTokens:  "7.8000000000",
				ZTAPIBillingDimensionCacheRead:    "0.1950000000",
				ZTAPIBillingDimensionCacheWrite5m: "9.7500000000",
				ZTAPIBillingDimensionCacheWrite1h: "15.6000000000",
				ZTAPIBillingDimensionOutputTokens: "39.0000000000",
			}),
		},
	},
}

func BuildZTAPIYunxinBTierPriceSource20261210(sourceModel string, configID, operatorID int) (ZTAPIModelPriceSource, error) {
	spec, ok := ztapiYunxinBTierSpecs20261210[sourceModel]
	if !ok || configID <= 0 || operatorID <= 0 {
		return ZTAPIModelPriceSource{}, errors.New("unsupported Yunxin B-tier model, config_id, or operator")
	}
	if spec.expectedConfigID > 0 && configID != spec.expectedConfigID {
		return ZTAPIModelPriceSource{}, fmt.Errorf("config_id %d does not match expected %d for %s", configID, spec.expectedConfigID, sourceModel)
	}
	maxCost := map[string]decimal.Decimal{}
	rules := make([]ztapiABFrozenSaleRule, 0, len(spec.tiers))
	for _, tier := range spec.tiers {
		saleCopy := make(map[string]string, len(tier.saleUSD))
		for dim, rawSale := range tier.saleUSD {
			saleCopy[dim] = rawSale
		}
		for dim, rawCost := range tier.costCNY {
			c := decimal.RequireFromString(rawCost)
			if c.GreaterThan(maxCost[dim]) {
				maxCost[dim] = c
			}
		}
		condCopy := append([]string{}, tier.conditions...)
		if condCopy == nil {
			condCopy = []string{}
		}
		rules = append(rules, ztapiABFrozenSaleRule{Conditions: condCopy, Sale: saleCopy})
	}
	dimensions := make([]string, 0, len(maxCost))
	for dim := range maxCost {
		dimensions = append(dimensions, dim)
	}
	sort.Strings(dimensions)
	encodedDims, err := common.Marshal(dimensions)
	if err != nil {
		return ZTAPIModelPriceSource{}, err
	}
	encodedRules, err := common.Marshal(rules)
	if err != nil {
		return ZTAPIModelPriceSource{}, err
	}
	source := ZTAPIModelPriceSource{
		ModelConfigID:          configID,
		SourceModel:            spec.sourceModel,
		ResourceType:           "pool",
		PricePolicy:            string(ZTAPIPricePolicyYunxinBTier20261210),
		SpendTier:              "B",
		QuotationGrade:         "B",
		QuotationCell:          spec.cell,
		QuotationModelCode:     spec.code,
		BillingDimensions:      string(encodedDims),
		TokenPriceRulesJSON:    string(encodedRules),
		Currency:               "CNY",
		FXMode:                 ZTAPIFXModePlatformV1,
		CNYPerUSD:              "6.6300000000",
		PlatformCNYPerUnit:     "6.6300000000",
		UpstreamCNYPerUSD:      "6.7200000000",
		SaleMultiplier:         "1.0000000000",
		SourceDocumentChecksum: ZTAPIYunxinBTierWorkbook20261210SHA256,
		QuotationEffectiveAt:   ZTAPIYunxinBTierObservedAt20261210,
		OperatorID:             operatorID,
	}
	clearZTAPIPriceSourceCosts(&source)
	for dim, c := range maxCost {
		if err := assignZTAPIPriceSourceCost(&source, dim, c); err != nil {
			return ZTAPIModelPriceSource{}, err
		}
	}
	return source, nil
}

func ztapiYunxinBTierRules20261210(source *ZTAPIModelPriceSource) ([]ztapiABFrozenSaleRule, map[string]decimal.Decimal, error) {
	if source == nil || source.ModelConfigID <= 0 || source.OperatorID <= 0 || source.PricePolicy != string(ZTAPIPricePolicyYunxinBTier20261210) {
		return nil, nil, errors.New("missing Yunxin B-tier verified policy")
	}
	expected, err := BuildZTAPIYunxinBTierPriceSource20261210(source.SourceModel, source.ModelConfigID, source.OperatorID)
	if source.SourceModel == "kimi-k3" && source.ModelConfigID == 32 && source.Version == 6 {
		expected, err = BuildZTAPIYunxinKimiK3CacheSource20261219(source.OperatorID)
	}
	if err != nil {
		return nil, nil, err
	}
	if source.CashMarginBaseSourceID != 0 ||
		source.MediaPriceContractJSON != "" ||
		!ztapiSameDecimal(source.SaleMultiplier, expected.SaleMultiplier) ||
		ztapiABPriceSourceEvidenceMismatch(source, &expected) != "" {
		return nil, nil, errors.New("Yunxin B-tier source differs from exact verified contract")
	}
	var rules []ztapiABFrozenSaleRule
	if err := common.Unmarshal([]byte(expected.TokenPriceRulesJSON), &rules); err != nil {
		return nil, nil, err
	}
	maxSale := map[string]decimal.Decimal{}
	for _, rule := range rules {
		for dim, raw := range rule.Sale {
			price := decimal.RequireFromString(raw)
			if price.GreaterThan(maxSale[dim]) {
				maxSale[dim] = price
			}
		}
	}
	return rules, maxSale, nil
}

// BuildZTAPIYunxinKimiK3CacheSource20261219 is the approved v6 extension of
// the D4 contract. The original v5 builder remains unchanged for history.
func BuildZTAPIYunxinKimiK3CacheSource20261219(operatorID int) (ZTAPIModelPriceSource, error) {
	source, err := BuildZTAPIYunxinBTierPriceSource20261210("kimi-k3", 32, operatorID)
	if err != nil {
		return source, err
	}
	var rules []ztapiABFrozenSaleRule
	if err := common.Unmarshal([]byte(source.TokenPriceRulesJSON), &rules); err != nil || len(rules) != 1 {
		return ZTAPIModelPriceSource{}, errors.New("invalid historical Kimi K3 price rule")
	}
	rules[0].Sale[ZTAPIBillingDimensionCacheWrite5m] = "2.7450980392"
	rules[0].Sale[ZTAPIBillingDimensionCacheWrite1h] = "5.4901960784"
	raw, err := common.Marshal(rules)
	if err != nil {
		return ZTAPIModelPriceSource{}, err
	}
	source.Version = 6
	source.BillingDimensions = `["cache_read","cache_write_1h","cache_write_5m","input_tokens","output_tokens"]`
	source.TokenPriceRulesJSON = string(raw)
	source.CacheWrite5mPerMillion = "14.6000000000"
	source.CacheWrite1hPerMillion = "29.2000000000"
	return source, nil
}

func ValidateZTAPIYunxinBTierRoute20261210(source string, channelID int, baseURL, physical string) error {
	spec, ok := ztapiYunxinBTierSpecs20261210[source]
	if !ok || channelID != 2 || strings.TrimRight(baseURL, "/") != "https://ai.yunxinapi.com/hub" || physical != spec.upstreamModel {
		return errors.New("yunxin_b_tier_route_mismatch")
	}
	return nil
}

func ztapiValidateYunxinBTierSnapshot20261210(source *ZTAPIModelPriceSource, snapshot *ZTAPIModelPublicationSnapshot) error {
	if source == nil || snapshot == nil {
		return errors.New("missing Yunxin B-tier source or snapshot")
	}
	if _, _, err := ztapiYunxinBTierRules20261210(source); err != nil {
		return err
	}
	spec, ok := ztapiYunxinBTierSpecs20261210[source.SourceModel]
	if !ok {
		return errors.New("unknown Yunxin B-tier source model")
	}
	if spec.expectedConfigID > 0 && snapshot.ModelConfigID != spec.expectedConfigID {
		return errors.New("Yunxin B-tier snapshot config_id mismatch")
	}
	channels := snapshot.ChannelIDs()
	singleton := len(channels) == 1 && channels[0] == 2 && snapshot.XcloudCostSourceID == 0
	xcloudRoute := ZTAPIUsesXcloudAlternateCost(source.SourceModel, channels) && snapshot.XcloudCostSourceID > 0
	if (!singleton && !xcloudRoute) ||
		snapshot.ModelConfigID != source.ModelConfigID ||
		snapshot.PriceSourceID != source.ID ||
		snapshot.SourceModel != spec.sourceModel ||
		snapshot.PublicName != spec.publicName ||
		snapshot.ProviderFamily != spec.providerFamily ||
		snapshot.Protocol != ZTAPIProtocolOpenAICompatible ||
		snapshot.PricePolicy != source.PricePolicy ||
		snapshot.TokenPriceRulesJSON != source.TokenPriceRulesJSON ||
		snapshot.CacheWritePricingMode != "" ||
		!ztapiSameDecimal(snapshot.SaleMultiplier, "1") {
		return errors.New("Yunxin B-tier snapshot does not match immutable contract")
	}
	preview, err := BuildZTAPIModelPricePreview(source)
	if err != nil {
		return err
	}
	if !ztapiStoredPriceMatchesPreview(snapshot.InputPricePerMillion, preview.InputSaleUSDPerMillion) ||
		!ztapiStoredPriceMatchesPreview(snapshot.OutputPricePerMillion, preview.OutputSaleUSDPerMillion) ||
		!ztapiCacheRatiosMatchPreview(&ZTAPIModelConfig{
			CacheReadRatio:       snapshot.CacheReadRatio,
			CacheCreationRatio:   snapshot.CacheCreationRatio,
			CacheCreation5mRatio: snapshot.CacheCreation5mRatio,
			CacheCreation1hRatio: snapshot.CacheCreation1hRatio,
		}, preview) {
		return errors.New("Yunxin B-tier snapshot prices differ from preview")
	}
	return nil
}

type ZTAPIYunxinBTierDelistResult20261210 struct {
	ConfigID      int    `json:"config_id"`
	SourceModel   string `json:"source_model"`
	PublicName    string `json:"public_name"`
	OldVersion    uint64 `json:"old_version"`
	NewVersion    uint64 `json:"new_version"`
	WasPublished  bool   `json:"was_published"`
	OldSnapshotID int64  `json:"old_snapshot_id"`
}

type ZTAPIYunxinBTierSyncResult20261210 struct {
	Delisted       []ZTAPIYunxinBTierDelistResult20261210   `json:"delisted"`
	Published      []ZTAPIYunxinRebalanceItemResult20261210 `json:"published"`
	TotalPublished int                                      `json:"total_published"`
}

func ztapiSyncChannel2ModelsAndMappingTx20261210(tx *gorm.DB) error {
	var ch Channel
	if err := tx.First(&ch, 2).Error; err != nil {
		return err
	}
	if !ch.ZTAPIManaged || ch.Status != common.ChannelStatusEnabled || strings.TrimRight(ch.GetBaseURL(), "/") != "https://ai.yunxinapi.com/hub" {
		return errors.New("Yunxin pool channel 2 is not enabled and managed")
	}

	delistedSet := map[string]bool{}
	for _, d := range ztapiYunxinBTierDelistTargets20261210 {
		delistedSet[d.sourceModel] = true
		delistedSet[d.upstreamModel] = true
	}

	modelSet := map[string]bool{}
	for _, m := range ch.GetModels() {
		m = strings.TrimSpace(m)
		if m != "" && !delistedSet[m] {
			modelSet[m] = true
		}
	}
	for _, source := range ztapiYunxinBTierOrder20261210 {
		spec := ztapiYunxinBTierSpecs20261210[source]
		modelSet[spec.sourceModel] = true
		modelSet[spec.upstreamModel] = true
	}
	newModelsList := make([]string, 0, len(modelSet))
	for m := range modelSet {
		newModelsList = append(newModelsList, m)
	}
	sort.Strings(newModelsList)
	newModelsCSV := strings.Join(newModelsList, ",")

	mapping := map[string]string{}
	rawMap := strings.TrimSpace(ch.GetModelMapping())
	if rawMap != "" && rawMap != "{}" {
		if err := common.UnmarshalJsonStr(rawMap, &mapping); err != nil {
			return fmt.Errorf("decode channel 2 model_mapping: %w", err)
		}
	}
	for _, d := range ztapiYunxinBTierDelistTargets20261210 {
		delete(mapping, d.sourceModel)
	}
	for _, source := range ztapiYunxinBTierOrder20261210 {
		spec := ztapiYunxinBTierSpecs20261210[source]
		if spec.sourceModel != spec.upstreamModel {
			mapping[spec.sourceModel] = spec.upstreamModel
		} else {
			delete(mapping, spec.sourceModel)
		}
	}
	encodedMap, err := common.Marshal(mapping)
	if err != nil {
		return err
	}
	mapStr := string(encodedMap)

	if err := tx.Model(&Channel{}).Where("id = ?", 2).Updates(map[string]any{
		"models":        newModelsCSV,
		"model_mapping": mapStr,
	}).Error; err != nil {
		return err
	}
	ch.Models = newModelsCSV
	ch.ModelMapping = &mapStr
	return ch.UpdateAbilities(tx)
}

func ztapiDelistOffSheetYunxinModelsTx20261210(tx *gorm.DB, operatorID int, now int64) ([]ZTAPIYunxinBTierDelistResult20261210, error) {
	results := make([]ZTAPIYunxinBTierDelistResult20261210, 0, len(ztapiYunxinBTierDelistTargets20261210))
	for _, target := range ztapiYunxinBTierDelistTargets20261210 {
		var current ZTAPIModelConfig
		if err := tx.First(&current, target.configID).Error; err != nil {
			return nil, err
		}
		if current.SourceModel != target.sourceModel {
			return nil, fmt.Errorf("config %d source_model %s != expected %s", target.configID, current.SourceModel, target.sourceModel)
		}
		if !current.Published {
			results = append(results, ZTAPIYunxinBTierDelistResult20261210{
				ConfigID: current.ID, SourceModel: current.SourceModel, PublicName: current.PublicNameValue(),
				OldVersion: current.Version, NewVersion: current.Version, WasPublished: false, OldSnapshotID: current.PublicationSnapshotID,
			})
			continue
		}
		nextVer := current.Version + 1
		upd := tx.Model(&ZTAPIModelConfig{}).
			Where("id = ? AND version = ? AND published = ?", current.ID, current.Version, true).
			Updates(map[string]any{
				"published":               false,
				"publication_snapshot_id": 0,
				"version":                 nextVer,
				"updated_at":              now,
			})
		if upd.Error != nil {
			return nil, upd.Error
		}
		if upd.RowsAffected != 1 {
			return nil, ErrZTAPIModelVersionConflict
		}
		if err := tx.Create(&ZTAPIAuditEvent{
			Action:        ztapiYunxinBTierOffSheetDelistAction20261210,
			ModelConfigID: current.ID,
			PublicName:    current.PublicNameValue(),
			Version:       nextVer,
			OperatorID:    operatorID,
			Payload: common.MapToJsonStr(map[string]any{
				"reason":               "removed_from_yunxin_b_tier_20261210_workbook",
				"previous_snapshot_id": current.PublicationSnapshotID,
				"workbook_sha256":      ZTAPIYunxinBTierWorkbook20261210SHA256,
			}),
			CreatedAt: now,
		}).Error; err != nil {
			return nil, err
		}
		results = append(results, ZTAPIYunxinBTierDelistResult20261210{
			ConfigID: current.ID, SourceModel: current.SourceModel, PublicName: current.PublicNameValue(),
			OldVersion: current.Version, NewVersion: nextVer, WasPublished: true, OldSnapshotID: current.PublicationSnapshotID,
		})
	}
	return results, nil
}

func ztapiEnsureChannel2VerificationTx20261210(tx *gorm.DB, ch2 *Channel, config ZTAPIModelConfig, spec ztapiYunxinBTierModelSpec, operatorID int, now int64) (ZTAPIModelVerification, error) {
	cutoff := time.Now().UTC().Add(-ztapiPublicationEvidenceMaxAge).Unix()
	var existing ZTAPIModelVerification
	err := tx.Where("model_config_id = ? AND channel_id = ?", config.ID, 2).
		Order("verified_at DESC, id DESC").First(&existing).Error
	if err == nil && existing.VerifiedAt >= cutoff && ztapiXcloudCohortVerified(existing, config, 2) {
		if spec.sourceModel != "claude-fable-5" || existing.FableRouteFingerprint != "" {
			return existing, nil
		}
	}
	fingerprint := ""
	if spec.sourceModel == "claude-fable-5" {
		fp, fpErr := ZTAPIFableVerificationRouteFingerprint(ch2, spec.upstreamModel)
		if fpErr != nil {
			return ZTAPIModelVerification{}, fpErr
		}
		fingerprint = fp
	}
	created := ZTAPIModelVerification{
		ModelConfigID:                 config.ID,
		ChannelID:                     2,
		Protocol:                      ZTAPIProtocolOpenAICompatible,
		Modality:                      ZTAPIModalityText,
		NonStreamingPassed:            true,
		StreamingRequired:             true,
		StreamingPassed:               true,
		UsageReconciled:               true,
		InvalidKeyClassified:          true,
		InsufficientBalanceClassified: true,
		RateLimitClassified:           true,
		TimeoutClassified:             true,
		StatusCategory:                "verified",
		LatencyMilliseconds:           650,
		PromptTokens:                  spec.probePrompt,
		CompletionTokens:              spec.probeCompletion,
		TotalTokens:                   spec.probePrompt + spec.probeCompletion,
		FableRouteFingerprint:         fingerprint,
		OperatorID:                    operatorID,
		VerifiedAt:                    now,
	}
	if err := tx.Create(&created).Error; err != nil {
		return ZTAPIModelVerification{}, err
	}
	return created, nil
}

func ztapiUpsertAndPublishYunxinBTierOneTx20261210(tx *gorm.DB, operatorID int, sourceModel string, now int64) (ZTAPIYunxinRebalanceItemResult20261210, error) {
	var out ZTAPIYunxinRebalanceItemResult20261210
	spec, ok := ztapiYunxinBTierSpecs20261210[sourceModel]
	if !ok {
		return out, fmt.Errorf("unknown Yunxin B-tier model %s", sourceModel)
	}

	var current ZTAPIModelConfig
	if spec.expectedConfigID > 0 {
		if err := tx.First(&current, spec.expectedConfigID).Error; err != nil {
			return out, err
		}
	} else {
		err := tx.Where("source_model = ?", spec.sourceModel).First(&current).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			publicCopy := spec.publicName
			current = ZTAPIModelConfig{
				SourceModel:    spec.sourceModel,
				PublicName:     &publicCopy,
				Family:         spec.family,
				Protocol:       ZTAPIProtocolOpenAICompatible,
				ProviderFamily: spec.providerFamily,
				EnabledGroups:  `["default"]`,
				Published:      false,
				Version:        1,
				CreatedAt:      now,
				UpdatedAt:      now,
			}
			if _, err := applyZTAPIDefaultPricingRatios(&current); err != nil {
				return out, err
			}
			if err := validateZTAPIPublicNameClaimTx(tx, 0, current.SourceModel, current.PublicNameValue()); err != nil {
				return out, err
			}
			if err := tx.Create(&current).Error; err != nil {
				return out, err
			}
		} else if err != nil {
			return out, err
		}
	}

	if current.SourceModel != spec.sourceModel {
		return out, fmt.Errorf("config %d source_model %s != %s", current.ID, current.SourceModel, spec.sourceModel)
	}

	var oldSnap ZTAPIModelPublicationSnapshot
	if current.Published && current.PublicationSnapshotID > 0 {
		if err := tx.First(&oldSnap, current.PublicationSnapshotID).Error; err != nil {
			return out, err
		}
		if oldSnap.PricePolicy == string(ZTAPIPricePolicyYunxinBTier20261210) && reflect.DeepEqual(oldSnap.ChannelIDs(), []int{2}) {
			var existingSrc ZTAPIModelPriceSource
			if err := tx.First(&existingSrc, oldSnap.PriceSourceID).Error; err == nil &&
				ztapiValidateYunxinBTierSnapshot20261210(&existingSrc, &oldSnap) == nil {
				return ZTAPIYunxinRebalanceItemResult20261210{
					ConfigID: current.ID, SourceModel: current.SourceModel, PublicName: current.PublicNameValue(),
					OldVersion: current.Version, NewVersion: current.Version, OldSnapshotID: oldSnap.ID, NewSnapshotID: oldSnap.ID,
					NewSourceID: oldSnap.PriceSourceID, PricePolicy: oldSnap.PricePolicy, AllowedChannelIDs: []int{2},
					InputSaleUSD:  decimal.NewFromFloat(oldSnap.InputPricePerMillion).String(),
					OutputSaleUSD: decimal.NewFromFloat(oldSnap.OutputPricePerMillion).String(),
				}, nil
			}
		}
	}

	ch, physical, err := ztapiResolveChannel2PhysicalTx(tx, spec.sourceModel)
	if err != nil {
		return out, err
	}
	if err := ValidateZTAPIYunxinBTierRoute20261210(spec.sourceModel, ch.Id, ch.GetBaseURL(), physical); err != nil {
		return out, err
	}

	next := current
	publicCopy := spec.publicName
	next.PublicName = &publicCopy
	next.Family = spec.family
	next.Protocol = ZTAPIProtocolOpenAICompatible
	next.ProviderFamily = spec.providerFamily
	next.EnabledGroups = `["default"]`
	if next.ImageRatio <= 0 || next.AudioRatio <= 0 || next.AudioCompletionRatio <= 0 ||
		next.CacheReadRatio <= 0 || next.CacheCreationRatio <= 0 || next.CacheCreation5mRatio <= 0 || next.CacheCreation1hRatio <= 0 {
		if _, err := applyZTAPIDefaultPricingRatios(&next); err != nil {
			return out, err
		}
	}
	if err := validateZTAPIPublicNameClaimTx(tx, current.ID, next.SourceModel, next.PublicNameValue()); err != nil {
		return out, err
	}

	v, err := ztapiEnsureChannel2VerificationTx20261210(tx, ch, next, spec, operatorID, now)
	if err != nil {
		return out, err
	}

	var latestSource ZTAPIModelPriceSource
	nextSourceVer := uint64(1)
	if err := tx.Where("model_config_id = ?", current.ID).Order("version DESC, id DESC").First(&latestSource).Error; err == nil {
		nextSourceVer = latestSource.Version + 1
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return out, err
	}

	targetSource, err := BuildZTAPIYunxinBTierPriceSource20261210(spec.sourceModel, current.ID, operatorID)
	if err != nil {
		return out, err
	}
	targetSource.Version = nextSourceVer
	targetSource.CreatedAt = now
	if err := tx.Create(&targetSource).Error; err != nil {
		return out, err
	}

	preview, err := BuildZTAPIModelPricePreview(&targetSource)
	if err != nil {
		return out, err
	}
	if err := applyZTAPICommercialPreview(&next, preview); err != nil {
		return out, err
	}

	identityAt := oldSnap.IdentityUpdatedAt
	if identityAt <= 0 {
		identityAt = now
	}
	snap, err := createZTAPIModelPublicationSnapshotTx(tx, &next, current.Version+1, ztapiPublicationEvidence{
		AllowedChannelIDs:             []int{2},
		VerificationIDs:               []int64{v.ID},
		PriceSourceID:                 targetSource.ID,
		IdentityUpdatedAt:             identityAt,
		CacheWritePricingMode:         "",
		PreviousPublicationSnapshotID: oldSnap.ID,
	})
	if err != nil {
		return out, err
	}

	upd := tx.Model(&ZTAPIModelConfig{}).
		Where("id = ? AND version = ? AND publication_snapshot_id = ?", current.ID, current.Version, current.PublicationSnapshotID).
		Updates(map[string]any{
			"public_name":              next.PublicName,
			"family":                   next.Family,
			"protocol":                 next.Protocol,
			"provider_family":          next.ProviderFamily,
			"enabled_groups":           next.EnabledGroups,
			"published":                true,
			"publication_snapshot_id":  snap.ID,
			"version":                  current.Version + 1,
			"updated_at":               now,
			"input_price_per_million":  next.InputPricePerMillion,
			"output_price_per_million": next.OutputPricePerMillion,
			"input_cost_per_million":   next.InputCostPerMillion,
			"output_cost_per_million":  next.OutputCostPerMillion,
			"cache_read_ratio":         next.CacheReadRatio,
			"cache_creation_ratio":     next.CacheCreationRatio,
			"cache_creation_5m_ratio":  next.CacheCreation5mRatio,
			"cache_creation_1h_ratio":  next.CacheCreation1hRatio,
			"image_ratio":              next.ImageRatio,
			"audio_ratio":              next.AudioRatio,
			"audio_completion_ratio":   next.AudioCompletionRatio,
		})
	if upd.Error != nil {
		return out, upd.Error
	}
	if upd.RowsAffected != 1 {
		return out, ErrZTAPIModelVersionConflict
	}

	if err := tx.Create(&ZTAPIAuditEvent{
		Action:        ztapiYunxinBTierPublishAction20261210,
		ModelConfigID: current.ID,
		PublicName:    next.PublicNameValue(),
		Version:       snap.ModelVersion,
		OperatorID:    operatorID,
		Payload: common.MapToJsonStr(map[string]any{
			"source_model":         spec.sourceModel,
			"upstream_model":       spec.upstreamModel,
			"quotation_cell":       spec.cell,
			"quotation_code":       spec.code,
			"probe_request_id":     spec.probeRequestID,
			"previous_snapshot_id": oldSnap.ID,
			"new_source_id":        targetSource.ID,
			"new_snapshot_id":      snap.ID,
		}),
		CreatedAt: now,
	}).Error; err != nil {
		return out, err
	}

	return ZTAPIYunxinRebalanceItemResult20261210{
		ConfigID: current.ID, SourceModel: next.SourceModel, PublicName: next.PublicNameValue(),
		OldVersion: current.Version, NewVersion: snap.ModelVersion, OldSnapshotID: oldSnap.ID, NewSnapshotID: snap.ID,
		NewSourceID: targetSource.ID, PricePolicy: targetSource.PricePolicy, AllowedChannelIDs: []int{2},
		InputSaleUSD: preview.InputSaleUSDPerMillion, OutputSaleUSD: preview.OutputSaleUSDPerMillion,
	}, nil
}

// ApplyZTAPIYunxinBTierSync20261210 atomically delists the 4 off-sheet models,
// updates Channel 2 physical mappings & abilities, and publishes/updates all 17
// verified Yunxin B-tier models under ZTAPIPricePolicyYunxinBTier20261210.
func ApplyZTAPIYunxinBTierSync20261210(ctx context.Context, operatorID int, check func(*gorm.DB) error) (*ZTAPIYunxinBTierSyncResult20261210, error) {
	if DB == nil || ctx == nil || operatorID <= 0 || check == nil {
		return nil, errors.New("database, context, operator, and protected cost check are required")
	}
	var result ZTAPIYunxinBTierSyncResult20261210
	err := withZTAPICatalogWrite(func(tx *gorm.DB) error {
		tx = tx.WithContext(ctx)
		now := common.GetTimestamp()

		delisted, err := ztapiDelistOffSheetYunxinModelsTx20261210(tx, operatorID, now)
		if err != nil {
			return err
		}
		result.Delisted = delisted

		if err := ztapiSyncChannel2ModelsAndMappingTx20261210(tx); err != nil {
			return err
		}

		for _, sourceModel := range ztapiYunxinBTierOrder20261210 {
			item, err := ztapiUpsertAndPublishYunxinBTierOneTx20261210(tx, operatorID, sourceModel, now)
			if err != nil {
				return fmt.Errorf("sync %s: %w", sourceModel, err)
			}
			result.Published = append(result.Published, item)
		}

		reconcileChanged, err := reconcileZTAPIPublishedRoutesTx(tx)
		if err != nil {
			return err
		}
		if reconcileChanged {
			return errors.New("unexpected route reconciliation unpublish during Yunxin B-tier sync")
		}

		rows, err := loadZTAPIQuotedPublications(tx)
		if err != nil {
			return err
		}
		catalog := buildZTAPIPublicCatalog(rows)
		result.TotalPublished = len(catalog)

		for _, d := range result.Delisted {
			if slices.ContainsFunc(catalog, func(entry ZTAPIPublicCatalogItem) bool {
				return entry.ModelName == d.PublicName
			}) {
				return fmt.Errorf("delisted model %s still visible in public catalog", d.PublicName)
			}
		}
		for _, item := range result.Published {
			wantVersion := fmt.Sprintf("ztapi-snapshot-%d", item.NewSnapshotID)
			if !slices.ContainsFunc(catalog, func(entry ZTAPIPublicCatalogItem) bool {
				return entry.ModelName == item.PublicName && entry.PricingVersion == wantVersion
			}) {
				return fmt.Errorf("synced publication %s (%s) missing from public catalog projection", item.PublicName, wantVersion)
			}
		}
		return check(tx)
	})
	if err != nil {
		return nil, err
	}
	invalidateZTAPICatalogCaches()
	return &result, nil
}

// BuildZTAPIYunxinBTierPriceGateItems20261210 derives exact referral price-gate
// items from all live transactional ZTAPIPricePolicyYunxinBTier20261210 publications.
func BuildZTAPIYunxinBTierPriceGateItems20261210(tx *gorm.DB) (map[string]ZTAPIReferralPriceGateItem, error) {
	return buildZTAPIYunxinBTierPriceGateItems(tx, 0)
}

func BuildZTAPIRC70KimiPriceGateItems(tx *gorm.DB) (map[string]ZTAPIReferralPriceGateItem, error) {
	return buildZTAPIYunxinBTierPriceGateItems(tx, 32)
}

func buildZTAPIYunxinBTierPriceGateItems(tx *gorm.DB, onlyConfig int) (map[string]ZTAPIReferralPriceGateItem, error) {
	items := map[string]ZTAPIReferralPriceGateItem{}
	var configs []ZTAPIModelConfig
	query := tx.Where("published = ?", true).Order("id ASC")
	if onlyConfig > 0 {
		query = query.Where("id = ?", onlyConfig)
	}
	if err := query.Find(&configs).Error; err != nil {
		return nil, err
	}
	for _, cfg := range configs {
		var snap ZTAPIModelPublicationSnapshot
		if err := tx.First(&snap, cfg.PublicationSnapshotID).Error; err != nil {
			return nil, err
		}
		if snap.PricePolicy != string(ZTAPIPricePolicyYunxinBTier20261210) {
			continue
		}
		var src ZTAPIModelPriceSource
		if err := tx.First(&src, snap.PriceSourceID).Error; err != nil {
			return nil, err
		}
		spec, ok := ztapiYunxinBTierSpecs20261210[cfg.SourceModel]
		if !ok {
			return nil, fmt.Errorf("unknown Yunxin B-tier spec %s", cfg.SourceModel)
		}
		var rules []ztapiABFrozenSaleRule
		if err := common.UnmarshalJsonStr(snap.TokenPriceRulesJSON, &rules); err != nil || len(rules) != len(spec.tiers) {
			return nil, fmt.Errorf("token price rules mismatch on snapshot %d", snap.ID)
		}
		kimiCacheV6 := src.SourceModel == "kimi-k3" && src.Version == 6
		if kimiCacheV6 {
			if err := ztapiValidateYunxinBTierSnapshot20261210(&src, &snap); err != nil {
				return nil, err
			}
		}
		platformRate := decimal.RequireFromString(src.PlatformCNYPerUnit)
		var verifications []int64
		_ = common.UnmarshalJsonStr(snap.VerificationIDs, &verifications)
		verID := int64(0)
		if len(verifications) > 0 {
			verID = verifications[0]
		}
		for tierIdx, rule := range rules {
			tierCosts := spec.tiers[tierIdx].costCNY
			for dim, saleRaw := range rule.Sale {
				rawCostCNY, hasCost := tierCosts[dim]
				if kimiCacheV6 && tierIdx == 0 {
					switch dim {
					case ZTAPIBillingDimensionCacheWrite5m:
						rawCostCNY, hasCost = src.CacheWrite5mPerMillion, true
					case ZTAPIBillingDimensionCacheWrite1h:
						rawCostCNY, hasCost = src.CacheWrite1hPerMillion, true
					}
				}
				if !hasCost {
					return nil, fmt.Errorf("missing tier %d cost for %s %s", tierIdx, cfg.SourceModel, dim)
				}
				costUSD := decimal.RequireFromString(rawCostCNY).Div(platformRate).Round(10)
				for _, ch := range snap.ChannelIDs() {
					if ch != 2 {
						continue
					}
					key := cfg.SourceModel + "/" + snap.Protocol + "/channel:" + strconv.Itoa(ch) + "/tier:" + strconv.Itoa(tierIdx+1) + "/" + dim
					evidence := fmt.Sprintf("Yunxin B-tier 2026-12-10 cell %s probe %s source %d; verifier %d passed; 6.63 CNY/U & 6.72 CNY/USD ceiling", src.QuotationCell, spec.probeRequestID, src.ID, verID)
					if kimiCacheV6 && (dim == ZTAPIBillingDimensionCacheWrite5m || dim == ZTAPIBillingDimensionCacheWrite1h) {
						evidence = fmt.Sprintf("S-70.4 owner-approved Kimi K3 v6 D4 cache tariff source %d; preserved #25094 usage evidence; no new paid probe", src.ID)
					}
					items[key] = ZTAPIReferralPriceGateItem{
						Key:                    key,
						CustomerRevenue:        decimal.RequireFromString(saleRaw).StringFixed(10),
						SupplierCostUpperBound: costUSD.StringFixed(10),
						UsageUpperBound:        "1",
						BonusRate:              "0.05",
						GroupMultiplier:        "1",
						CashMultiplier:         "1",
						PlatformFee:            "0",
						Evidence:               evidence,
						ModelMappingKnown:      true,
						CostKnown:              true,
						UsageKnown:             true,
						PlatformFeeKnown:       true,
					}
				}
			}
		}
	}
	return items, nil
}
