package telegram

import "github.com/QuantumNous/new-api/support"

type modelRoute struct {
	provider        support.Provider
	channelID       int
	model, supplier string
	vision          bool
}

func (w *Worker) routeFor(row inbox) modelRoute {
	if row.IsGroup && w.cfg.GrayChatID < 0 && row.ChatID == w.cfg.GrayChatID {
		return modelRoute{provider: w.cfg.GrayProvider, channelID: w.cfg.GrayChannelID, model: w.cfg.GrayModel, supplier: w.cfg.GraySupplier, vision: true}
	}
	return modelRoute{provider: w.provider, channelID: w.cfg.ChannelID, model: w.cfg.Model, supplier: w.cfg.Supplier, vision: w.cfg.VisionEnabled}
}
