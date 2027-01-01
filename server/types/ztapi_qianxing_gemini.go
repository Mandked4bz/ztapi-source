package types

// Reserved for the isolated candidate; this is not a channel registration.
const QianxingGeminiChannel = 15
const QianxingGeminiGroup = "gemini-4（更稳定点）"
const QianxingGeminiOrigin = "https://fast.qianxing.pro"

func IsQianxingGemini(source string) bool {
	switch source {
	case "gemini-4-hydrogen", "gemini-helium", "gemini-4-neon":
		return true
	}
	return false
}

func QianxingGeminiBinding(source, public string, channels []int) bool {
	return len(channels) == 1 && channels[0] == QianxingGeminiChannel && IsQianxingGemini(source) && public == "zt-"+source
}
