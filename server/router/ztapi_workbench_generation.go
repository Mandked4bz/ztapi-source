package router

import (
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func workbenchPinnedEfforts(pin WorkbenchAcceptanceModel) []string {
	if pin.Execution == nil {
		return nil
	}
	e := *pin.Execution
	e.PinnedChannelID = pin.ChannelID
	if _, ok := model.ApprovedJointPlatformExecutionPin(pin.Model, pin.ChannelID, pin.UpstreamOrigin, e); !ok {
		return nil
	}
	return model.ZTAPIWorkbenchGenerationEfforts(pin.Model, e)
}

func workbenchPinnedV2Efforts(pin WorkbenchAcceptanceModel) []string {
	if pin.Execution == nil {
		return nil
	}
	e := *pin.Execution
	e.PinnedChannelID = pin.ChannelID
	if _, ok := model.ApprovedJointPlatformExecutionPin(pin.Model, pin.ChannelID, pin.UpstreamOrigin, e); !ok {
		return nil
	}
	return model.ZTAPIWorkbenchGenerationEffortsV2(pin.Model, e)
}

func workbenchV2GenerationControls(pins map[string]WorkbenchAcceptanceModel) gin.H {
	responses := make(map[string][]string)
	messages := make(map[string][]string)
	for name, pin := range pins {
		if name != pin.Model || pin.Execution == nil {
			continue
		}
		efforts := workbenchPinnedV2Efforts(pin)
		if len(efforts) == 0 {
			continue
		}
		switch pin.Execution.ClientProtocol {
		case workbenchResponsesProtocol:
			responses[name] = efforts
		case workbenchMessagesProtocol:
			messages[name] = efforts
		}
	}
	return gin.H{"version": 2, "responses": responses, "messages": messages}
}

func workbenchV1GenerationControls(pins map[string]WorkbenchAcceptanceModel) gin.H {
	responses := make(map[string][]string)
	messages := make(map[string][]string)
	for name, pin := range pins {
		if name != pin.Model || len(workbenchPinnedEfforts(pin)) == 0 {
			continue
		}
		switch pin.Execution.ClientProtocol {
		case workbenchResponsesProtocol:
			responses[name] = []string{"reasoning"}
		case workbenchMessagesProtocol:
			messages[name] = []string{"thinking"}
		}
	}
	return gin.H{"version": 1, "responses": responses, "messages": messages}
}

func renderWorkbenchV1Manifest(c *gin.Context, manifest gin.H) {
	const maxManifestBytes = 4 * 1024
	wire, err := common.Marshal(manifest)
	if err == nil && len(wire) >= maxManifestBytes {
		if _, hasV2 := manifest["generation_controls_v2"]; hasV2 {
			delete(manifest, "generation_controls_v2")
			wire, err = common.Marshal(manifest)
		}
	}
	if err == nil && len(wire) >= maxManifestBytes {
		// The extension grants permissions. Omit it rather than truncating a
		// field or dropping a legacy protocol field.
		delete(manifest, "generation_controls")
		wire, err = common.Marshal(manifest)
	}
	if err != nil || len(wire) >= maxManifestBytes {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	c.Data(http.StatusOK, "application/json; charset=utf-8", wire)
}
