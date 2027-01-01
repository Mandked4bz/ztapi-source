package model

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/types"
	"github.com/shopspring/decimal"
)

const s89GooglePricingCheckedAt = "2027-01-01"
const NanoDefaultSupplierQuota int64 = 100000

type ztapiS89GeminiOfficialBenchmark struct {
	PublicName  string
	URL         string
	OfficialUSD map[string]string
}

var ztapiS89GeminiOfficialBenchmarks = map[string]ztapiS89GeminiOfficialBenchmark{
	"gemini-4-hydrogen": {
		PublicName:  "zt-gemini-4-hydrogen",
		URL:         "https://aistudio.google.com/docs/pricing#gemini-4-hydrogen",
		OfficialUSD: map[string]string{"input_tokens": "1.5", "output_tokens": "7.5"},
	},
	"gemini-helium": {
		PublicName:  "zt-gemini-helium",
		URL:         "https://aistudio.google.com/docs/pricing#gemini-helium",
		OfficialUSD: map[string]string{"input_tokens": "1.5", "output_tokens": "7.5"},
	},
	"gemini-4-neon": {
		PublicName:  "zt-gemini-4-neon",
		URL:         "https://aistudio.google.com/docs/pricing#gemini-4-neon",
		OfficialUSD: map[string]string{"input_tokens": "3", "output_tokens": "15"},
	},
}

type ztapiS89NanoOfficialBenchmark struct {
	PublicName          string
	URL                 string
	ResolutionOutputUSD map[string]string
}

var ztapiS89NanoOfficialBenchmarks = map[string]ztapiS89NanoOfficialBenchmark{
	"nano-banana-pro": {
		PublicName:          "zt-nano-banana-pro",
		URL:                 "https://aistudio.google.com/docs/pricing#gemini-3-pro-image",
		ResolutionOutputUSD: map[string]string{"1K": "0.134", "2K": "0.134", "4K": "0.24"},
	},
	"nano-banana-2": {
		PublicName:          "zt-nano-banana-2",
		URL:                 "https://aistudio.google.com/docs/pricing#gemini-3.1-flash-image",
		ResolutionOutputUSD: map[string]string{"0.5K": "0.045", "1K": "0.067", "2K": "0.101", "4K": "0.151"},
	},
	"nano-banana-3": {
		PublicName:          "zt-nano-banana-3",
		URL:                 "https://aistudio.google.com/docs/pricing#gemini-nano-banana-3",
		ResolutionOutputUSD: map[string]string{"0.5K": "0.0336", "1K": "0.0336", "2K": "0.0504", "4K": "0.113", "8K": "0.3402"},
	},
}

type NanoVerifiedSpec struct {
	AspectRatio     string `json:"aspect_ratio"`
	Resolution      string `json:"resolution"`
	Size            string `json:"size"`
	Quality         string `json:"quality"`
	Width           int    `json:"width"`
	Height          int    `json:"height"`
	SaleUSD         string `json:"sale_usd"`
	SaleQuota       int64  `json:"sale_quota"`
	SupplierQuota   int64  `json:"supplier_quota"`
	AllowGeneration bool   `json:"allow_generation"`
	AllowEdit       bool   `json:"allow_edit"`
}

var validNanoAspectRatios = map[string]bool{
	"1:1": true, "9:16": true, "16:9": true,
	"3:4": true, "4:3": true, "2:3": true, "3:2": true,
	"4:5": true, "5:4": true, "21:9": true,
	"1:4": true, "4:1": true, "1:8": true, "8:1": true,
}

var validNanoResolutions = map[string]bool{
	"0.5K": true, "1K": true, "2K": true, "4K": true,
}

