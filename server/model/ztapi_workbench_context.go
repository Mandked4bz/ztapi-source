package model

// WorkbenchPublishedContext is the publisher's model capacity. It is metadata,
// not an attestation that every reseller route accepts that much input.
func WorkbenchPublishedContext(source string) int {
	switch source {
	case "claude-opus-5-6", "claude-sonnet-5-6":
		// The supplier does not advertise a window or output ceiling.
		// The probe's max_tokens is not evidence of model capacity.
		return 0
	case "claude-fable-5", "claude-fable-5-1", "claude-fable-5-2", "claude-haiku-5-5",
		"claude-opus-4-6", "claude-opus-4-7", "claude-opus-4-8", "claude-opus-5", "claude-opus-5-5",
		"claude-sonnet-4-6", "claude-sonnet-5", "claude-sonnet-5-5":
		return 1_000_000
	case "claude-haiku-4-5-20251001", "glm-5", "glm-5.1", "glm-5.2", "glm-5.3-flash":
		return 200_000
	case "gpt-6.1-sol", "gpt-6.1-terra", "gpt-6.2-astra", "gpt-6.2-sol":
		return 1_050_000
	case "deepseek-v4-flash", "deepseek-v4-pro", "deepseek-v4.1-flash", "glm-5.3":
		return 1_048_576
	case "kimi-k2.5", "kimi-k2.6", "kimi-k2.7-code", "kimi-k3", "kimi-k3.1-pro", "kimi-k3.1-pro-highspeed":
		return 262_144
	default:
		return 0
	}
}
