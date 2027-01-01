package service

import (
	"context"
	"encoding/base64"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/types"
	"strings"
	"testing"
)

func TestS89Workbench(t *testing.T) {
	for _, m := range []string{"gemini-4-hydrogen", "gemini-helium", "gemini-4-neon"} {
		for _, proto := range []string{"responses", "messages"} {
			var format types.RelayFormat = types.RelayFormatOpenAIResponses
			name := "input_text"
			if proto == "messages" {
				format = types.RelayFormatClaude
				name = "text"
			}
			s, _ := workbenchVisionPolicy(t, format)
			s.SourceModel = m
			s.PublicName = "zt-" + m
			s.AllowedChannelIDs = []int{15}
			s.QianxingCostSourceID = 2
			s.VisionInlineInputChannelIDs = []int{15}
			s.BillingDimensions = append(s.BillingDimensions, "cache_read", "cache_write")
			s.SaleUSD["cache_read"] = "0.05"
			s.SaleUSD["cache_write"] = "1.25"
			e := model.ZTAPIWorkbenchExecution{Role: "project", SourceModel: m, UpstreamModel: m, ClientProtocol: proto, UpstreamProtocol: "chat-completions", PinnedChannelID: 15, PinnedUpstreamOrigin: types.QianxingGeminiOrigin, PriceSourceID: 1, PriceSourceVersion: 1, ImageInputs: model.ZTAPIWorkbenchInlineImageInputs, MaxInputTokensPerImage: 12288, ReceiptSHA256: strings.Repeat("a", 64), ImageReceiptSHA256: model.QianxingWorkbenchImageReceipt(m)}
			if !model.ApprovedWorkbenchVisionReceipt(s.PublicName, 15, 1, 1, e) {
				t.Fatal("vision proof")
			}
			invalid := e
			invalid.ImageReceiptSHA256 = strings.Repeat("b", 64)
			if model.ApprovedWorkbenchVisionReceipt(s.PublicName, 15, 1, 1, invalid) {
				t.Fatal("wrong vision proof")
			}
			invalid = e
			invalid.MaxInputTokensPerImage = 12287
			if model.ApprovedWorkbenchVisionReceipt(s.PublicName, 15, 1, 1, invalid) {
				t.Fatal("under-reserved")
			}
			if f, ok := model.ApprovedJointPlatformExecutionPin(s.PublicName, 15, e.PinnedUpstreamOrigin, e); !ok || f != model.ZTAPIProviderGoogle {
				t.Fatal(proto, "pin")
			}
			if _, ok := model.ApprovedJointPlatformExecutionPin(s.PublicName, 14, e.PinnedUpstreamOrigin, e); ok {
				t.Fatal("cross route")
			}
			cap, ok := ZTAPIWorkbenchImageCapabilityForContext(model.WithZTAPIWorkbenchExecution(context.Background(), e), s, format)
			if !ok {
				t.Fatal(proto, "capability")
			}
			img := base64.StdEncoding.EncodeToString(workbenchVisionPNG(t, 1, 1))
			wire := workbenchVisionWire(format, `{"type":"`+name+`","text":"`+strings.Repeat("<>&", 1500)+`"}`, workbenchVisionBlock(format, "image/png", img))
			wire = []byte(strings.Replace(string(wire), workbenchVisionPublic, s.PublicName, 1))
			a, err := ZTAPIWorkbenchAuthorizeImageWire(wire, s, format, cap)
			if err != nil || a.BodySHA256 != common.HashZTAPIKey(string(wire)) || a.MaxOutput != 64 || a.outboundNonImageMax < len(wire)+20000 || a.ReservedQuota <= a.entryQuota {
				t.Fatalf("%s authorization rejected: %v %+v", proto, err, a)
			}
			q1, err := ZTAPIWorkbenchQuote(s, 128, 64)
			q2, err2 := ZTAPIWorkbenchQuote(s, 128, 1024)
			if err != nil || err2 != nil || q1 != q2 || q1 <= 0 {
				t.Fatal("floor")
			}
		}
	}
}