// NanoOfficialDimensions returns Google's documented native pixel dimensions
// (https://aistudio.google.com/docs/image-generation#aspect-ratios-and-image-size)
// for a given Nano source model, aspect ratio, and resolution tier.
// Note: Google officially documents gemini-nano-banana-2.1, but Qianxing's
// nano-banana-2.1 alias identity, official price mapping, and raw API delivery
// remain unverified so it stays fail-closed (HOLD). Canvas UI verification alone
// never admits a spec into NanoGate without raw /v1beta API delivery verification.
func NanoOfficialDimensions(sourceModel, aspectRatio, resolution string) (int, int, bool) {
	if sourceModel == "nano-banana-3" {
		nano3Table := map[string]map[string][2]int{
			"1K": {
				"1:1": {1024, 1024}, "1:4": {512, 2048}, "1:8": {352, 2816},
				"2:3": {832, 1248}, "3:2": {1248, 832}, "3:4": {864, 1152},
				"4:1": {2048, 512}, "4:3": {1152, 864}, "4:5": {895, 1120},
				"5:4": {1120, 895}, "8:1": {2816, 352}, "9:16": {756, 1344},
				"16:9": {1344, 756}, "21:9": {1493, 640},
			},
			"2K": {
				"1:1": {2048, 2048}, "1:4": {1024, 4096}, "1:8": {704, 5632},
				"2:3": {1664, 2496}, "3:2": {2496, 1664}, "3:4": {1752, 2336},
				"4:1": {4096, 1024}, "4:3": {2336, 1752}, "4:5": {1817, 2272},
				"5:4": {2272, 1817}, "8:1": {5632, 704}, "9:16": {1530, 2720},
				"16:9": {2720, 1530}, "21:9": {3061, 1312},
			},
			"4K": {
				"1:1": {4096, 4096}, "1:4": {2048, 8192},
				"2:3": {3328, 4992}, "3:2": {4992, 3328}, "3:4": {3504, 4672},
				"4:1": {8192, 2048}, "4:3": {4672, 3504}, "4:5": {3634, 4544},
				"5:4": {4544, 3634}, "9:16": {3060, 5440},
				"16:9": {5440, 3060}, "21:9": {6122, 2624},
			},
		}
		if byRatio, ok := nano3Table[resolution]; ok {
			if wh, ok := byRatio[aspectRatio]; ok {
				return wh[0], wh[1], true
			}
		}
		return 0, 0, false
	}
	if sourceModel != "nano-banana-pro" && sourceModel != "nano-banana-2" {
		return 0, 0, false
	}
	if resolution == "0.5K" {
		if sourceModel != "nano-banana-2" {
			return 0, 0, false
		}
		half := map[string][2]int{
			"1:1": {512, 512}, "9:16": {384, 688}, "16:9": {688, 384},
			"3:4": {448, 600}, "4:3": {600, 448}, "2:3": {424, 632},
			"3:2": {632, 424}, "4:5": {464, 576}, "5:4": {576, 464},
			"21:9": {792, 336},
		}
		wh, ok := half[aspectRatio]
		return wh[0], wh[1], ok
	}
	mult := 0
	switch resolution {
	case "1K":
		mult = 1
	case "2K":
		mult = 2
	case "4K":
		mult = 4
	default:
		return 0, 0, false
	}
	base := map[string][2]int{
		"1:1":  {1024, 1024},
		"9:16": {768, 1376},
		"16:9": {1376, 768},
		"3:4":  {896, 1200},
		"4:3":  {1200, 896},
		"2:3":  {848, 1264},
		"3:2":  {1264, 848},
		"4:5":  {928, 1152},
		"5:4":  {1152, 928},
		"21:9": {1584, 672},
	}
	wh, ok := base[aspectRatio]
	if !ok {
		return 0, 0, false
	}
	return wh[0] * mult, wh[1] * mult, true
}

