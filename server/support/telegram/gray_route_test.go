package telegram

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/support"
)

type routeTestProvider struct{ id int }

func (*routeTestProvider) Complete(context.Context, support.ProviderInput) (support.ProviderResult, error) {
	return support.ProviderResult{}, nil
}

func TestGrayRouteIsBoundToExactlyOneGroup(t *testing.T) {
	old, canary := &routeTestProvider{1}, &routeTestProvider{2}
	w := Worker{provider: old, cfg: Config{Model: "legacy", ChannelID: 8, Supplier: "xcloud", GrayChatID: -42, GrayProvider: canary, GrayChannelID: 4, GrayModel: support.HaikuModel, GraySupplier: "xcloud"}}
	for _, row := range []inbox{{ChatID: -41, IsGroup: true}, {ChatID: 123, IsGroup: false}, {ChatID: -42, IsGroup: false}} {
		r := w.routeFor(row)
		if r.provider != old || r.model != "legacy" || r.channelID != 8 {
			t.Fatal("changed non-canary route")
		}
	}
	r := w.routeFor(inbox{ChatID: -42, IsGroup: true})
	if r.provider != canary || r.model != "claude-haiku-5-5" || !r.vision || r.channelID != 4 {
		t.Fatal("canary route mismatch")
	}
}
