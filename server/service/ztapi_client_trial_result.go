package service

import (
	"context"
	"encoding/json"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"strings"

	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

// Observe only validated, successfully written native frames. A completed
// generation is a server-side result, not an acknowledgement by the desktop.
func TrialResultObserver(info *relaycommon.RelayInfo) func(*dto.ResponsesStreamResponse) {
	s, ok := info.Billing.(*ztapiDurableBilling)
	if !ok || s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.attempt
	if a == nil || a.TrialGrantID <= 0 || a.ChannelID != 13 || a.Protocol != "/v1/responses" || a.Attempt != 1 {
		return nil
	}
	var id string
	var result, blocked bool
	return func(event *dto.ResponsesStreamResponse) {
		r := event.Response
		if r != nil && id != "" && r.ID != id {
			blocked = true
		}
		switch event.Type {
		case "response.queued", "response.created":
			if r != nil && strings.HasPrefix(r.ID, "resp_") && len(r.ID) > 5 && safeUpstreamRequestID(r.ID) {
				id = r.ID
			} else {
				blocked = true
			}
		case "response.refusal.delta", "response.refusal.done":
			blocked = true
		case "response.output_text.delta":
			result = result || id != "" && strings.TrimSpace(event.Delta) != ""
		case dto.ResponsesOutputTypeItemDone:
			if id != "" && event.Item != nil {
				inspectTrialItem(event.Item, &result, &blocked)
			}
		case "response.completed":
			if blocked || r == nil || id == "" || r.ID != id || string(r.Status) != `"completed"` ||
				r.Usage == nil || r.Usage.OutputTokens <= 0 {
				return
			}
			for i := range r.Output {
				inspectTrialItem(&r.Output[i], &result, &blocked)
			}
			if result && !blocked {
				s.mu.Lock()
				defer s.mu.Unlock()
				if s.attempt == a && !s.safetyOutcome {
					s.trialResultGrantID = a.TrialGrantID
				}
			}
		}
	}
}

func inspectTrialItem(item *dto.ResponsesOutput, result, blocked *bool) {
	if item.Status != "" && item.Status != "completed" {
		return
	}
	switch item.Type {
	case "message":
		for _, part := range item.Content {
			if part.Type == "refusal" {
				*blocked = true
			}
			if item.Role == "assistant" && part.Type == "output_text" && strings.TrimSpace(part.Text) != "" {
				*result = true
			}
		}
	case "function_call":
		args := strings.TrimSpace(item.ArgumentsString())
		if strings.TrimSpace(item.CallId) != "" && strings.TrimSpace(item.Name) != "" &&
			strings.HasPrefix(args, "{") && json.Valid([]byte(args)) {
			*result = true
		}
	}
}

const trialDeliveryKey = "ztapi.trial.deliverable"

type trialDelivery struct {
	op                 string
	user, token, grant int
}

func HasTrialDelivery(c *gin.Context) bool {
	_, ok := c.Get(trialDeliveryKey)
	return ok
}

// Called once by the originating WB relay, never from replay or recovery.
func ActivateDeliveredTrial(c *gin.Context, hold string, written bool) error {
	v, _ := c.Get(trialDeliveryKey)
	proof, ok := v.(trialDelivery)
	if !ok || proof.op != hold || proof.user != c.GetInt("id") || proof.token != c.GetInt("token_id") {
		return nil
	}
	c.Set(trialDeliveryKey, nil)
	ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 2*time.Second)
	defer cancel()
	if !written {
		// Append succeeded, but eviction or a missing prefix would still
		// make /subscribe unusable. Check the same snapshot as the subscriber.
		snap, err := ActiveWorkbenchStreamStore().ReadAfter(ctx, hold, 0)
		if err != nil {
			return err
		}
		if !snap.Exists || snap.Evicted || snap.State != WorkbenchStreamStateCompleted ||
			len(snap.Frames) == 0 || len(snap.Frames) != snap.MaxSeq {
			return nil
		}
		for i, frame := range snap.Frames {
			if frame.Seq != i+1 || frame.Raw == "" || frame.Terminal != (i == len(snap.Frames)-1) {
				return nil
			}
		}
	}
	return model.ActivateDeliveredTrial(ctx, hold, proof.user, proof.token, proof.grant)
}
