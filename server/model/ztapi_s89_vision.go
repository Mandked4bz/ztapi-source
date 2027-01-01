package model

import "github.com/QuantumNous/new-api/types"

func (p ZTAPIRuntimePublication) VisionInlineInputChannelIDs() []int {
	if p.QianxingCostSourceID > 0 && types.QianxingGeminiBinding(p.SourceModel, p.PublicName, p.AllowedChannelIDs) {
		return []int{types.QianxingGeminiChannel}
	}
	return nil
}
