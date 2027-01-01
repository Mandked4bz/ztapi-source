package helper

import (
	"bytes"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"testing"
)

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