func NanoSaleTariffWithCost(rawSaleUSD string, supplierQuota int64) (int64, decimal.Decimal, bool) {
	if supplierQuota <= 0 || supplierQuota > 5_000_000 {
		return 0, decimal.Zero, false
	}
	sale, err := decimal.NewFromString(rawSaleUSD)
	if err != nil || !sale.IsPositive() || sale.GreaterThan(decimal.NewFromInt(100)) {
		return 0, decimal.Zero, false
	}
	quotaDec := sale.Mul(decimal.NewFromInt(500000))
	if !quotaDec.Equal(quotaDec.Truncate(0)) {
		return 0, decimal.Zero, false
	}
	quota := quotaDec.IntPart()
	if quota <= 0 {
		return 0, decimal.Zero, false
	}
	// 500,000 supplier quota = 1.00 CNY panel; platform procurement FX = 6.63 CNY/U.
	costU := decimal.NewFromInt(supplierQuota * 100).DivRound(decimal.NewFromInt(500000*663), 16)
	if _, ok := ZTAPIProfitPercent(costU, sale, decimal.NewFromInt(7)); !ok {
		return 0, decimal.Zero, false
	}
	return quota, sale, true
}

// NanoSaleTariff validates an exact integer-quota per-image retail price against
// the verified 0.20 CNY (100,000 supplier quota) procurement cost and profit floor.
func NanoSaleTariff(rawSaleUSD string) (int64, decimal.Decimal, bool) {
	return NanoSaleTariffWithCost(rawSaleUSD, NanoDefaultSupplierQuota)
}

func NormalizeNanoVerifiedSpecs(specs []NanoVerifiedSpec) ([]NanoVerifiedSpec, bool) {
	if len(specs) == 0 || len(specs) > 64 {
		return nil, false
	}
	seenDisplay := make(map[string]bool, len(specs))
	seenWire := make(map[string]bool, len(specs))
	out := make([]NanoVerifiedSpec, 0, len(specs))
	for _, s := range specs {
		if !validNanoAspectRatios[s.AspectRatio] || !validNanoResolutions[s.Resolution] {
			return nil, false
		}
		if s.Width < 64 || s.Height < 64 || s.Width > 8192 || s.Height > 8192 || s.Width*s.Height > 33_554_432 {
			return nil, false
		}
		expectedSize := fmt.Sprintf("%dx%d", s.Width, s.Height)
		if s.Size == "" {
			s.Size = expectedSize
		}
		if s.Size != expectedSize {
			return nil, false
		}
		if s.Quality == "" {
			s.Quality = "standard"
		}
		if s.Quality != "standard" && s.Quality != "hd" && s.Quality != "1k" && s.Quality != "2k" && s.Quality != "4k" {
			return nil, false
		}
		if !s.AllowGeneration && !s.AllowEdit {
			return nil, false
		}
		if s.SupplierQuota == 0 {
			s.SupplierQuota = NanoDefaultSupplierQuota
		}
		quota, saleDec, ok := NanoSaleTariffWithCost(s.SaleUSD, s.SupplierQuota)
		if !ok {
			return nil, false
		}
		s.SaleUSD = saleDec.String()
		s.SaleQuota = quota
		dk := s.AspectRatio + "\x00" + s.Resolution
		wk := s.Size + "\x00" + s.Quality
		if seenDisplay[dk] || seenWire[wk] {
			return nil, false
		}
		seenDisplay[dk] = true
		seenWire[wk] = true
		out = append(out, s)
	}
	return out, true
}

func DefaultNanoSquareSpec(rawSaleUSD string) (NanoVerifiedSpec, bool) {
	quota, saleDec, ok := NanoSaleTariff(rawSaleUSD)
	if !ok {
		return NanoVerifiedSpec{}, false
	}
	return NanoVerifiedSpec{
		AspectRatio:     "1:1",
		Resolution:      "1K",
		Size:            "1024x1024",
		Quality:         "standard",
		Width:           1024,
		Height:          1024,
		SaleUSD:         saleDec.String(),
		SaleQuota:       quota,
		SupplierQuota:   NanoDefaultSupplierQuota,
		AllowGeneration: true,
		AllowEdit:       true,
	}, true
}

