package config

import "testing"

// nonChatOutputAboveContext lists the capability rows whose declared max
// output exceeds their context window. Every one is a non-chat model whose
// output is not text in the input's token space, so models.dev's two limits
// are legitimately incomparable. A CHAT row in this shape would mean a bad
// sync and must fail the pin below.
var nonChatOutputAboveContext = map[string]string{
	"canopylabs/orpheus-arabic-saudi":  "TTS: 4000-token prompt, 50000 audio tokens",
	"canopylabs/orpheus-v1-english":    "TTS: 4000-token prompt, 50000 audio tokens",
	"cohere-embed-v3-english":          "embeddings: 512-token input, 1024-dimension output",
	"cohere-embed-v3-multilingual":     "embeddings: 512-token input, 1024-dimension output",
	"gemini-2.5-flash-preview-tts":     "TTS: 8192-token prompt, 16384 audio tokens",
	"gemini-2.5-pro-preview-tts":       "TTS: 8192-token prompt, 16384 audio tokens",
	"gemini-3.1-flash-tts-preview":     "TTS: 8192-token prompt, 16384 audio tokens",
	"google/gemini-3.8-flash-lite-tts": "TTS: 8192-token prompt, 16384 audio tokens",
	"google/gemini-3.8-flash-tts":      "TTS: 8192-token prompt, 16384 audio tokens",
	"google/gemini-omni-1.2-flash":     "omni: 131072 input, 260640 output incl. audio/video",
}

// Only the known non-chat rows may declare a max output above their context
// window; such rows are deliberately not clamped (see the table header). The
// test is the decision's guard: a new row in this shape forces a conscious
// call - non-chat (add it here with the reason) or a bad sync (fix the row).
func TestMaxOutputWithinContextExceptNonChat(t *testing.T) {
	seen := map[string]bool{}
	for model, cap := range knownModelCapabilities {
		if cap.MaxOutputTokens <= cap.ContextWindow {
			continue
		}
		reason, listed := nonChatOutputAboveContext[model]
		if !listed {
			t.Errorf("%s declares max output %d above its context window %d: not a known non-chat row (bad sync? clamp or list it with a reason)", model, cap.MaxOutputTokens, cap.ContextWindow)
			continue
		}
		if reason == "" {
			t.Errorf("%s: the allowlist entry needs a reason", model)
		}
		seen[model] = true
	}
	for model := range nonChatOutputAboveContext {
		if !seen[model] {
			t.Errorf("%s is allowlisted but no longer exceeds its context window (or is gone): drop the entry", model)
		}
	}
}
