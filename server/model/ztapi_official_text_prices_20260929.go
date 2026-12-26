package model

import (
	"fmt"

	"github.com/shopspring/decimal"
)

// Frozen first-party prices in USD per million tokens, observed 2026-09-29.
// GPT 5.6 Sol's promotional price must be reviewed before its 2026-11-21 expiry.
type ztapiOfficialTextPrice struct {
	URL   string
	Tiers []map[string]string
}

var ztapiOfficialTextPrices20260929 = map[string]ztapiOfficialTextPrice{
	"gpt-6-astra": {"https://developers.openai.com/api/docs/models/gpt-6-astra", []map[string]string{
		{"input_tokens": "10", "cache_read": "1", "cache_write": "12.5", "output_tokens": "50"},
		{"input_tokens": "20", "cache_read": "2", "cache_write": "25", "output_tokens": "75"},
	}},
	"gpt-5.6-sol": {"https://developers.openai.com/api/docs/models/gpt-5.6-sol", []map[string]string{
		{"input_tokens": "4", "cache_read": "0.4", "cache_write": "5", "output_tokens": "20"},
		{"input_tokens": "8", "cache_read": "0.8", "cache_write": "10", "output_tokens": "30"},
	}},
	"gpt-5.6-terra": {"https://developers.openai.com/api/docs/models/gpt-5.6-terra", []map[string]string{
		{"input_tokens": "2", "cache_read": "0.2", "cache_write": "2.5", "output_tokens": "12"},
		{"input_tokens": "4", "cache_read": "0.4", "cache_write": "5", "output_tokens": "18"},
	}},
	"gpt-5.6-luna": {"https://developers.openai.com/api/docs/models/gpt-5.6-luna", []map[string]string{
		{"input_tokens": "0.2", "cache_read": "0.02", "cache_write": "0.25", "output_tokens": "1.2"},
		{"input_tokens": "0.4", "cache_read": "0.04", "cache_write": "0.5", "output_tokens": "1.8"},
	}},
	"gpt-5.5": {"https://developers.openai.com/api/docs/models/gpt-5.5", []map[string]string{
		{"input_tokens": "5", "cache_read": "0.5", "output_tokens": "30"},
		{"input_tokens": "10", "cache_read": "1", "output_tokens": "45"},
	}},
	"gpt-5.4": {"https://developers.openai.com/api/docs/models/gpt-5.4", []map[string]string{
		{"input_tokens": "2.5", "cache_read": "0.25", "output_tokens": "15"},
		{"input_tokens": "5", "cache_read": "0.5", "output_tokens": "22.5"},
	}},
	"claude-fable-5":            {"https://platform.claude.com/docs/en/about-claude/pricing", []map[string]string{{"input_tokens": "10", "cache_read": "1", "cache_write_5m": "12.5", "cache_write_1h": "20", "output_tokens": "50"}}},
	"claude-opus-5":             {"https://platform.claude.com/docs/en/about-claude/pricing", []map[string]string{{"input_tokens": "5", "cache_read": "0.5", "cache_write_5m": "6.25", "cache_write_1h": "10", "output_tokens": "25"}}},
	"claude-opus-4-8":           {"https://platform.claude.com/docs/en/about-claude/pricing", []map[string]string{{"input_tokens": "5", "cache_read": "0.5", "cache_write_5m": "6.25", "cache_write_1h": "10", "output_tokens": "25"}}},
	"claude-opus-4-7":           {"https://platform.claude.com/docs/en/about-claude/pricing", []map[string]string{{"input_tokens": "5", "cache_read": "0.5", "cache_write_5m": "6.25", "cache_write_1h": "10", "output_tokens": "25"}}},
	"claude-opus-4-6":           {"https://platform.claude.com/docs/en/about-claude/pricing", []map[string]string{{"input_tokens": "5", "cache_read": "0.5", "cache_write_5m": "6.25", "cache_write_1h": "10", "output_tokens": "25"}}},
	"claude-sonnet-5":           {"https://platform.claude.com/docs/en/about-claude/pricing", []map[string]string{{"input_tokens": "2", "cache_read": "0.2", "cache_write_5m": "2.5", "cache_write_1h": "4", "output_tokens": "10"}}},
	"claude-sonnet-4-6":         {"https://platform.claude.com/docs/en/about-claude/pricing", []map[string]string{{"input_tokens": "3", "cache_read": "0.3", "cache_write_5m": "3.75", "cache_write_1h": "6", "output_tokens": "15"}}},
	"claude-haiku-4-5-20251001": {"https://platform.claude.com/docs/en/about-claude/pricing", []map[string]string{{"input_tokens": "1", "cache_read": "0.1", "cache_write_5m": "1.25", "cache_write_1h": "2", "output_tokens": "5"}}},
}

