package types

import (
	"errors"
	"maps"
	"reflect"
)

const ZTAPIYunxinImagePolicy20261211 = "yunxin_image_native_20261211"

func ZTAPIYunxinImagePhysicalModel20261211(source string) string {
	switch source {
	case "gpt-image-2", "gpt-image-2.5-flare", "gpt-image-2.5-sunburst":
		return source + "-hc"
	default:
		return ""
	}
}

func BuildZTAPIYunxinImageProtocol20261211(source string) (ZTAPIImageProtocolContract, string, error) {
	if ZTAPIYunxinImagePhysicalModel20261211(source) == "" {
		return ZTAPIImageProtocolContract{}, "", errors.New("unverified Yunxin image model")
	}
	return SealZTAPIImageProtocolContract(ztapiYunxinImageProtocol20261211(source))
}

func BuildZTAPIYunxinImageFullTierProtocol20261211(source string) (ZTAPIImageProtocolContract, string, error) {
	if ZTAPIYunxinImagePhysicalModel20261211(source) == "" {
		return ZTAPIImageProtocolContract{}, "", errors.New("unverified Yunxin image model")
	}
	return SealZTAPIImageProtocolContract(ztapiYunxinImageFullTierProtocol20261211(source))
}

// BuildZTAPIYunxinImageMultiRefProtocol20261211 seals the multi-reference V3
// variant without changing canonical bytes for either historical contract.
func BuildZTAPIYunxinImageMultiRefProtocol20261211(source string) (ZTAPIImageProtocolContract, string, error) {
	if ZTAPIYunxinImagePhysicalModel20261211(source) == "" {
		return ZTAPIImageProtocolContract{}, "", errors.New("unverified Yunxin image model")
	}
	return SealZTAPIImageProtocolContract(ztapiYunxinImageMultiRefProtocol20261211(source))
}

// BuildZTAPISunburstLandscapeProtocol20261219 narrows the current multi-ref
// protocol to the observed 3:2 output aspect ratio, without changing a price,
// output quota, image format, or the multi-reference input contract.
func BuildZTAPISunburstLandscapeProtocol20261219() (ZTAPIImageProtocolContract, string, error) {
	return SealZTAPIImageProtocolContract(ztapiSunburstLandscapeProtocol20261219())
}

func ztapiSunburstLandscapeProtocol20261219() ZTAPIImageProtocolContract {
	contract := ztapiYunxinImageMultiRefProtocol20261211("gpt-image-2.5-sunburst")
	contract.Capabilities.Sizes = []string{"1536x1024"}
	options := contract.Capabilities.RenderOptions[:0]
	for _, option := range contract.Capabilities.RenderOptions {
		if option.Size == "1536x1024" {
			options = append(options, option)
		}
	}
	contract.Capabilities.RenderOptions = options
	reservations := contract.Reservations[:0]
	for _, reservation := range contract.Reservations {
		if reservation.Size == "1536x1024" {
			reservations = append(reservations, reservation)
		}
	}
	contract.Reservations = reservations
	return contract
}

func ztapiYunxinImageMultiRefProtocol20261211(source string) ZTAPIImageProtocolContract {
	contract := ztapiYunxinImageFullTierProtocol20261211(source)
	contract.Edit.MaxInputFiles = 10
	contract.Edit.MaxTotalInputBytes = 100 << 20
	contract.Edit.AllowedMimeTypes = []string{"image/jpeg", "image/png", "image/webp"}
	for i := range contract.Reservations {
		if contract.Reservations[i].Operation == "edit" {
			contract.Reservations[i].MaximumDimensions["image_input"] = "65536"
		}
	}
	return contract
}

