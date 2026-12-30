package main

// Remote slash commands over IM in the opentui frontend.
//
// The legacy TUI routed every IM "/xxx" through the shared im registry
// (internal/im/slash_*.go): /mode kept the im.remote_dangerous_commands gate
// (#2185), the sender got a receipt on the channel, and TUI-only commands were
// refused with a notice. tui2 fed IM slash commands straight into the local
// dispatcher, so a bound IM user could switch to bypass with no confirmation
// and /quit the TUI (tui2-retirement audit F6 / S3#21 / S3#22). This file
// wires the same registry in front of the local dispatcher.

import (
	"fmt"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/im"
)

// tui2RemoteSlashOptions wires the opentui runtime into the IM slash registry.
type tui2RemoteSlashOptions struct {
	Manager    *im.Manager
	Agent      func() *agent.Agent
	WorkingDir string
	Config     *config.Config
	// SwitchMode applies /mode through the frontend's own path so the header
	// and status reflect the new mode (Shell.SetPermissionModeExternal).
	SwitchMode func(mode string) error
	// ApplyModelSwitch performs the provider/model switch the local /model
	// picker uses (OnModelSwitch); empty fields are resolved by the caller.
	ApplyModelSwitch func(vendor, endpoint, model string) error
	// UIPost runs fn on the frontend's run loop. The remote slash runs on the
	// IM adapter goroutine; a /model switch mutates config maps, the live
	// session and shell widgets, which are UI-thread state, so the switch
	// hops (the same hop SetPermissionModeExternal is for /mode). Without it
	// the switch runs inline (tests, hosts without a run loop).
	UIPost    func(fn func())
	OnRestart func(debugMode bool) (string, error)
	Etunnel   func(args []string) (string, error)
	// RemoteDangerous overrides the im.remote_dangerous_commands config
	// lookup (tests only; production reads the instance config).
	RemoteDangerous *bool
	// RoomUp reports whether a peer-agents Room is up: /help then lists the
	// Room commands the chat runs on the host (fleet_im / tui2_approval_bridge).
	RoomUp func() bool
}

type tui2RemoteSlash struct {
	opts tui2RemoteSlashOptions
	deps *im.AgentSlashDeps
}

func newTUI2RemoteSlash(opts tui2RemoteSlashOptions) *tui2RemoteSlash {
	return &tui2RemoteSlash{
		opts: opts,
		deps: &im.AgentSlashDeps{
			Agent:           opts.Agent,
			WorkingDir:      opts.WorkingDir,
			SwitchModeFn:    opts.SwitchMode,
			Etunnel:         opts.Etunnel,
			RemoteDangerous: opts.RemoteDangerous,
		},
	}
}

// handle runs the shared registry and returns the channel receipt. The second
// result is false only for text that is not a slash command at all.
func (h *tui2RemoteSlash) handle(text, selfAdapter string) (string, bool) {
	if h == nil || !strings.HasPrefix(strings.TrimSpace(text), "/") {
		return "", false
	}
	helpExtra := []string{
		"/restart [debug] - Restart the TUI (add 'debug' to enable GGCODE_DEBUG=1)",
		"/provider [vendor] [endpoint] - Show or switch LLM provider",
		"/model [name] - Show or switch model",
		"/config - Show current provider, model and endpoint configuration",
	}
	if h.opts.RoomUp != nil && h.opts.RoomUp() {
		helpExtra = append(helpExtra,
			"/room [close | setname <name>] - Room mode on, off, or rename the Room",
			"/agent spawn <role> --new | close <name> | list - manage the agents (a spawn from IM needs --new or --session <id>)",
			"/agents - list the agents in the Room",
			"/all <text> - tell every agent",
			"/continue - lift the conversation guard",
		)
	}
	result := im.ExecuteExtendedIMSlashCommand(im.ExtendedIMSlashOptions{
		Manager:        h.opts.Manager,
		SelfAdapter:    selfAdapter,
		Text:           text,
		HelpExtraLines: append(helpExtra, im.IMSlashHelpLines()...),
		OnRestart:      h.opts.OnRestart,
		OnProvider: func(vendor, endpoint string) (string, error) {
			return h.onUIThread(func() (string, error) {
				return tui2SwitchModel(h.opts.Config, h.opts.ApplyModelSwitch, vendor, endpoint, "")
			})
		},
		OnModel: func(model string) (string, error) {
			return h.onUIThread(func() (string, error) {
				return tui2SwitchModel(h.opts.Config, h.opts.ApplyModelSwitch, "", "", model)
			})
		},
		OnConfig: func() (string, error) {
			return h.onUIThread(func() (string, error) {
				return tui2SwitchModel(h.opts.Config, h.opts.ApplyModelSwitch, "", "", "")
			})
		},
		OnExtra: func(parts []string) (string, bool) {
			return im.ExecuteRegistrySlashCommand(h.deps, strings.Join(parts, " "))
		},
	})
	return result.Response, result.Handled
}

