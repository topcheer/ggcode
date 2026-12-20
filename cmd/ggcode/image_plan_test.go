package main

import (
	"testing"

	"github.com/topcheer/go-opentui/imageproto"
)

func TestDetectImagePlanRecognizesWarp(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		tmux imageproto.TmuxInfo
		want imageproto.Plan
	}{
		{
			name: "kitty keeps upstream display-again support",
			env:  map[string]string{"TERM": "xterm-kitty", "KITTY_WINDOW_ID": "1"},
			// go-opentui v0.4.10: a=p / d=i are used only on full Kitty terminals.
			want: imageproto.Plan{Protocol: imageproto.Kitty, KittyPlace: true},
		},
		{
			// Warp renders Kitty images but is not trusted with a=p: the plan
			// ggcode builds for it has no KittyPlace, so images re-transmit.
			name: "warp terminal program",
			env:  map[string]string{"TERM": "xterm-256color", "TERM_PROGRAM": "WarpTerminal"},
			want: imageproto.Plan{Protocol: imageproto.Kitty},
		},
		{
			name: "warp session env",
			env:  map[string]string{"TERM": "xterm-256color", "WARP_TERMINAL_SESSION_UUID": "abc"},
			want: imageproto.Plan{Protocol: imageproto.Kitty},
		},
		{
			name: "warp inside tmux with passthrough",
			env:  map[string]string{"TERM": "tmux-256color", "TERM_PROGRAM": "WarpTerminal"},
			tmux: imageproto.TmuxInfo{InTmux: true, AllowPassthrough: true, ClientTerm: "xterm-256color"},
			want: imageproto.Plan{Protocol: imageproto.Kitty, TmuxPassthrough: true},
		},
		{
			name: "warp inside tmux without passthrough",
			env:  map[string]string{"TERM": "tmux-256color", "TERM_PROGRAM": "WarpTerminal"},
			tmux: imageproto.TmuxInfo{InTmux: true, AllowPassthrough: false, ClientTerm: "xterm-256color"},
			want: imageproto.Plan{Protocol: imageproto.HalfBlock},
		},
		{
			name: "explicit halfblock override wins",
			env:  map[string]string{"TERM_PROGRAM": "WarpTerminal", "GGCODE_IMAGE_PROTOCOL": "halfblock"},
			want: imageproto.Plan{Protocol: imageproto.HalfBlock},
		},
		{
			name: "explicit iterm2 override wins",
			env:  map[string]string{"TERM_PROGRAM": "WarpTerminal", "GGCODE_IMAGE_PROTOCOL": "iterm2"},
			want: imageproto.Plan{Protocol: imageproto.ITerm2},
		},
		{
			name: "unknown terminal stays halfblock",
			env:  map[string]string{"TERM": "xterm-256color", "TERM_PROGRAM": "Apple_Terminal"},
			want: imageproto.Plan{Protocol: imageproto.HalfBlock},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			getenv := func(k string) string { return tc.env[k] }
			if got := detectImagePlanWith(getenv, true, tc.tmux); got != tc.want {
				t.Fatalf("detectImagePlan = %+v, want %+v", got, tc.want)
			}
		})
	}
	if got := detectImagePlanWith(func(string) string { return "" }, false, imageproto.TmuxInfo{}); got.Protocol != imageproto.HalfBlock {
		t.Fatalf("no tty = %+v, want halfblock", got)
	}
}