func ztapiYunxinImageFullTierProtocol20261211(source string) ZTAPIImageProtocolContract {
	contract := ztapiYunxinImageProtocol20261211(source)
	contract.Version = ZTAPIImageProtocolContractVersionV3
	contract.Capabilities.Sizes = []string{"1024x1024", "1024x1536", "1536x1024"}
	contract.Capabilities.Qualities = []string{"low", "medium", "high"}
	contract.Capabilities.SupportsEdits = true
	contract.Edit = &ZTAPIImageEditEndpointContract{
		Method: "POST", Path: "/v1/images/edits", ContentType: "multipart/form-data",
		WireProtocol: ZTAPIImageWireProtocolOpenAIImagesEdit, ProviderPath: "/v1/images/edits", InputField: "image",
		MaxInputFiles: 1, MaxInputBytes: 20 << 20, MaxTotalInputBytes: 20 << 20, AllowedMimeTypes: []string{"image/png"},
		RequestFields: maps.Clone(contract.UpstreamRequestFields),
	}
	contract.Reservations = nil
	for _, size := range contract.Capabilities.Sizes {
		ratio := map[string]string{"1024x1024": "1:1", "1024x1536": "2:3", "1536x1024": "3:2"}[size]
		for _, quality := range contract.Capabilities.Qualities {
			contract.Capabilities.RenderOptions = append(contract.Capabilities.RenderOptions,
				ZTAPIImageRenderOption{AspectRatio: ratio, Resolution: quality, Size: size, Quality: quality})
			for _, entry := range []struct{ operation, imageIn string }{{"generation", "0"}, {"edit", "16384"}} {
				contract.Reservations = append(contract.Reservations, ZTAPIImageReservationAuthority{
					Size: size, Quality: quality, ResponseFormat: "b64_json", N: 1, Operation: entry.operation,
					MaximumDimensions: map[string]string{"text_input": "32000", "image_input": entry.imageIn, "image_output": "8192"},
				})
			}
		}
	}
	return contract
}

func ztapiYunxinImageProtocol20261211(source string) ZTAPIImageProtocolContract {
	return ZTAPIImageProtocolContract{
		Version: ZTAPIImageProtocolContractVersionV2, EvidenceVersion: ZTAPIImageEvidenceVersion,
		ProviderModel: source, UpstreamModel: ZTAPIYunxinImagePhysicalModel20261211(source),
		EndpointType: ZTAPIImageEndpointGeneration, Method: "POST", Path: "/v1/images/generations",
		WireProtocol: ZTAPIImageWireProtocolOpenAIImages, ProviderPath: "/v1/images/generations",
		Capabilities: ZTAPIImageCapabilities{Sizes: []string{"1024x1024"}, Qualities: []string{"low"},
			ResponseFormats: []string{"b64_json"}, MinCount: 1, MaxCount: 1},
		Response: ZTAPIImageResponseContract{Schema: "object_results_array", ResultsField: "data", ResultFields: map[string]string{"b64_json": "b64_json"}},
		Usage: ZTAPIImageUsageContract{UsageField: "usage", TotalField: "total_tokens", TotalSemantics: "sum_of_dimensions", CacheSemantics: "not_reported",
			Fields: map[string]string{"text_input": "input_tokens_details.text_tokens", "image_input": "input_tokens_details.image_tokens", "image_output": "output_tokens_details.image_tokens"}},
		Reservations: []ZTAPIImageReservationAuthority{{Size: "1024x1024", Quality: "low", ResponseFormat: "b64_json", N: 1,
			MaximumDimensions: map[string]string{"text_input": "32000", "image_input": "0", "image_output": "8192"}}},
		RequestIDSource: ZTAPIResponseIDSourceHeader, RequestIDKey: "x-request-id",
		UpstreamRequestFields: map[string]string{
			"model": ZTAPIImageRequestFieldRequired, "prompt": ZTAPIImageRequestFieldRequired, "n": ZTAPIImageRequestFieldRequired,
			"size": ZTAPIImageRequestFieldRequired, "quality": ZTAPIImageRequestFieldRequired, "response_format": ZTAPIImageRequestFieldOmit,
		},
	}
}

