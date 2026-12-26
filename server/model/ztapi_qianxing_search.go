package model

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/shopspring/decimal"
)

const ZTAPIUnsolicitedSearch = "unsolicited_upstream_web_search"
const ZTAPIUnsolicitedSearchInline = "unsolicited_upstream_web_search_inline"

type ZTAPIUnsolicitedSearchProof struct {
	Source               string `json:"source"`
	LogID                int64  `json:"supplier_log_id,omitempty"`
	Quota                int64  `json:"supplier_quota"`
	SearchSurchargeQuota int64  `json:"search_surcharge_supplier_quota,omitempty"`
	EstimatedCostU       string `json:"estimated_procurement_cost_u,omitempty"`
	SearchSurchargeCostU string `json:"search_surcharge_cost_u,omitempty"`
	Count                int64  `json:"web_search_requests"`
	RequestID            string `json:"supplier_request_id,omitempty"`
	WireSHA256           string `json:"no_tools_wire_sha256"`
	Expression           string `json:"expr_b64"`
}

func validZTAPIQianxingToolMetering(e *types.ZTAPIMeteringEvidence) bool {
	if e == nil || e.Tools < 0 || e.ToolDefinitionBytes < 0 {
		return false
	}
	if e.Tools == 0 {
		return e.ToolDefinitionBytes == 0 && !e.ToolsMissingEstimate
	}
	return e.ToolDefinitionBytes > 0
}

func verifyZTAPIQianxingRawNumericUsage(e *types.ZTAPIMeteringEvidence, counts map[string]int64) bool {
	if e == nil || counts == nil || e.UsageObservations < 1 || e.QianxingSearchCalls < 1 || e.QianxingSearchCalls > 2 ||
		len(e.UsageIntegrityReasons) != 0 || e.RawUsageOmitted || e.UnverifiedUsage != nil || len(e.RawUsage) == 0 ||
		fmt.Sprintf("%x", sha256.Sum256(e.RawUsage)) != e.RawUsageSHA256 {
		return false
	}
	var raw struct {
		Input    int64 `json:"input_tokens"`
		Output   int64 `json:"output_tokens"`
		Read     int64 `json:"cache_read_input_tokens"`
		Creation int64 `json:"cache_creation_input_tokens"`
		Details  struct {
			Thinking int64 `json:"thinking_tokens"`
		} `json:"output_tokens_details"`
		Cache struct {
			Five int64 `json:"ephemeral_5m_input_tokens"`
			Hour int64 `json:"ephemeral_1h_input_tokens"`
		} `json:"cache_creation"`
	}
	if json.Unmarshal(e.RawUsage, &raw) != nil {
		return false
	}
	cacheSum := raw.Cache.Five + raw.Cache.Hour
	if raw.Input != counts["input_tokens"] || raw.Output != counts["output_tokens"] || raw.Read != counts["cache_read"] ||
		raw.Details.Thinking < 0 || raw.Details.Thinking > raw.Output ||
		(raw.Creation != cacheSum && !(raw.Creation == 0 && cacheSum > 0)) ||
		raw.Cache.Five != counts["cache_write_5m"] || raw.Cache.Hour != counts["cache_write_1h"] ||
		counts["web_search"] != e.QianxingSearchCalls || counts["input_tokens"] <= 0 || counts["output_tokens"] <= 0 {
		return false
	}
	return true
}

