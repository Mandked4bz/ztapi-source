package model

import (
	"crypto/hmac"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const NanoPolicy = "qianxing_nano_square_v1"
const nanoProof = "5f22cdeb1431732df26abb8de286ab687bb8c2d11305830dc8dd38501d074005"

func nanoEvidenceForQuota(s *ZTAPIModelPublicationSnapshot, saleQuota int64) string {
	return fmt.Sprintf("nano-v1:%d:%d:%s:%d:%d:16:1024x1024:1:%d:100000:6.63:%s", s.ModelConfigID, s.ModelVersion, s.SourceModel, s.PriceSourceID, s.CreatedAt, saleQuota, nanoProof)
}

func nanoEvidence(s *ZTAPIModelPublicationSnapshot) string {
	return nanoEvidenceForQuota(s, NanoSaleQuota)
}

func nanoSpecEvidenceToken(spec NanoVerifiedSpec) string {
	ops := "gen"
	if spec.AllowGeneration && spec.AllowEdit {
		ops = "gen+edit"
	} else if spec.AllowEdit {
		ops = "edit"
	}
	return fmt.Sprintf("%s@%s@%s@%s@%d@%d@%s", spec.AspectRatio, spec.Resolution, spec.Size, spec.Quality, spec.SaleQuota, spec.SupplierQuota, ops)
}

func nanoEvidenceForSpecs(s *ZTAPIModelPublicationSnapshot, specs []NanoVerifiedSpec) (string, bool) {
	normalized, ok := NormalizeNanoVerifiedSpecs(specs)
	if !ok {
		return "", false
	}
	if len(normalized) == 1 && normalized[0].AspectRatio == "1:1" && normalized[0].Resolution == "1K" &&
		normalized[0].Size == "1024x1024" && normalized[0].Quality == "standard" &&
		normalized[0].SupplierQuota == NanoDefaultSupplierQuota && normalized[0].AllowGeneration && normalized[0].AllowEdit {
		return nanoEvidenceForQuota(s, normalized[0].SaleQuota), true
	}
	tokens := make([]string, 0, len(normalized))
	for _, spec := range normalized {
		tokens = append(tokens, nanoSpecEvidenceToken(spec))
	}
	return fmt.Sprintf("nano-v2:%d:%d:%s:%d:%d:16:%s:6.63:%s", s.ModelConfigID, s.ModelVersion, s.SourceModel, s.PriceSourceID, s.CreatedAt, strings.Join(tokens, ";"), nanoProof), true
}

func parseNanoEvidenceSpecs(s *ZTAPIModelPublicationSnapshot) ([]NanoVerifiedSpec, map[string]string, bool) {
	if strings.HasPrefix(s.ProfitEvidenceJSON, "nano-v1:") {
		parts := strings.Split(s.ProfitEvidenceJSON, ":")
		if len(parts) != 13 {
			return nil, nil, false
		}
		quota, err := strconv.ParseInt(parts[9], 10, 64)
		if err != nil || quota <= 0 || s.ProfitEvidenceJSON != nanoEvidenceForQuota(s, quota) {
			return nil, nil, false
		}
		saleUSD := decimal.NewFromInt(quota).Div(decimal.NewFromInt(500000)).String()
		spec, ok := DefaultNanoSquareSpec(saleUSD)
		if !ok || spec.SaleQuota != quota {
			return nil, nil, false
		}
		return []NanoVerifiedSpec{spec}, map[string]string{"image_count": spec.SaleUSD}, true
	}
	if !strings.HasPrefix(s.ProfitEvidenceJSON, "nano-v2:") {
		return nil, nil, false
	}
	prefix := fmt.Sprintf("nano-v2:%d:%d:%s:%d:%d:16:", s.ModelConfigID, s.ModelVersion, s.SourceModel, s.PriceSourceID, s.CreatedAt)
	suffix := ":6.63:" + nanoProof
	if !strings.HasPrefix(s.ProfitEvidenceJSON, prefix) || !strings.HasSuffix(s.ProfitEvidenceJSON, suffix) {
		return nil, nil, false
	}
	specBlock := strings.TrimSuffix(strings.TrimPrefix(s.ProfitEvidenceJSON, prefix), suffix)
	if specBlock == "" {
		return nil, nil, false
	}
	rawTokens := strings.Split(specBlock, ";")
	specs := make([]NanoVerifiedSpec, 0, len(rawTokens))
	for _, tok := range rawTokens {
		fields := strings.Split(tok, "@")
		if len(fields) != 7 {
			return nil, nil, false
		}
		wh := strings.Split(fields[2], "x")
		if len(wh) != 2 {
			return nil, nil, false
		}
		w, errW := strconv.Atoi(wh[0])
		h, errH := strconv.Atoi(wh[1])
		saleQuota, errSQ := strconv.ParseInt(fields[4], 10, 64)
		suppQuota, errPQ := strconv.ParseInt(fields[5], 10, 64)
		if errW != nil || errH != nil || errSQ != nil || errPQ != nil || saleQuota <= 0 || suppQuota <= 0 {
			return nil, nil, false
		}
		allowGen := fields[6] == "gen" || fields[6] == "gen+edit"
		allowEdit := fields[6] == "edit" || fields[6] == "gen+edit"
		if !allowGen && !allowEdit {
			return nil, nil, false
		}
		specs = append(specs, NanoVerifiedSpec{
			AspectRatio:     fields[0],
			Resolution:      fields[1],
			Size:            fields[2],
			Quality:         fields[3],
			Width:           w,
			Height:          h,
			SaleUSD:         decimal.NewFromInt(saleQuota).Div(decimal.NewFromInt(500000)).String(),
			SaleQuota:       saleQuota,
			SupplierQuota:   suppQuota,
			AllowGeneration: allowGen,
			AllowEdit:       allowEdit,
		})
	}
	normalized, ok := NormalizeNanoVerifiedSpecs(specs)
	if !ok {
		return nil, nil, false
	}
	rebuilt, ok := nanoEvidenceForSpecs(s, normalized)
	if !ok || rebuilt != s.ProfitEvidenceJSON {
		return nil, nil, false
	}
	rawJSON, err := json.Marshal(normalized)
	if err != nil {
		return nil, nil, false
	}
	return normalized, map[string]string{
		"image_count": normalized[0].SaleUSD,
		"specs_json":  string(rawJSON),
	}, true
}

func nanoPublication(db *gorm.DB, s *ZTAPIModelPublicationSnapshot) (p ZTAPIRuntimePublication, err error) {
	_, saleMap, specsOK := parseNanoEvidenceSpecs(s)
	if !NanoSKU(s.PublicName) || s.PublicName != "zt-"+s.SourceModel || s.PricePolicy != NanoPolicy || s.ModelConfigID <= 0 || s.PriceSourceID <= 0 || s.ModelVersion != 1 || s.CreatedAt <= 0 ||
		s.Protocol != ZTAPIProtocolOpenAICompatible || s.ProviderFamily != ZTAPIProviderGoogle || s.EnabledGroups != `["default"]` || s.AllowedChannelIDs != "[16]" ||
		s.QianxingCostSourceID != 0 || s.XcloudCostSourceID != 0 || s.TokenPriceRulesJSON != "" || s.ImageSaleContractJSON != "" || s.MediaPriceContractJSON != "" ||
		!specsOK {
		return p, ErrZTAPIProfitPricing
	}
	mac, e := ztapiProfitPublicationMAC(s.ProfitEvidenceJSON)
	if e != nil || !hmac.Equal([]byte(mac), []byte(s.ProfitEvidenceMAC)) {
		return p, ErrZTAPIProfitPricing
	}
	var c ZTAPIModelPriceSource
	if e = db.First(&c, s.PriceSourceID).Error; e != nil {
		return p, e
	}
	if c.SourceDocumentChecksum != nanoProof || c.SourceModel != s.SourceModel || c.ModelConfigID != s.ModelConfigID || c.Version != 1 || c.PricePolicy != NanoPolicy ||
		c.Currency != "CNY" || c.SpendTier != "nano-banana-pro" || c.BillingDimensions != `["image_count"]` || !ztapiSameDecimal(c.ImageUnitCost, "0.2") || !ztapiSameDecimal(c.PlatformCNYPerUnit, "6.63") || !ztapiSameDecimal(c.SaleMultiplier, "1") || !ztapiSameDecimal(s.SaleMultiplier, "1") {
		return p, ErrZTAPIProfitPricing
	}
	return ZTAPIRuntimePublication{Modality: ZTAPIModalityImage, PricePolicy: NanoPolicy, ModelConfigID: s.ModelConfigID, SnapshotID: s.ID, PriceSourceID: c.ID, PriceSourceVersion: c.Version, SaleMultiplier: "1", Version: s.ModelVersion, PublicName: s.PublicName, SourceModel: s.SourceModel, Protocol: s.Protocol, ProviderFamily: s.ProviderFamily, Groups: s.Groups(), AllowedChannelIDs: s.ChannelIDs(), BillingDimensions: []string{"image_count"}, SaleUSD: saleMap}, nil
}