func IsZTAPIYunxinImageUsageProtocol(contract ZTAPIImageProtocolContract) bool {
	return contract.UpstreamModel != "" && contract.UpstreamModel == ZTAPIYunxinImagePhysicalModel20261211(contract.ProviderModel)
}

// Both native endpoints have been reconciled against the same five prices.
// Keep the original price IDs; every other supplier still needs explicit edit pricing.
func ZTAPIYunxinImageUsesSharedOperationPrices20261211(price ZTAPIMediaPriceContract, contract ZTAPIImageProtocolContract) bool {
	if price.Modality != ztapiMediaModalityImage || len(price.Rules) != len(ztapiYunxinImageOfficialTokenPrices20261211) ||
		contract.Version != ZTAPIImageProtocolContractVersionV3 || !IsZTAPIYunxinImageUsageProtocol(contract) ||
		validateZTAPIYunxinImageProtocol20261211(contract) != nil {
		return false
	}
	seen := make(map[string]bool, len(price.Rules))
	for _, rule := range price.Rules {
		bucket := rule.Conditions["token_bucket"]
		if ztapiYunxinImageOfficialTokenPrices20261211[bucket] == "" || seen[bucket] || len(rule.Conditions) != 1 || rule.ID != bucket ||
			rule.BillingUnit != ZTAPIMediaBillingUnitUSDPerMillionTokens || len(rule.SaleUSD) != 1 || len(rule.CostUSD) != 1 ||
			rule.SaleUSD[bucket] == "" || rule.CostUSD[bucket] == "" {
			return false
		}
		seen[bucket] = true
	}
	return true
}

func IsZTAPIYunxinImageRoute20261211(channel int, baseURL string, source string, physical string) bool {
	return channel == 2 && (baseURL == "https://ai.yunxinapi.com/hub" || baseURL == "https://ai.yunxinapi.com/hub/") &&
		physical != "" && physical == ZTAPIYunxinImagePhysicalModel20261211(source)
}

type ZTAPIYunxinImageVerifiedTier struct {
	Size            string
	AspectRatio     string
	Quality         string
	AllowGeneration bool
	AllowEdit       bool
}

var ztapiYunxinStandardRatios = map[string]string{
	"1024x1024": "1:1",
	"1024x1536": "2:3",
	"1536x1024": "3:2",
}

var ztapiYunxinCustom25Ratios = map[string]string{
	"864x1536":  "9:16",
	"1152x2048": "9:16",
	"1536x864":  "16:9",
	"2048x1152": "16:9",
	"960x1280":  "3:4",
	"1152x1536": "3:4",
	"1280x960":  "4:3",
	"1536x1152": "4:3",
}