// Require an independent, unambiguous record of the sent wire and the
// observed billable dimensions. Absence of a tools field in a DTO is not proof.
func ZTAPIQianxingUnsolicitedSearch(row ZTAPIRequestSettlement) (map[string]int64, string) {
	if row.MissingDimensionsJSON != `["web_search"]` || common.RejectDuplicateJsonObjectMembers(strings.NewReader(row.UsageJSON)) != nil {
		return nil, ""
	}
	var stored struct {
		Meter *types.ZTAPIMeteringEvidence `json:"ztapi_metering_evidence"`
		Dims  struct {
			Version      int      `json:"version"`
			Managed      bool     `json:"managed"`
			Pending      bool     `json:"pending"`
			UsageMissing bool     `json:"usage_missing"`
			Semantic     string   `json:"usage_semantic"`
			Missing      []string `json:"missing_dimensions"`
			Invalid      []string `json:"invalid_dimensions"`
			Omitted      int      `json:"omitted_dimensions"`
			Items        []struct {
				Name     string `json:"dimension"`
				Quantity int64  `json:"quantity"`
				Unit     string `json:"unit"`
				State    string `json:"quote_state"`
			} `json:"dimensions"`
		} `json:"ztapi_billing_dimension_evidence"`
	}
	if common.UnmarshalJsonStr(row.UsageJSON, &stored) != nil {
		return nil, ""
	}
	e, d := stored.Meter, stored.Dims
	if e == nil || e.Version != 1 || !ztapiPriceSourceChecksumPattern.MatchString(e.QianxingNoToolsWireSHA256) ||
		e.OutboundBodyBytes == nil || *e.OutboundBodyBytes <= 0 || !validZTAPIQianxingToolMetering(e) ||
		d.Version != 1 || !d.Managed || !d.Pending || d.UsageMissing || d.Semantic != "anthropic" ||
		!slices.Equal(d.Missing, []string{"web_search"}) || len(d.Invalid) != 0 || d.Omitted != 0 {
		return nil, ""
	}
	counts := map[string]int64{}
	for _, it := range d.Items {
		if it.Quantity <= 0 || it.Quantity > math.MaxInt32 || counts[it.Name] != 0 {
			return nil, ""
		}
		switch it.Name {
		case "web_search":
			if it.Unit != "call" || it.State != "missing" || it.Quantity > 2 {
				return nil, ""
			}
		case "input_tokens", "output_tokens", "cache_read", "cache_write_5m", "cache_write_1h":
			if it.Unit != "token" || it.State != "quoted" {
				return nil, ""
			}
		default:
			return nil, ""
		}
		counts[it.Name] = it.Quantity
	}
	if !verifyZTAPIQianxingRawNumericUsage(e, counts) {
		return nil, ""
	}
	return counts, e.QianxingNoToolsWireSHA256
}

func ztapiQianxingSearchProcurement(source string, counts map[string]int64, searchCount, actual int64) (expectedQuota, surchargeQuota int64, exprB64 string, costU, surchargeCostU decimal.Decimal, profitable bool) {
	base := ztapiQianxingBaseQuote(source)
	if !types.IsZTAPIQianxingClaudeModel(source) || len(base) != 1 || searchCount < 1 || searchCount > 2 || actual <= 0 {
		return 0, 0, "", decimal.Zero, decimal.Zero, false
	}
	r := base[0]
	expr := fmt.Sprintf(`tier("base", p * %s + c * %s + cr * %s + cc * %s + cc1h * %s)`, r.input, r.output, r.read, r.write, r.longWrite)
	exprB64 = base64.StdEncoding.EncodeToString([]byte(expr))
	f := func(s string) float64 { v, _ := strconv.ParseFloat(s, 64); return v }
	tokens := float64(counts["input_tokens"])*f(r.input) + float64(counts["output_tokens"])*f(r.output) + float64(counts["cache_read"])*f(r.read) + float64(counts["cache_write_5m"])*f(r.write) + float64(counts["cache_write_1h"])*f(r.longWrite)
	surchargeQuota = searchCount * 7000
	expectedQuota = int64(math.Round(tokens/1e6*500000*1.4 + float64(surchargeQuota)))
	if expectedQuota <= 0 {
		return 0, 0, "", decimal.Zero, decimal.Zero, false
	}
	// Conservative cost ceiling at the frozen 6.63 CNY/U basis. Use the
	// platform's worst-case net floor, not the gross retail/cost comparison.
	fx := decimal.RequireFromString("6.63")
	denom := fx.Mul(decimal.NewFromInt(500000))
	costU = decimal.NewFromInt(expectedQuota).DivRound(denom, 18).RoundCeil(12)
	surchargeCostU = decimal.NewFromInt(surchargeQuota).DivRound(denom, 18).RoundCeil(12)
	sale := decimal.NewFromInt(actual).Div(decimal.NewFromInt(500000))
	_, ok := ZTAPIProfitPercent(costU, sale, fx)
	return expectedQuota, surchargeQuota, exprB64, costU, surchargeCostU, ok && sale.GreaterThan(costU)
}

