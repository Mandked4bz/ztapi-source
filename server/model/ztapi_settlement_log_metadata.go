package model

import (
	"math"
	"regexp"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/shopspring/decimal"
)

type ztapiSettlementLogDimension struct {
	Dimension    string `json:"dimension"`
	Quantity     int64  `json:"quantity"`
	Unit         string `json:"unit"`
	QuoteState   string `json:"quote_state"`
	UnitPriceUSD string `json:"unit_price_usd"`
}

type ztapiSettlementLogMetadata struct {
	BillingSource             string                        `json:"billing_source,omitempty"`
	BillingStatus             string                        `json:"billing_status,omitempty"`
	PublicationVersion        uint64                        `json:"publication_version,omitempty"`
	PriceSourceVersion        uint64                        `json:"price_source_version,omitempty"`
	UsageSemantic             string                        `json:"usage_semantic,omitempty"`
	BillingDimensions         []ztapiSettlementLogDimension `json:"billing_dimensions,omitempty"`
	ModelRatio                *float64                      `json:"model_ratio,omitempty"`
	ReasoningEffortReceived   string                        `json:"reasoning_effort_received,omitempty"`
	ReasoningEffortForwarded  string                        `json:"reasoning_effort_forwarded,omitempty"`
	ReasoningEffortSource     string                        `json:"reasoning_effort_source,omitempty"`
	ReasoningEffortDropped    bool                          `json:"reasoning_effort_dropped,omitempty"`
	ReasoningEffortDropReason string                        `json:"reasoning_effort_drop_reason,omitempty"`
	ReasoningTokensReported   *int                          `json:"reasoning_tokens_reported,omitempty"`
	RequestPath               string                        `json:"request_path,omitempty"`
	ClientUserAgent           string                        `json:"client_user_agent,omitempty"`
	MeteringEvidence          *types.ZTAPIMeteringEvidence  `json:"ztapi_metering_evidence,omitempty"`
	UnsolicitedSearch         *ZTAPIUnsolicitedSearchProof  `json:"unsolicited_upstream_web_search,omitempty"`
	ImageSaleQuote            *types.ZTAPIImageSaleQuote    `json:"image_sale_quote,omitempty"`
	SupplierCostStatus        string                        `json:"supplier_cost_status,omitempty"`
}

var ztapiSettlementLogDimensionName = regexp.MustCompile(`^[a-z][a-z0-9_:.-]{0,127}$`)

// Only the relay endpoint and a short client name are kept: enough to trace a
// compatibility problem, never request content.
var (
	ztapiSettlementLogRequestPath = regexp.MustCompile(`^/v1(beta)?/[A-Za-z0-9_./:-]{1,160}$`)
	ztapiSettlementLogUserAgent   = regexp.MustCompile(`^[\x20-\x7e]{1,120}$`)
)

func validZTAPIReasoningEffort(value string) bool {
	switch value {
	case "", "none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra":
		return true
	default:
		return false
	}
}

func validZTAPIReasoningSource(value string) bool {
	switch value {
	case "", "request", "model_suffix", "parameter_override", "default", "codex_alias_mapping":
		return true
	default:
		return false
	}
}

func sanitizeZTAPISettlementLogMetadata(log *Log) error {
	var metadata ztapiSettlementLogMetadata
	if log.Other != "" {
		if err := common.UnmarshalJsonStr(log.Other, &metadata); err != nil {
			return ErrZTAPISettlementLogInvalid
		}
	}
	if (metadata.BillingSource != "" && metadata.BillingSource != "wallet") ||
		(metadata.BillingStatus != "" && metadata.BillingStatus != "settled") ||
		(metadata.UsageSemantic != "" && metadata.UsageSemantic != "openai" && metadata.UsageSemantic != "anthropic" && metadata.UsageSemantic != ZTAPIAttemptBillingUsageSemanticImage) ||
		len(metadata.BillingDimensions) > 128 ||
		(!validZTAPIReasoningEffort(metadata.ReasoningEffortReceived) && !(metadata.ReasoningEffortDropped && metadata.ReasoningEffortReceived == "unrecognized")) ||
		!validZTAPIReasoningEffort(metadata.ReasoningEffortForwarded) ||
		!validZTAPIReasoningSource(metadata.ReasoningEffortSource) ||
		(metadata.ReasoningEffortDropped && !IsZTAPIReasoningEffortDropReason(metadata.ReasoningEffortDropReason)) ||
		(!metadata.ReasoningEffortDropped && metadata.ReasoningEffortDropReason != "") ||
		(metadata.ReasoningTokensReported != nil && *metadata.ReasoningTokensReported < 0) {
		return ErrZTAPISettlementLogInvalid
	}
	if metadata.ModelRatio != nil && (math.IsNaN(*metadata.ModelRatio) || math.IsInf(*metadata.ModelRatio, 0) || *metadata.ModelRatio < 0) {
		return ErrZTAPISettlementLogInvalid
	}
	if metadata.ImageSaleQuote != nil {
		contract := types.ZTAPIImageSaleContract20261109JSON()
		if metadata.ImageSaleQuote.Version == 2 {
			contract = types.ZTAPIImageSalePartial20261109JSON()
		}
		if types.ValidateZTAPIImageSaleQuote(contract, *metadata.ImageSaleQuote) != nil ||
			(metadata.SupplierCostStatus != "usage_pending" && metadata.SupplierCostStatus != "quoted_tokens") {
			return ErrZTAPISettlementLogInvalid
		}
	} else if metadata.SupplierCostStatus != "" {
		return ErrZTAPISettlementLogInvalid
	}
	// Diagnostic fields are optional; a malformed one is dropped, not fatal.
	if metadata.MeteringEvidence != nil {
		metadata.MeteringEvidence = metadata.MeteringEvidence.Sanitized()
	}
	if p := metadata.UnsolicitedSearch; p != nil {
		if (p.Source != ZTAPIUnsolicitedSearch && p.Source != ZTAPIUnsolicitedSearchInline) ||
			p.Count < 1 || p.Count > 2 || p.Quota <= 0 || !ztapiPriceSourceChecksumPattern.MatchString(p.WireSHA256) || len(p.RequestID) > 200 {
			return ErrZTAPISettlementLogInvalid
		}
	}
	if !ztapiSettlementLogRequestPath.MatchString(metadata.RequestPath) {
		metadata.RequestPath = ""
	}
	if !ztapiSettlementLogUserAgent.MatchString(metadata.ClientUserAgent) {
		metadata.ClientUserAgent = ""
	}
	for _, dimension := range metadata.BillingDimensions {
		price, err := decimal.NewFromString(dimension.UnitPriceUSD)
		if !ztapiSettlementLogDimensionName.MatchString(dimension.Dimension) || dimension.Quantity < 0 ||
			(dimension.Unit != "token" && dimension.Unit != "call" && dimension.Unit != "image") || err != nil || price.IsNegative() ||
			(dimension.QuoteState != "quoted" && dimension.QuoteState != "free") ||
			(dimension.QuoteState == "free" && !price.IsZero()) || (dimension.QuoteState == "quoted" && !price.IsPositive()) {
			return ErrZTAPISettlementLogInvalid
		}
	}
	encoded, err := common.Marshal(metadata)
	if err != nil {
		return err
	}
	log.Other = string(encoded)
	log.Content = "managed usage settlement"
	log.ChannelName = ""
	return nil
}
