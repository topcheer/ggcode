package agent

import (
	"context"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/provider"
)

func (a *Agent) SetAuxModel(resolved *config.ResolvedEndpoint, model string) {
	if resolved == nil || model == "" || model == resolved.Model {
		return
	}
	clone := *resolved
	clone.Model = model
	a.auxResolved = &clone
	a.auxModelName = model
}

func (a *Agent) auxProviderFor() provider.Provider {
	if a.auxResolved == nil {
		return a.Provider()
	}
	if a.auxFailed {
		return a.Provider()
	}
	if a.auxProvider != nil {
		return a.auxProvider
	}
	p, err := provider.NewProvider(a.auxResolved)
	if err != nil {

		debug.Log("agent", "model routing: aux provider build failed for %q, falling back to main model: %v",
			a.auxModelName, err)
		a.auxFailed = true
		return a.Provider()
	}
	a.auxProvider = p
	debug.Log("agent", "model routing: auxiliary calls routed to %q (main: %q)",
		a.auxModelName, a.auxResolvedModelName())
	return p
}

func (a *Agent) auxResolvedModelName() string { return a.auxModelName }

// SummarizationProvider returns the provider compaction summaries should
// run on: the configured aux model when one is set (a fast, cheap model is
// usually enough for summarization), else the main model. Reactive
// compaction already routes through auxProviderFor; the manual /compact
// path used to hit the main provider directly, silently ignoring aux_model.
func (a *Agent) SummarizationProvider() provider.Provider { return a.auxProviderFor() }

func (a *Agent) auxChat(ctx context.Context, messages []provider.Message, tools []provider.ToolDefinition) (*provider.ChatResponse, error) {
	return a.auxProviderFor().Chat(ctx, messages, tools)
}