func ztapiOfficial78Sale(sourceModel string, tier int, dimension string) (decimal.Decimal, error) {
	price, ok := ztapiOfficialTextPrices20260929[sourceModel]
	if !ok || tier >= len(price.Tiers) || tier < 0 {
		return decimal.Zero, fmt.Errorf("no frozen first-party price for %s tier %d", sourceModel, tier)
	}
	raw, ok := price.Tiers[tier][dimension]
	if !ok {
		return decimal.Zero, fmt.Errorf("no first-party %s price for %s", dimension, sourceModel)
	}
	value, err := decimal.NewFromString(raw)
	if err != nil || !value.IsPositive() {
		return decimal.Zero, fmt.Errorf("invalid frozen first-party price for %s", dimension)
	}
	return value.Mul(decimal.RequireFromString("0.78")).Round(10), nil
}

type ztapiSupplementalOfficialBenchmark struct {
	PublicName string
	Reference  ZTAPIPublicOfficialReference
	Tiers      []map[string]string
}

var ztapiSupplementalOfficialBenchmarks20261128 = map[string]ztapiSupplementalOfficialBenchmark{
	"claude-sonnet-5-5": {
		PublicName: "zt-claude-sonnet-5.5",
		Reference: ZTAPIPublicOfficialReference{
			URL:                 "https://platform.claude.com/docs/en/about-claude/pricing",
			CheckedAt:           "2026-10-19",
			Kind:                "official_snapshot",
			Note:                "同型号、同规格官网价格快照；不含充值赠额，非原厂直连承诺。",
			OriginalCurrency:    "USD",
			OriginalUnitsPerUSD: "1",
		},
		Tiers: []map[string]string{
			{"input_tokens": "2", "cache_read": "0.1", "cache_write_5m": "2.5", "cache_write_1h": "4", "output_tokens": "10"},
		},
	},
	"claude-opus-5-5": {
		PublicName: "zt-claude-opus-5.5",
		Reference: ZTAPIPublicOfficialReference{
			URL:                 "https://platform.claude.com/docs/en/about-claude/pricing",
			CheckedAt:           "2026-10-19",
			Kind:                "official_snapshot",
			Note:                "同型号、同规格官网价格快照；不含充值赠额，非原厂直连承诺。",
			OriginalCurrency:    "USD",
			OriginalUnitsPerUSD: "1",
		},
		Tiers: []map[string]string{
			{"input_tokens": "4", "cache_read": "0.2", "cache_write_5m": "5", "cache_write_1h": "8", "output_tokens": "20"},
		},
	},
	"gpt-6-sol": {
		PublicName: "zt-gpt-6-sol",
		Reference: ZTAPIPublicOfficialReference{
			URL:                 "https://developers.openai.com/api/docs/pricing",
			CheckedAt:           "2026-10-19",
			Kind:                "official_snapshot",
			Note:                "同型号、同规格官网价格快照；不含充值赠额，非原厂直连承诺。",
			OriginalCurrency:    "USD",
			OriginalUnitsPerUSD: "1",
		},
		Tiers: []map[string]string{
			{"input_tokens": "2", "cache_read": "0.2", "cache_write": "2.5", "output_tokens": "10"},
			{"input_tokens": "4", "cache_read": "0.4", "cache_write": "5", "output_tokens": "15"},
		},
	},
	"gpt-6-astra": {
		PublicName: "zt-gpt-6-astra",
		Reference: ZTAPIPublicOfficialReference{
			URL:                 "https://developers.openai.com/api/docs/models/gpt-6-astra",
			CheckedAt:           "2026-10-19",
			Kind:                "official_snapshot",
			Note:                "同型号、同规格官网价格快照；不含充值赠额，非原厂直连承诺。",
			OriginalCurrency:    "USD",
			OriginalUnitsPerUSD: "1",
		},
		Tiers: []map[string]string{
			{"input_tokens": "10", "cache_read": "1", "cache_write": "12.5", "output_tokens": "50"},
			{"input_tokens": "20", "cache_read": "2", "cache_write": "25", "output_tokens": "75"},
		},
	},
	"claude-haiku-4-5-20251001": {
		PublicName: "zt-claude-haiku-4.5",
		Reference: ZTAPIPublicOfficialReference{
			URL:                 "https://platform.claude.com/docs/en/about-claude/pricing",
			CheckedAt:           "2026-09-29",
			Kind:                "official_snapshot",
			Note:                "同型号、同规格官网价格快照；不含充值赠额，非原厂直连承诺。",
			OriginalCurrency:    "USD",
			OriginalUnitsPerUSD: "1",
		},
		Tiers: []map[string]string{
			{"input_tokens": "1", "cache_read": "0.1", "cache_write_5m": "1.25", "cache_write_1h": "2", "output_tokens": "5"},
		},
	},
	"claude-opus-5-6": {
		PublicName: "zt-claude-opus-5.6",
		Reference: ZTAPIPublicOfficialReference{
			URL:                 "https://platform.claude.com/docs/en/about-claude/pricing",
			CheckedAt:           "2026-12-24",
			Kind:                "supplier_quoted_official",
			Note:                "报价表列示的官网基准，非实时官网价格。",
			OriginalCurrency:    "USD",
			OriginalUnitsPerUSD: "1",
		},
		Tiers: []map[string]string{
			{"input_tokens": "4", "output_tokens": "20", "cache_read": "0.2", "cache_write_5m": "5", "cache_write_1h": "8"},
		},
	},
	"claude-sonnet-5-6": {
		PublicName: "zt-claude-sonnet-5.6",
		Reference: ZTAPIPublicOfficialReference{
			URL:                 "https://platform.claude.com/docs/en/about-claude/pricing",
			CheckedAt:           "2026-12-24",
			Kind:                "supplier_quoted_official",
			Note:                "报价表列示的官网基准，非实时官网价格。",
			OriginalCurrency:    "USD",
			OriginalUnitsPerUSD: "1",
		},
		Tiers: []map[string]string{
			{"input_tokens": "2", "output_tokens": "10", "cache_read": "0.1", "cache_write_5m": "2.5", "cache_write_1h": "4"},
		},
	},
	"gpt-6.3-astra": {
		PublicName: "zt-gpt-6.3-astra",
		Reference: ZTAPIPublicOfficialReference{
			URL:                 "https://developers.openai.com/api/docs/pricing",
			CheckedAt:           "2026-12-15",
			Kind:                "supplier_quoted_official",
			Note:                "报价表列示的官网基准，非实时官网价格。",
			OriginalCurrency:    "USD",
			OriginalUnitsPerUSD: "1",
		},
		Tiers: []map[string]string{
			{"input_tokens": "8", "output_tokens": "40", "cache_read": "0.4", "cache_write": "10", "cache_write_1h": "20"},
			{"input_tokens": "16", "output_tokens": "60", "cache_read": "0.8", "cache_write": "20", "cache_write_1h": "40"},
		},
	},
	"gpt-6.2-astra": {
		PublicName: "zt-gpt-6.2-astra",
		Reference: ZTAPIPublicOfficialReference{
			URL:                 "https://developers.openai.com/api/docs/pricing",
			CheckedAt:           "2026-11-28",
			Kind:                "supplier_quoted_official",
			Note:                "报价表列示的官网基准，非实时官网价格。",
			OriginalCurrency:    "USD",
			OriginalUnitsPerUSD: "1",
		},
		Tiers: []map[string]string{
			{"input_tokens": "8", "output_tokens": "40", "cache_read": "0.4", "cache_write": "10", "cache_write_1h": "20"},
			{"input_tokens": "16", "output_tokens": "60", "cache_read": "0.8", "cache_write": "20", "cache_write_1h": "40"},
		},
	},
	"gpt-6.2-sol": {
		PublicName: "zt-gpt-6.2-sol",
		Reference: ZTAPIPublicOfficialReference{
			URL:                 "https://developers.openai.com/api/docs/pricing",
			CheckedAt:           "2026-11-28",
			Kind:                "supplier_quoted_official",
			Note:                "报价表列示的官网基准，非实时官网价格。",
			OriginalCurrency:    "USD",
			OriginalUnitsPerUSD: "1",
		},
		Tiers: []map[string]string{
			{"input_tokens": "2", "output_tokens": "10", "cache_read": "0.1", "cache_write": "2.5", "cache_write_1h": "5"},
			{"input_tokens": "4", "output_tokens": "15", "cache_read": "0.2", "cache_write": "5", "cache_write_1h": "10"},
		},
	},
	"gpt-6.1-terra": {
		PublicName: "zt-gpt-6.1-terra",
		Reference: ZTAPIPublicOfficialReference{
			URL:                 "https://developers.openai.com/api/docs/pricing",
			CheckedAt:           "2026-11-28",
			Kind:                "supplier_quoted_official",
			Note:                "报价表列示的官网基准，非实时官网价格。",
			OriginalCurrency:    "USD",
			OriginalUnitsPerUSD: "1",
		},
		Tiers: []map[string]string{
			{"input_tokens": "1", "output_tokens": "5", "cache_read": "0.05", "cache_write": "1.25", "cache_write_1h": "2.5"},
			{"input_tokens": "2", "output_tokens": "7.5", "cache_read": "0.1", "cache_write": "2.5", "cache_write_1h": "5"},
		},
	},
	"gpt-6-luna": {
		PublicName: "zt-gpt-6-luna",
		Reference: ZTAPIPublicOfficialReference{
			URL:                 "https://developers.openai.com/api/docs/pricing",
			CheckedAt:           "2026-12-10",
			Kind:                "official_snapshot",
			Note:                "同型号、同规格官网价格快照；不含充值赠额，非原厂直连承诺。",
			OriginalCurrency:    "USD",
			OriginalUnitsPerUSD: "1",
		},
		Tiers: []map[string]string{
			{"input_tokens": "0.1", "cache_read": "0.01", "cache_write": "0.125", "output_tokens": "0.5"},
			{"input_tokens": "0.2", "cache_read": "0.02", "cache_write": "0.25", "output_tokens": "0.75"},
		},
	},
	"gpt-5.6-sol": {
		PublicName: "zt-gpt-5.6-sol",
		Reference: ZTAPIPublicOfficialReference{
			URL:                 "https://developers.openai.com/api/docs/pricing",
			CheckedAt:           "2026-12-10",
			Kind:                "official_snapshot",
			Note:                "同型号、同规格官网标准价格快照（促销期后标准价）；不含充值赠额，非原厂直连承诺。",
			OriginalCurrency:    "USD",
			OriginalUnitsPerUSD: "1",
		},
		Tiers: []map[string]string{
			{"input_tokens": "5", "cache_read": "0.5", "cache_write": "6.25", "output_tokens": "30"},
			{"input_tokens": "10", "cache_read": "1", "cache_write": "12.5", "output_tokens": "45"},
		},
	},
	"gpt-5.6-terra": {
		PublicName: "zt-gpt-5.6-terra",
		Reference: ZTAPIPublicOfficialReference{
			URL:                 "https://developers.openai.com/api/docs/pricing",
			CheckedAt:           "2026-12-10",
			Kind:                "official_snapshot",
			Note:                "同型号、同规格官网价格快照；不含充值赠额，非原厂直连承诺。",
			OriginalCurrency:    "USD",
			OriginalUnitsPerUSD: "1",
		},
		Tiers: []map[string]string{
			{"input_tokens": "2", "cache_read": "0.2", "cache_write": "2.5", "output_tokens": "12"},
			{"input_tokens": "4", "cache_read": "0.4", "cache_write": "5", "output_tokens": "18"},
		},
	},
	"glm-5.3": {
		PublicName: "zt-glm-5.3",
		Reference: ZTAPIPublicOfficialReference{
			URL:                 "https://docs.bigmodel.cn/cn/guide/start/pricing",
			CheckedAt:           "2026-12-10",
			Kind:                "official_snapshot",
			Note:                "同型号、同规格官网价；人民币按 1U=6.63元换算。",
			OriginalCurrency:    "CNY",
			OriginalUnitsPerUSD: "6.63",
		},
		Tiers: []map[string]string{
			{"input_tokens": "1.2066365008", "cache_read": "0.3016591252", "output_tokens": "4.2232277526"},
		},
	},
	"glm-5.3-flash": {
		PublicName: "zt-glm-5.3-flash",
		Reference: ZTAPIPublicOfficialReference{
			URL:                 "https://docs.bigmodel.cn/cn/guide/start/pricing",
			CheckedAt:           "2026-12-10",
			Kind:                "official_snapshot",
			Note:                "同型号、同规格官网价；人民币按 1U=6.63元换算。",
			OriginalCurrency:    "CNY",
			OriginalUnitsPerUSD: "6.63",
		},
		Tiers: []map[string]string{
			{"input_tokens": "0.1206636501", "cache_read": "0.0346907994", "output_tokens": "0.4223227753"},
		},
	},
	"glm-5.2": {
		PublicName: "zt-glm-5.2",
		Reference: ZTAPIPublicOfficialReference{
			URL:                 "https://docs.bigmodel.cn/cn/guide/start/pricing",
			CheckedAt:           "2026-12-10",
			Kind:                "official_snapshot",
			Note:                "同型号、同规格官网价；人民币按 1U=6.63元换算。",
			OriginalCurrency:    "CNY",
			OriginalUnitsPerUSD: "6.63",
		},
		Tiers: []map[string]string{
			{"input_tokens": "1.2066365008", "cache_read": "0.3016591252", "output_tokens": "4.2232277526"},
		},
	},
	"kimi-k3": {
		PublicName: "zt-kimi-k3",
		Reference: ZTAPIPublicOfficialReference{
			URL:                 "https://www.kimi.com/resources/kimi-k3-1-pro-pricing",
			CheckedAt:           "2026-12-10",
			Kind:                "official_snapshot",
			Note:                "同型号、同规格官网价；人民币按 1U=6.63元换算。",
			OriginalCurrency:    "CNY",
			OriginalUnitsPerUSD: "6.63",
		},
		Tiers: []map[string]string{
			{
				"input_tokens":   "3.0165912519",
				"cache_read":     "0.3016591252",
				"cache_write_5m": "3.0165912519",
				"cache_write_1h": "6.0331825038",
				"output_tokens":  "15.0829562594",
			},
		},
	},
	"kimi-k3.1-pro": {
		PublicName: "zt-kimi-k3.1-pro",
		Reference: ZTAPIPublicOfficialReference{
			URL:                 "https://www.kimi.com/resources/kimi-k3-1-pro-pricing",
			CheckedAt:           "2026-12-10",
			Kind:                "official_snapshot",
			Note:                "同型号、同规格官网价；人民币按 1U=6.63元换算。",
			OriginalCurrency:    "CNY",
			OriginalUnitsPerUSD: "6.63",
		},
		Tiers: []map[string]string{
			{"input_tokens": "1.9607843137", "cache_read": "0.1960784314", "output_tokens": "10.2564102564"},
		},
	},
	"kimi-k3.1-pro-highspeed": {
		PublicName: "zt-kimi-k3.1-pro-highspeed",
		Reference: ZTAPIPublicOfficialReference{
			URL:                 "https://www.kimi.com/resources/kimi-k3-1-pro-pricing",
			CheckedAt:           "2026-12-10",
			Kind:                "official_snapshot",
			Note:                "同型号、同规格官网价；人民币按 1U=6.63元换算。",
			OriginalCurrency:    "CNY",
			OriginalUnitsPerUSD: "6.63",
		},
		Tiers: []map[string]string{
			{"input_tokens": "3.9215686275", "cache_read": "0.1960784314", "output_tokens": "20.5128205128"},
		},
	},
	"claude-fable-5-2": {
		PublicName: "zt-claude-fable-5-2",
		Reference: ZTAPIPublicOfficialReference{
			URL:                 "https://platform.claude.com/docs/en/about-claude/pricing",
			CheckedAt:           "2026-11-28",
			Kind:                "supplier_quoted_official",
			Note:                "报价表列示的官网基准，非实时官网价格。",
			OriginalCurrency:    "USD",
			OriginalUnitsPerUSD: "1",
		},
		Tiers: []map[string]string{
			{"input_tokens": "8", "output_tokens": "40", "cache_read": "0.2", "cache_write_5m": "10", "cache_write_1h": "16"},
		},
	},
	"claude-haiku-5-5": {
		PublicName: "zt-claude-haiku-5.5",
		Reference: ZTAPIPublicOfficialReference{
			URL:                 "https://platform.claude.com/docs/en/about-claude/pricing",
			CheckedAt:           "2026-11-28",
			Kind:                "supplier_quoted_official",
			Note:                "报价表列示的官网基准，非实时官网价格。",
			OriginalCurrency:    "USD",
			OriginalUnitsPerUSD: "1",
		},
		Tiers: []map[string]string{
			{"input_tokens": "0.1", "output_tokens": "0.5", "cache_read": "0.01", "cache_write_5m": "0.125", "cache_write_1h": "0.2"},
		},
	},
	"claude-fable-5-1": {
		PublicName: "zt-claude-fable-5-1",
		Reference: ZTAPIPublicOfficialReference{
			URL:                 "https://platform.claude.com/docs/en/about-claude/pricing",
			CheckedAt:           "2026-11-28",
			Kind:                "supplier_quoted_official",
			Note:                "报价表列示的官网基准，非实时官网价格。",
			OriginalCurrency:    "USD",
			OriginalUnitsPerUSD: "1",
		},
		Tiers: []map[string]string{
			{"input_tokens": "10", "output_tokens": "50", "cache_read": "0.25", "cache_write_5m": "12.5", "cache_write_1h": "20"},
		},
	},
	"deepseek-v4.1-flash": {
		PublicName: "zt-deepseek-v4.1-flash",
		Reference: ZTAPIPublicOfficialReference{
			URL:                 "https://api-docs.deepseek.com/zh-cn/quick_start/pricing/",
			CheckedAt:           "2026-11-28",
			Kind:                "supplier_quoted_official",
			Note:                "报价表列示的官网基准，非实时官网价格。",
			OriginalCurrency:    "USD",
			OriginalUnitsPerUSD: "1",
		},
		Tiers: []map[string]string{
			{"input_tokens": "0.14", "output_tokens": "0.5", "cache_read": "0.003"},
		},
	},
}