// remoteSwitchTimeout bounds the wait for the run loop to apply a switch; the
// IM adapter goroutine must always answer the sender.
const remoteSwitchTimeout = 5 * time.Second

// onUIThread runs fn on the frontend's run loop when one is wired and waits
// for its result (timeout: remoteSwitchTimeout); otherwise it runs inline.
func (h *tui2RemoteSlash) onUIThread(fn func() (string, error)) (string, error) {
	if h == nil || h.opts.UIPost == nil {
		return fn()
	}
	type result struct {
		text string
		err  error
	}
	ch := make(chan result, 1)
	h.opts.UIPost(func() {
		text, err := fn()
		ch <- result{text: text, err: err}
	})
	select {
	case r := <-ch:
		return r.text, r.err
	case <-time.After(remoteSwitchTimeout):
		return "", fmt.Errorf("switch timed out")
	}
}

// tui2SwitchModel is the remote /provider, /model and /config surface with the
// legacy semantics: no arguments print the current selection, a bare /model
// <name> keeps the vendor and endpoint, /provider <vendor> [endpoint] keeps
// the current model when the endpoint offers it and falls back to the
// endpoint's first model otherwise. apply performs the runtime switch.
func tui2SwitchModel(cfg *config.Config, apply func(vendor, endpoint, model string) error, vendor, endpoint, model string) (string, error) {
	if cfg == nil {
		return "", fmt.Errorf("model switching is unavailable without config")
	}
	resolved, err := cfg.ResolveActiveEndpoint()
	if err != nil {
		return "", fmt.Errorf("current selection: %w", err)
	}
	vendor, endpoint, model = strings.TrimSpace(vendor), strings.TrimSpace(endpoint), strings.TrimSpace(model)
	if vendor == "" && endpoint == "" && model == "" {
		return fmt.Sprintf("Provider: %s / %s\nModel: %s", resolved.VendorName, resolved.EndpointName, resolved.Model), nil
	}
	if vendor == "" {
		vendor = cfg.Vendor
	}
	if endpoint == "" {
		if vendor == cfg.Vendor {
			endpoint = cfg.Endpoint
		} else if names := cfg.EndpointNames(vendor); len(names) > 0 {
			endpoint = names[0]
		}
	}
	if model == "" {
		model = cfg.Model
		if ep, ok := cfg.Vendors[vendor].Endpoints[endpoint]; ok && len(ep.Models) > 0 && !containsString(ep.Models, model) {
			model = ep.Models[0]
		}
	}
	if err := cfg.SetActiveSelection(vendor, endpoint, model); err != nil {
		return "", err
	}
	if apply != nil {
		if err := apply(vendor, endpoint, model); err != nil {
			return "", err
		}
	}
	return fmt.Sprintf("Switched to %s / %s / %s", vendor, endpoint, model), nil
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}