func buildZTAPIYunxinImageVerifiedMatrixUnsealed(source string, tiers []ZTAPIYunxinImageVerifiedTier) (ZTAPIImageProtocolContract, error) {
	if ZTAPIYunxinImagePhysicalModel20261211(source) == "" || len(tiers) == 0 || len(tiers) > 64 {
		return ZTAPIImageProtocolContract{}, errors.New("unverified Yunxin image tier matrix")
	}
	contract := ztapiYunxinImageMultiRefProtocol20261211(source)
	var sizes []string
	seenSize := map[string]bool{}
	var qualities []string
	seenQuality := map[string]bool{}
	seenPair := map[string]bool{}
	contract.Capabilities.RenderOptions = nil
	contract.Reservations = nil
	anyEdit := false
	for _, t := range tiers {
		if t.Quality != "low" && t.Quality != "medium" && t.Quality != "high" {
			return ZTAPIImageProtocolContract{}, errors.New("unverified Yunxin image quality")
		}
		ratio, stdOK := ztapiYunxinStandardRatios[t.Size]
		if !stdOK {
			if source == "gpt-image-2" {
				return ZTAPIImageProtocolContract{}, errors.New("gpt-image-2 does not support custom pixel sizes")
			}
			var customOK bool
			ratio, customOK = ztapiYunxinCustom25Ratios[t.Size]
			if !customOK {
				return ZTAPIImageProtocolContract{}, errors.New("unverified Yunxin custom pixel size")
			}
		}
		if t.AspectRatio != "" && t.AspectRatio != ratio {
			return ZTAPIImageProtocolContract{}, errors.New("aspect ratio mismatches verified pixel size")
		}
		if !t.AllowGeneration && !t.AllowEdit {
			return ZTAPIImageProtocolContract{}, errors.New("verified tier must allow generation or edit")
		}
		pairKey := t.Size + "\x00" + t.Quality
		if seenPair[pairKey] {
			return ZTAPIImageProtocolContract{}, errors.New("duplicate Yunxin image tier")
		}
		seenPair[pairKey] = true
		if !seenSize[t.Size] {
			seenSize[t.Size] = true
			sizes = append(sizes, t.Size)
		}
		if !seenQuality[t.Quality] {
			seenQuality[t.Quality] = true
			qualities = append(qualities, t.Quality)
		}
		contract.Capabilities.RenderOptions = append(contract.Capabilities.RenderOptions,
			ZTAPIImageRenderOption{AspectRatio: ratio, Resolution: t.Quality, Size: t.Size, Quality: t.Quality})
		if t.AllowGeneration {
			contract.Reservations = append(contract.Reservations, ZTAPIImageReservationAuthority{
				Size: t.Size, Quality: t.Quality, ResponseFormat: "b64_json", N: 1, Operation: "generation",
				MaximumDimensions: map[string]string{"text_input": "32000", "image_input": "0", "image_output": "8192"},
			})
		}
		if t.AllowEdit {
			anyEdit = true
			contract.Reservations = append(contract.Reservations, ZTAPIImageReservationAuthority{
				Size: t.Size, Quality: t.Quality, ResponseFormat: "b64_json", N: 1, Operation: "edit",
				MaximumDimensions: map[string]string{"text_input": "32000", "image_input": "65536", "image_output": "8192"},
			})
		}
	}
	if anyEdit {
		for _, t := range tiers {
			if !t.AllowGeneration || !t.AllowEdit {
				return ZTAPIImageProtocolContract{}, errors.New("edit-capable Yunxin V3 contract requires both generation and edit verification per admitted tier")
			}
		}
	}
	contract.Capabilities.Sizes = sizes
	contract.Capabilities.Qualities = qualities
	contract.Capabilities.SupportsEdits = anyEdit
	if !anyEdit {
		contract.Edit = nil
	}
	return contract, nil
}

// BuildZTAPIYunxinImageVerifiedMatrixProtocol20270101 builds a V3 multi-ref
// protocol restricted to an explicitly probe-verified (size, quality, operation)
// matrix. Custom OpenAI 16px sizes are permitted only on 2.5 Flare/Sunburst,
// never on gpt-image-2.
func BuildZTAPIYunxinImageVerifiedMatrixProtocol20270101(source string, tiers []ZTAPIYunxinImageVerifiedTier) (ZTAPIImageProtocolContract, string, error) {
	contract, err := buildZTAPIYunxinImageVerifiedMatrixUnsealed(source, tiers)
	if err != nil {
		return ZTAPIImageProtocolContract{}, "", err
	}
	return SealZTAPIImageProtocolContract(contract)
}