func BuildZTAPIQianxingInlineSearchProof(source string, channel int, upstreamPath string, meter *types.ZTAPIMeteringEvidence, counts map[string]int64, actualQuota int64, upstreamRequestID string) (*ZTAPIUnsolicitedSearchProof, bool) {
	if channel != 14 || upstreamPath != "/v1/messages" || meter == nil || meter.Version != 1 ||
		!ztapiPriceSourceChecksumPattern.MatchString(meter.QianxingNoToolsWireSHA256) ||
		meter.OutboundBodyBytes == nil || *meter.OutboundBodyBytes <= 0 || !validZTAPIQianxingToolMetering(meter) ||
		!verifyZTAPIQianxingRawNumericUsage(meter, counts) {
		return nil, false
	}
	expectedQuota, surchargeQuota, exprB64, costU, surchargeCostU, profitable := ztapiQianxingSearchProcurement(source, counts, counts["web_search"], actualQuota)
	if !profitable {
		return nil, false
	}
	return &ZTAPIUnsolicitedSearchProof{
		Source:               ZTAPIUnsolicitedSearchInline,
		Quota:                expectedQuota,
		SearchSurchargeQuota: surchargeQuota,
		EstimatedCostU:       costU.String(),
		SearchSurchargeCostU: surchargeCostU.String(),
		Count:                counts["web_search"],
		RequestID:            strings.TrimSpace(upstreamRequestID),
		WireSHA256:           meter.QianxingNoToolsWireSHA256,
		Expression:           exprB64,
	}, true
}

func ZTAPIQianxingSearchCost(source string, counts map[string]int64, proof ZTAPIUnsolicitedSearchProof, actual int64) bool {
	if proof.Source != ZTAPIUnsolicitedSearch || proof.LogID <= 0 || proof.Quota <= 0 || proof.Count < 1 || proof.Count > 2 ||
		proof.Count != counts["web_search"] || !ztapiPriceSourceChecksumPattern.MatchString(proof.WireSHA256) || proof.RequestID == "" {
		return false
	}
	expected, _, exprB64, _, _, profitable := ztapiQianxingSearchProcurement(source, counts, proof.Count, actual)
	return profitable && proof.Expression == exprB64 && expected == proof.Quota
}

func ZTAPIQianxingSearchCostForOperating(source string, counts map[string]int64, proof ZTAPIUnsolicitedSearchProof, actual int64) bool {
	if proof.Source == ZTAPIUnsolicitedSearch {
		return ZTAPIQianxingSearchCost(source, counts, proof, actual)
	}
	if proof.Source != ZTAPIUnsolicitedSearchInline || proof.LogID != 0 || proof.Quota <= 0 || proof.Count < 1 || proof.Count > 2 ||
		proof.Count != counts["web_search"] || !ztapiPriceSourceChecksumPattern.MatchString(proof.WireSHA256) {
		return false
	}
	expected, surcharge, exprB64, _, _, profitable := ztapiQianxingSearchProcurement(source, counts, proof.Count, actual)
	if proof.SearchSurchargeQuota != 0 && proof.SearchSurchargeQuota != surcharge {
		return false
	}
	return profitable && proof.Expression == exprB64 && expected == proof.Quota
}

func checkZTAPIQianxingSearchSettlement(row ZTAPIRequestSettlement, a ZTAPIRequestAttempt, actual int64, usage, dims string) bool {
	counts, wire := ZTAPIQianxingUnsolicitedSearch(row)
	var result struct {
		Proof ZTAPIUnsolicitedSearchProof `json:"unsolicited_upstream_web_search"`
	}
	var snapshot ztapiQianxingPendingSnapshot
	var quantities []struct {
		Dimension string `json:"dimension"`
		Units     string `json:"units"`
	}
	if counts == nil || a.ChannelID != 14 || a.Protocol != "/v1/messages" || a.HTTPStatus != 200 ||
		json.Unmarshal([]byte(usage), &result) != nil || result.Proof.WireSHA256 != wire || result.Proof.RequestID != a.UpstreamRequestID ||
		json.Unmarshal([]byte(row.PriceSnapshotJSON), &snapshot) != nil || !ZTAPIQianxingSearchCost(snapshot.SourceModel, counts, result.Proof, actual) ||
		json.Unmarshal([]byte(dims), &quantities) != nil {
		return false
	}
	delete(counts, "web_search")
	for _, d := range quantities {
		if counts[d.Dimension] <= 0 || d.Units != strconv.FormatInt(counts[d.Dimension], 10) {
			return false
		}
		delete(counts, d.Dimension)
	}
	return len(counts) == 0
}