func applyZTAPIVerifiedOfficialReferenceFallback(sourceModel string, item *ZTAPIPublicCatalogItem) {
	if item == nil || item.OfficialReference != nil {
		return
	}
	hasRuleOfficial := false
	for _, rule := range item.TokenPriceRules {
		if len(rule.OfficialUSD) > 0 {
			hasRuleOfficial = true
			break
		}
	}
	if !hasRuleOfficial && len(item.OfficialUSD) == 0 && len(item.TokenPriceRules) > 0 {
		if supp, ok := ztapiSupplementalOfficialBenchmarks20261128[sourceModel]; ok &&
			supp.PublicName == item.ModelName && len(item.TokenPriceRules) <= len(supp.Tiers) {
			verified := make([]map[string]string, len(item.TokenPriceRules))
			valid := true
			for i, rule := range item.TokenPriceRules {
				verified[i] = ztapiOfficialDimensionsForSale20261107(rule.SaleUSD, supp.Tiers[i])
				if verified[i] == nil {
					valid = false
					break
				}
			}
			if valid {
				for i := range item.TokenPriceRules {
					item.TokenPriceRules[i].OfficialUSD = verified[i]
				}
				ref := supp.Reference
				item.OfficialReference = &ref
				return
			}
		}
	}
	if !hasRuleOfficial && len(item.OfficialUSD) == 0 {
		return
	}
	if verified, ok := ztapiOfficialTextPrices20260929[sourceModel]; ok && verified.URL != "" {
		item.OfficialReference = &ZTAPIPublicOfficialReference{
			URL:                 verified.URL,
			CheckedAt:           "2026-09-29",
			Kind:                "official_snapshot",
			Note:                "同型号、同规格官网价格快照；不含充值赠额，非原厂直连承诺。",
			OriginalCurrency:    "USD",
			OriginalUnitsPerUSD: "1",
		}
		return
	}
	if sourceModel == "glm-5.3" && item.ModelName == "zt-glm-5.3" && len(item.TokenPriceRules) == 1 &&
		item.TokenPriceRules[0].OfficialUSD["input_tokens"] == "1.2066365008" &&
		item.TokenPriceRules[0].OfficialUSD["output_tokens"] == "4.2232277526" {
		item.OfficialReference = &ZTAPIPublicOfficialReference{
			URL:                 "https://docs.bigmodel.cn/cn/guide/start/pricing",
			CheckedAt:           "2026-11-07",
			Kind:                "official_snapshot",
			Note:                "同型号、同规格官网价；人民币按 1U=6.63元换算。",
			OriginalCurrency:    "CNY",
			OriginalUnitsPerUSD: "6.63",
		}
	}
}