func matchesZTAPIYunxinImageVerifiedMatrix20270101(contract ZTAPIImageProtocolContract) bool {
	if !IsZTAPIYunxinImageUsageProtocol(contract) || contract.Version != ZTAPIImageProtocolContractVersionV3 || len(contract.Capabilities.RenderOptions) == 0 {
		return false
	}
	opMap := map[string][2]bool{}
	for _, r := range contract.Reservations {
		key := r.Size + "\x00" + r.Quality
		flags := opMap[key]
		if r.Operation == "generation" {
			flags[0] = true
		} else if r.Operation == "edit" {
			flags[1] = true
		} else {
			return false
		}
		opMap[key] = flags
	}
	tiers := make([]ZTAPIYunxinImageVerifiedTier, 0, len(contract.Capabilities.RenderOptions))
	for _, opt := range contract.Capabilities.RenderOptions {
		flags := opMap[opt.Size+"\x00"+opt.Quality]
		tiers = append(tiers, ZTAPIYunxinImageVerifiedTier{
			Size: opt.Size, AspectRatio: opt.AspectRatio, Quality: opt.Quality,
			AllowGeneration: flags[0], AllowEdit: flags[1],
		})
	}
	expected, err := buildZTAPIYunxinImageVerifiedMatrixUnsealed(contract.ProviderModel, tiers)
	if err != nil {
		return false
	}
	expected.EvidenceHash = ""
	return matchesZTAPIYunxinImageV3(contract, expected)
}

// The alternate wire name is only permitted with the exact replayed selector and evidence schema.
func validateZTAPIYunxinImageProtocol20261211(contract ZTAPIImageProtocolContract) error {
	if contract.UpstreamModel == "" {
		return nil
	}
	if !IsZTAPIYunxinImageUsageProtocol(contract) {
		return errors.New("unverified Yunxin image wire model")
	}
	contract.EvidenceHash = ""
	if contract.Version == ZTAPIImageProtocolContractVersionV3 {
		if matchesZTAPIYunxinImageV3(contract, ztapiYunxinImageFullTierProtocol20261211(contract.ProviderModel)) ||
			matchesZTAPIYunxinImageV3(contract, ztapiYunxinImageMultiRefProtocol20261211(contract.ProviderModel)) ||
			(contract.ProviderModel == "gpt-image-2.5-sunburst" && matchesZTAPIYunxinImageV3(contract, ztapiSunburstLandscapeProtocol20261219())) ||
			matchesZTAPIYunxinImageVerifiedMatrix20270101(contract) {
			return nil
		}
	} else if reflect.DeepEqual(contract, ztapiYunxinImageProtocol20261211(contract.ProviderModel)) {
		return nil
	}
	return errors.New("Yunxin image protocol differs from the frozen contract for its version")
}

func matchesZTAPIYunxinImageV3(contract, expected ZTAPIImageProtocolContract) bool {
	return normalizeZTAPIImageCapabilities(&expected.Capabilities) == nil &&
		normalizeAndValidateZTAPIImageReservations(&expected) == nil && reflect.DeepEqual(contract, expected)
}

// IsZTAPIYunxinImageMultiRefProtocol20261211 recognizes only the exact new V3 shape.
func IsZTAPIYunxinImageMultiRefProtocol20261211(contract ZTAPIImageProtocolContract) bool {
	contract.EvidenceHash = ""
	return IsZTAPIYunxinImageUsageProtocol(contract) && contract.Edit != nil && contract.Edit.MaxInputFiles == 10 &&
		(matchesZTAPIYunxinImageV3(contract, ztapiYunxinImageMultiRefProtocol20261211(contract.ProviderModel)) ||
			contract.ProviderModel == "gpt-image-2.5-sunburst" && matchesZTAPIYunxinImageV3(contract, ztapiSunburstLandscapeProtocol20261219()) ||
			matchesZTAPIYunxinImageVerifiedMatrix20270101(contract))
}

func ZTAPIYunxinImageOfficialTokenPrices20261211() map[string]string {
	return maps.Clone(ztapiYunxinImageOfficialTokenPrices20261211)
}

var ztapiYunxinImageOfficialTokenPrices20261211 = map[string]string{
	"text_input": "5", "text_cached_input": "1.25", "image_input": "8", "image_cached_input": "2", "image_output": "30",
}
