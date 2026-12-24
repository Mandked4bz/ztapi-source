package service

import (
	"encoding/json"
	"slices"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

type workbenchGenerationControl struct {
	effort string
	budget int
	mode   string
}

// A nil policy admits only legacy requests with no top-level control.
type workbenchGenerationWire struct {
	efforts          []string
	adaptiveEfforts  []string
	allowSummary     bool
	control          workbenchGenerationControl
	qianxingControls bool
}

func (w *workbenchGenerationWire) allowQianxingControls() bool { return w != nil && w.qianxingControls }

func (w *workbenchGenerationWire) reasoning(raw json.RawMessage) bool {
	if raw == nil {
		return true
	}
	obj := workbenchImageObject(raw, "effort")
	return obj != nil && w.setEffort(obj["effort"])
}

func (w *workbenchGenerationWire) setEffort(raw json.RawMessage) bool {
	effort := workbenchImageString(raw)
	if w == nil || effort == "" || !slices.Contains(w.efforts, effort) {
		return false
	}
	w.control.effort = effort
	return true
}

func (w *workbenchGenerationWire) thinking(raw, outputConfig json.RawMessage, maxTokens int) bool {
	if raw == nil {
		return outputConfig == nil
	}
	obj := workbenchImageObject(raw, "type", "budget_tokens", "display")
	if w == nil || obj == nil {
		return false
	}
	switch workbenchImageString(obj["type"]) {
	case "disabled":
		if len(obj) != 1 || outputConfig != nil || !slices.Contains(w.adaptiveEfforts, "none") {
			return false
		}
		w.control = workbenchGenerationControl{mode: "disabled", effort: "none"}
		return true
	case "adaptive":
		config := workbenchImageObject(outputConfig, "effort")
		effort := workbenchImageString(config["effort"])
		switch effort {
		case "low", "medium", "high", "max":
		default:
			return false
		}
		summarized := w.allowSummary && len(obj) == 2 && workbenchImageString(obj["display"]) == "summarized"
		if (len(obj) != 1 && !summarized) || !slices.Contains(w.adaptiveEfforts, effort) {
			return false
		}
		w.control = workbenchGenerationControl{mode: "adaptive", effort: effort}
		return true
	case "enabled":
		if outputConfig != nil || len(obj) != 2 || obj["display"] != nil {
			return false
		}
	default:
		return false
	}
	var budget int
	if common.Unmarshal(obj["budget_tokens"], &budget) != nil || budget >= maxTokens {
		return false
	}
	if !w.allowsBudget(budget) {
		return false
	}
	w.control.budget = budget
	return true
}

func (w *workbenchGenerationWire) allowsBudget(budget int) bool {
	effort := workbenchThinkingBudgetEffort(budget)
	return effort != "" && slices.Contains(w.efforts, effort)
}

func workbenchThinkingBudgetEffort(budget int) string {
	switch budget {
	case 1024:
		return "low"
	case 2048:
		return "medium"
	case 4096:
		return "high"
	default:
		return ""
	}
}

func (control workbenchGenerationControl) outboundWire() workbenchGenerationWire {
	if control.mode != "" {
		return workbenchGenerationWire{adaptiveEfforts: []string{control.effort}, allowSummary: control.mode == "adaptive"}
	}
	effort := control.effort
	if control.budget != 0 {
		effort = workbenchThinkingBudgetEffort(control.budget)
	}
	if effort == "" {
		return workbenchGenerationWire{}
	}
	return workbenchGenerationWire{efforts: []string{effort}}
}

func workbenchGenerationEfforts(snapshot *relaycommon.ZTAPIPublicationSnapshot, e model.ZTAPIWorkbenchExecution, protocol types.RelayFormat) []string {
	if !workbenchExecutionMatchesSnapshot(e, snapshot) || e.PinnedChannelID <= 0 ||
		snapshot.PriceSourceID <= 0 || snapshot.PriceSourceVersion == 0 ||
		e.IsRC39VisionMetering() || e.ImageProbeBodySHA256 != "" {
		return nil
	}
	switch protocol {
	case types.RelayFormatClaude:
		if e.ClientProtocol != "messages" || e.UpstreamProtocol != "messages" {
			return nil
		}
	case types.RelayFormatOpenAIResponses:
		if e.ClientProtocol != "responses" || (e.UpstreamProtocol != "responses" && e.UpstreamProtocol != "chat-completions") {
			return nil
		}
	default:
		return nil
	}
	return model.ZTAPIWorkbenchGenerationEffortsV2(snapshot.PublicName, e)
}

func newWorkbenchGenerationWire(snapshot *relaycommon.ZTAPIPublicationSnapshot, e model.ZTAPIWorkbenchExecution, protocol types.RelayFormat) workbenchGenerationWire {
	efforts := workbenchGenerationEfforts(snapshot, e, protocol)
	if protocol == types.RelayFormatClaude {
		return workbenchGenerationWire{adaptiveEfforts: efforts, allowSummary: len(efforts) > 0 && types.IsZTAPIQianxingClaude56(e.SourceModel)}
	}
	return workbenchGenerationWire{efforts: efforts, qianxingControls: snapshot != nil &&
		workbenchExecutionMatchesSnapshot(e, snapshot) && e.AllowsQianxingResponsesControls(snapshot.PublicName)}
}

func workbenchGenerationForContext(c *gin.Context, snapshot *relaycommon.ZTAPIPublicationSnapshot, protocol types.RelayFormat) workbenchGenerationWire {
	if c == nil || c.Request == nil || IsZTAPIWorkbenchOpusBeta(c) {
		return workbenchGenerationWire{}
	}
	e, _ := model.ZTAPIWorkbenchExecutionFromContext(c.Request.Context())
	return newWorkbenchGenerationWire(snapshot, e, protocol)
}
