package types

// Only these physical mappings have input-inclusive automatic cache writes.
// An empty route is never authorization to reinterpret a write counter.
func ZTAPIYunxinAutoCacheRoute(source string) (physical string, responses bool) {
	switch source {
	case "kimi-k3.1-pro", "kimi-k3.1-pro-highspeed", "deepseek-v4-pro", "deepseek-v4-flash":
		return source + "-prime", false
	case "glm-5", "glm-5.1", "glm-5.2", "glm-5.3", "glm-5.3-flash":
		return source, false
	case "gpt-5.6-luna", "gpt-6-luna", "gpt-6.1-terra":
		return source + "-hc", true
	}
	return "", false
}