func NanoSpecsFromSaleMap(saleMap map[string]string) ([]NanoVerifiedSpec, bool) {
	if len(saleMap) == 0 {
		return nil, false
	}
	if rawJSON := saleMap["specs_json"]; rawJSON != "" {
		var parsed []NanoVerifiedSpec
		if err := json.Unmarshal([]byte(rawJSON), &parsed); err != nil {
			return nil, false
		}
		return NormalizeNanoVerifiedSpecs(parsed)
	}
	single, ok := DefaultNanoSquareSpec(saleMap["image_count"])
	if !ok {
		return nil, false
	}
	return []NanoVerifiedSpec{single}, true
}

func ResolveNanoRequestSpec(saleMap map[string]string, isEdit bool, requestedSize, requestedQuality string) (NanoVerifiedSpec, bool) {
	specs, ok := NanoSpecsFromSaleMap(saleMap)
	if !ok {
		return NanoVerifiedSpec{}, false
	}
	for _, spec := range specs {
		if spec.Size != requestedSize {
			continue
		}
		if requestedQuality != "" && spec.Quality != requestedQuality {
			continue
		}
		if isEdit && !spec.AllowEdit {
			return NanoVerifiedSpec{}, false
		}
		if !isEdit && !spec.AllowGeneration {
			return NanoVerifiedSpec{}, false
		}
		return spec, true
	}
	return NanoVerifiedSpec{}, false
}

func NanoResponseModalities(sourceModel string) []string {
	if sourceModel == "nano-banana-3" {
		return []string{"TEXT", "IMAGE"}
	}
	return []string{"IMAGE"}
}

var VerifiedS89Nano1KRatios = []string{"1:1", "9:16", "16:9", "3:4", "4:3", "2:3", "3:2"}

// NanoRecommendedSaleUSD returns the manager-audited sustainable per-image U tariff:
// Nano Banana Pro 1K = 0.08 U (40,000 quota = 0.56 CNY, ~40% below official $0.134);
// Nano Banana 2   1K = 0.06 U (30,000 quota = 0.42 CNY, ~10% below official $0.067);
// Nano Banana 3   1K = 0.05 U (25,000 quota = 0.35 CNY, above official $0.0336 -> 0 savings badge).
func NanoRecommendedSaleUSD(sourceModel string) (string, bool) {
	switch sourceModel {
	case "nano-banana-pro":
		return "0.08", true
	case "nano-banana-2":
		return "0.06", true
	case "nano-banana-3":
		return "0.05", true
	default:
		return "", false
	}
}

func VerifiedS89Nano1KSpecs(sourceModel string) ([]NanoVerifiedSpec, bool) {
	saleUSD, ok := NanoRecommendedSaleUSD(sourceModel)
	if !ok {
		return nil, false
	}
	specs := make([]NanoVerifiedSpec, 0, len(VerifiedS89Nano1KRatios))
	for _, ratio := range VerifiedS89Nano1KRatios {
		w, h, dimOK := NanoOfficialDimensions(sourceModel, ratio, "1K")
		if !dimOK {
			return nil, false
		}
		specs = append(specs, NanoVerifiedSpec{
			AspectRatio:     ratio,
			Resolution:      "1K",
			Size:            fmt.Sprintf("%dx%d", w, h),
			Quality:         "standard",
			Width:           w,
			Height:          h,
			SaleUSD:         saleUSD,
			SupplierQuota:   NanoDefaultSupplierQuota,
			AllowGeneration: true,
			AllowEdit:       true,
		})
	}
	return NormalizeNanoVerifiedSpecs(specs)
}

