package qximage

import (
	"bytes"
	"context"
	"encoding/base64"

	"github.com/QuantumNous/new-api/common"
)

// Only a frozen contract may opt into format negotiation. Never send this
// value as a content type, or derive requested dimensions from the response.
const NanoJPEGOrPNG = "image/jpeg,image/png"
const maxNanoWire = (maxBytes+2)/3*4 + (1 << 20)
const maxNanoThoughtSignature = 2 << 20

// validNanoThoughtSignature validates Google Gemini REST JSON Part.thoughtSignature
// (Proto3 bytes encoded as opaque Base64 / URL-safe Base64 ASCII) within a strict
// 2 MiB upper bound, without modifying, truncating, forging, or echoing it.
func validNanoThoughtSignature(sig string) bool {
	if len(sig) == 0 || len(sig) > maxNanoThoughtSignature {
		return false
	}
	for i := 0; i < len(sig); i++ {
		b := sig[i]
		if !((b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') ||
			b == '+' || b == '/' || b == '=' || b == '-' || b == '_') {
			return false
		}
	}
	return true
}

// DeliverNano accepts a single native result. Never return a supplier URI,
// untrusted error string, or an unverified fallback candidate.
func DeliverNano(ctx context.Context, c Contract, raw []byte) (Payload, error) {
	return deliverNano(ctx, c, raw, Fetch)
}

func deliverNano(ctx context.Context, c Contract, raw []byte, get func(context.Context, string, Contract) (Payload, error)) (Payload, error) {
	switch c.Model {
	case "nano-banana-pro", "nano-banana-3", "nano-banana-2.1", "nano-banana-2":
	default:
		return Payload{}, errDelivery
	}

	if c.Width < 1 || c.Height < 1 || c.Width > maxSide || c.Height > maxSide || c.Width*c.Height > maxPixels || c.Quality != "" ||
		(c.MIME != "image/jpeg" && c.MIME != "image/png" && c.MIME != NanoJPEGOrPNG) ||
		len(raw) > maxNanoWire || common.RejectDuplicateJsonObjectMembers(bytes.NewReader(raw)) != nil {
		return Payload{}, errDelivery
	}
	// Field names are case sensitive. Never let a second candidate or part
	// shadow a first one through encoding/json's case-insensitive struct mapping.
	var env map[string]any
	if common.Unmarshal(raw, &env) != nil || env["modelVersion"] != c.Model {
		return Payload{}, errDelivery
	}
	if _, bad := env["error"]; bad {
		return Payload{}, errDelivery
	}
	if value, exists := env["promptFeedback"]; exists {
		feedback, ok := value.(map[string]any)
		if !ok {
			return Payload{}, errDelivery
		}
		if reason, present := feedback["blockReason"]; present && reason != "" {
			return Payload{}, errDelivery
		}
	}
	candidates, _ := env["candidates"].([]any)
	if len(candidates) != 1 {
		return Payload{}, errDelivery
	}
	candidate, _ := candidates[0].(map[string]any)
	if candidate["finishReason"] != "STOP" {
		return Payload{}, errDelivery
	}
	if value, exists := candidate["safetyRatings"]; exists {
		ratings, ok := value.([]any)
		if !ok {
			return Payload{}, errDelivery
		}
		for _, entry := range ratings {
			rating, ok := entry.(map[string]any)
			if !ok {
				return Payload{}, errDelivery
			}
			if blocked, present := rating["blocked"]; present && blocked != false {
				return Payload{}, errDelivery
			}
		}
	}
	content, _ := candidate["content"].(map[string]any)
	parts, _ := content["parts"].([]any)
	var image Part
	totalSigBytes := 0
	for _, item := range parts {
		part, ok := item.(map[string]any)
		if !ok {
			return Payload{}, errDelivery
		}
		payloadKeys := 0
		for k := range part {
			switch k {
			case "thought", "thoughtSignature":
			case "text", "inlineData", "fileData":
				payloadKeys++
			default:
				return Payload{}, errDelivery
			}
		}
		// Never echo internal reasoning or use a thought as a deliverable.
		if v, ok := part["thought"]; ok {
			thought, valid := v.(bool)
			if !valid || (thought && part["text"] == nil) {
				return Payload{}, errDelivery
			}
		}
		if v, ok := part["thoughtSignature"]; ok {
			sig, valid := v.(string)
			if !valid || !validNanoThoughtSignature(sig) || totalSigBytes+len(sig) > maxNanoThoughtSignature {
				return Payload{}, errDelivery
			}
			totalSigBytes += len(sig)
		}
		if payloadKeys != 1 {
			return Payload{}, errDelivery
		}
		if _, hasText := part["text"]; hasText {
			if _, ok := part["text"].(string); !ok {
				return Payload{}, errDelivery
			}
			continue
		}
		if image.MIME != "" {
			return Payload{}, errDelivery
		}
		value, inline := part["inlineData"]
		if !inline {
			value = part["fileData"]
		}
		fields, _ := value.(map[string]any)
		if len(fields) != 2 {
			return Payload{}, errDelivery
		}
		image.MIME, _ = fields["mimeType"].(string)
		if (image.MIME != "image/jpeg" && image.MIME != "image/png") || (c.MIME != NanoJPEGOrPNG && c.MIME != image.MIME) {
			return Payload{}, errDelivery
		}
		if inline {
			image.Inline, _ = fields["data"].(string)
			if image.Inline == "" || len(image.Inline) > base64.StdEncoding.EncodedLen(maxBytes) {
				return Payload{}, errDelivery
			}
		} else {
			image.FileURI, _ = fields["fileUri"].(string)
			if !validURL(image.FileURI) {
				return Payload{}, errDelivery
			}
		}
	}
	if image.MIME == "" {
		return Payload{}, errDelivery
	}
	c.MIME = image.MIME
	if image.FileURI != "" {
		return get(ctx, image.FileURI, c)
	}
	return Deliver(ctx, c, c.Model, "", []Part{image})
}
