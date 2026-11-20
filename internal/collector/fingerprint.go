package collector

import "strings"

// clientRules map a fragment of a User-Agent to a client family. The first
// match wins, so the specific agents come before the libraries they are
// built on. The label is a hint read from a header the client chose to send,
// not an identification.
var clientRules = []struct{ needle, family string }{
	{"claude", "claude"},
	{"anthropic", "claude"},
	{"chatgpt", "openai"},
	{"gptbot", "openai"},
	{"oai-searchbot", "openai"},
	{"openai", "openai"},
	{"perplexity", "perplexity"},
	{"gemini", "google"},
	{"google-extended", "google"},
	{"googleother", "google"},
	{"mistralai", "mistral"},
	{"meta-externalagent", "meta"},
	{"bytespider", "bytedance"},
	{"langchain", "langchain"},
	{"headlesschrome", "headless-browser"},
	{"playwright", "headless-browser"},
	{"puppeteer", "headless-browser"},
	{"python-requests", "python"},
	{"python-httpx", "python"},
	{"aiohttp", "python"},
	{"python-urllib", "python"},
	{"node-fetch", "node"},
	{"undici", "node"},
	{"axios", "node"},
	{"node", "node"},
	{"go-http-client", "go"},
	{"curl", "curl"},
	{"wget", "wget"},
	{"mozilla", "browser"},
}

// Fingerprint labels the client family from its User-Agent.
func Fingerprint(userAgent string) string {
	ua := strings.ToLower(strings.TrimSpace(userAgent))
	if ua == "" {
		return "none"
	}
	for _, r := range clientRules {
		if strings.Contains(ua, r.needle) {
			return r.family
		}
	}
	return "other"
}