func buildNanoPublicPricingRules(specs []NanoVerifiedSpec, billingUnit string) []ZTAPIPublicPricingRule {
	if len(specs) == 1 && specs[0].AspectRatio == "1:1" && specs[0].Resolution == "1K" {
		return []ZTAPIPublicPricingRule{{
			ID:          "nano_1k_square",
			Conditions:  map[string]string{"aspect_ratio": "1:1", "resolution": "1K"},
			BillingUnit: billingUnit,
			SaleUSD:     map[string]string{"image": specs[0].SaleUSD},
		}}
	}
	type groupKey struct {
		resolution string
		saleUSD    string
	}
	var order []groupKey
	ratiosByGroup := map[groupKey][]string{}
	for _, s := range specs {
		k := groupKey{resolution: s.Resolution, saleUSD: s.SaleUSD}
		if _, exists := ratiosByGroup[k]; !exists {
			order = append(order, k)
		}
		ratiosByGroup[k] = append(ratiosByGroup[k], s.AspectRatio)
	}
	rules := make([]ZTAPIPublicPricingRule, 0, len(order))
	for idx, k := range order {
		ratios := ratiosByGroup[k]
		cond := map[string]string{"resolution": k.resolution}
		if len(ratios) == 1 {
			cond["aspect_ratio"] = ratios[0]
		}
		idSlug := strings.ToLower(strings.ReplaceAll(k.resolution, ".", "_"))
		rules = append(rules, ZTAPIPublicPricingRule{
			ID:          "nano_" + idSlug + "_" + strconv.Itoa(idx+1),
			Conditions:  cond,
			BillingUnit: billingUnit,
			SaleUSD:     map[string]string{"image": k.saleUSD},
		})
	}
	return rules
}

func applyZTAPIS89OfficialReference(sourceModel string, item *ZTAPIPublicCatalogItem) {
	if item == nil {
		return
	}
	if types.IsQianxingGemini(sourceModel) {
		bench, ok := ztapiS89GeminiOfficialBenchmarks[sourceModel]
		if !ok || item.ModelName != bench.PublicName {
			return
		}
		inSale := item.SaleUSD[ZTAPIBillingDimensionInputTokens]
		outSale := item.SaleUSD[ZTAPIBillingDimensionOutputTokens]
		if inSale == "" || outSale == "" {
			return
		}
		item.BillingDimensions = []string{ZTAPIBillingDimensionInputTokens, ZTAPIBillingDimensionOutputTokens}
		item.SaleUSD = map[string]string{
			ZTAPIBillingDimensionInputTokens:  inSale,
			ZTAPIBillingDimensionOutputTokens: outSale,
		}
		item.BillingRule = ztapiBillingRule(item.BillingDimensions)
		official := ztapiOfficialDimensionsForSale20261107(item.SaleUSD, bench.OfficialUSD)
		if official == nil {
			return
		}
		item.OfficialUSD = official
		item.OfficialReference = &ZTAPIPublicOfficialReference{
			URL:                 bench.URL,
			CheckedAt:           s89GooglePricingCheckedAt,
			Kind:                "official_snapshot",
			Note:                "Google Gemini Developer API 标准付费层同型号官网价格快照；官方缓存新计费机制未核验暂不展示，不含充值赠额，非原厂直连承诺。",
			OriginalCurrency:    "USD",
			OriginalUnitsPerUSD: "1",
		}
		return
	}
	if bench, ok := ztapiS89NanoOfficialBenchmarks[sourceModel]; ok && item.ModelName == bench.PublicName && item.BillingUnit == "usd_per_image" && len(item.PricingRules) > 0 {
		matchedAny := false
		for i := range item.PricingRules {
			item.PricingRules[i].OfficialUSD = nil
			res := item.PricingRules[i].Conditions["resolution"]
			rawOfficial, found := bench.ResolutionOutputUSD[res]
			if !found {
				continue
			}
			verified := ztapiOfficialDimensionsForSale20261107(item.PricingRules[i].SaleUSD, map[string]string{"image": rawOfficial})
			if verified != nil {
				item.PricingRules[i].OfficialUSD = verified
				matchedAny = true
			}
		}
		if matchedAny {
			item.OfficialReference = &ZTAPIPublicOfficialReference{
				URL:                 bench.URL,
				CheckedAt:           s89GooglePricingCheckedAt,
				Kind:                "official_snapshot",
				Note:                "Google Gemini Developer API 标准付费层同规格图像输出单价；官方标准 API 另计输入与思考/文字输出 Token，不含充值赠额，非原厂直连承诺。",
				OriginalCurrency:    "USD",
				OriginalUnitsPerUSD: "1",
			}
		}
	}
}
