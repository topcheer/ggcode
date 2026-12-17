package main

import (
	"strings"

	"github.com/topcheer/go-opentui/imageproto"
)

// detectImagePlan wraps imageproto.DetectRuntime with support for terminals
// that implement a native graphics protocol but are not recognized by
// upstream detection. Warp advertises neither KITTY_WINDOW_ID nor an iTerm
// TERM_PROGRAM, but it renders the Kitty graphics protocol (and OSC 1337);
// without this it would fall back to half-block cells and look blurry.
func detectImagePlan(getenv func(string) string, hasTTY bool) imageproto.Plan {
	return detectImagePlanWith(getenv, hasTTY, imageproto.ProbeTmux(getenv))
}

func detectImagePlanWith(getenv func(string) string, hasTTY bool, tmux imageproto.TmuxInfo) imageproto.Plan {
	plan := imageproto.DetectPlan(getenv, hasTTY, tmux)
	if !hasTTY || getenv == nil || plan.Protocol != imageproto.HalfBlock {
		return plan
	}
	// An explicit protocol choice (including halfblock/off) always wins.
	switch strings.ToLower(strings.TrimSpace(getenv("GGCODE_IMAGE_PROTOCOL"))) {
	case "", "auto":
	default:
		return plan
	}
	if !isWarpTerminal(getenv) {
		return plan
	}
	if tmux.InTmux {
		if tmux.AllowPassthrough {
			return imageproto.Plan{Protocol: imageproto.Kitty, TmuxPassthrough: true}
		}
		return plan
	}
	return imageproto.Plan{Protocol: imageproto.Kitty}
}

func isWarpTerminal(getenv func(string) string) bool {
	if getenv == nil {
		return false
	}
	if strings.Contains(strings.ToLower(strings.TrimSpace(getenv("TERM_PROGRAM"))), "warp") {
		return true
	}
	return getenv("WARP_TERMINAL_SESSION_UUID") != "" || getenv("WARP_CLIENT_VERSION") != ""
}
