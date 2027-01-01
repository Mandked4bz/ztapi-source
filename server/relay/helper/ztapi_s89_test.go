package helper

import (
	"bytes"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"net/http/httptest"
	"testing"
)

func TestS89Reserve(t *testing.T) {
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	s := &relaycommon.ZTAPIPublicationSnapshot{PublicName: "zt-gemini-4-hydrogen", SourceModel: "gemini-4-hydrogen", QianxingCostSourceID: 2, AllowedChannelIDs: []int{15}, Modality: "text", InputPricePerMillion: 2, OutputPricePerMillion: 10, BillingDimensions: []string{"input_tokens", "output_tokens", "cache_read", "cache_write"}, CacheReadRatio: 0.05, CacheCreationRatio: 1.25, CacheCreation5mRatio: 1, CacheCreation1hRatio: 1, ImageRatio: 1, AudioRatio: 1, AudioCompletionRatio: 1}
	price := func(n int) int {
		limit := uint(n)
		info := &relaycommon.RelayInfo{OriginModelName: s.PublicName, Request: &dto.GeneralOpenAIRequest{MaxTokens: &limit}, ZTAPIPublicationSnapshot: s}
		info.SetEstimatePromptTokens(1000)
		p, err := ModelPriceHelper(ctx, info, 1000, &types.TokenCountMeta{MaxTokens: n})
		if err != nil {
			t.Fatal(err)
		}
		return p.QuotaToPreConsume
	}
	a, b, c := price(64), price(1024), price(2048)
	if a != 6120 || b != a || c != 11240 {
		t.Fatal(a, b, c)
	}
}

func TestS89Wire(t *testing.T) {
	for _, m := range []string{"gemini-4-hydrogen", "gemini-helium", "gemini-4-neon"} {
		s := &relaycommon.ZTAPIPublicationSnapshot{PublicName: "zt-" + m, SourceModel: m, QianxingCostSourceID: 2, AllowedChannelIDs: []int{15}}
		info := &relaycommon.RelayInfo{ZTAPIPublicationSnapshot: s}
		for _, f := range []types.RelayFormat{types.RelayFormatOpenAI, types.RelayFormatOpenAIResponses, types.RelayFormatClaude} {
			wire := []byte(`{"max_tokens":64,"max_output_tokens":64}`)
			got := applyZTAPIReasoningOutputFloor(info, bytes.Clone(wire), f)
			if !bytes.Equal(got, wire) || info.ZTAPIReasoningOutputBudget != 0 {
				t.Fatal("client cap changed")
			}
		}
	}
}
