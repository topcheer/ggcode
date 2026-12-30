package tui2

import (
	"errors"
	"testing"

	"github.com/topcheer/go-opentui/opentui"
)

// A seat's shell takes the home's IM hooks: the panel's mute, bind, rebind,
// unbind and output-mode actions act on the process's IM manager from any
// agent's panel (they used to be the home's alone and a seat's panel
// answered every action with "IM actions are unavailable").
func TestCopyIMHooksToCarriesThePanelsActions(t *testing.T) {
	sim := newSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	home := New(Options{
		App:             app,
		SessionName:     "home",
		ActiveSessionID: "s-home",
		IMProvider:      func() []IMAdapterInfo { return []IMAdapterInfo{{Name: "tg"}} },
		OnIMAction:      func(action, name string) (int, error) { return 1, nil },
		OnIMUnbind:      func(name string) error { return errors.New("unbind:" + name) },
		OnIMOutputMode:  func(mode string) error { return nil },
	})
	var opts Options
	home.CopyIMHooksTo(&opts)
	if opts.IMProvider == nil || opts.OnIMAction == nil || opts.OnIMUnbind == nil || opts.OnIMOutputMode == nil {
		t.Fatalf("the IM panel's hooks must be copied: %+v", opts.IMProvider != nil)
	}
	if err := opts.OnIMUnbind("tg"); err == nil || err.Error() != "unbind:tg" {
		t.Fatalf("the copied hook must be the home's, got %v", err)
	}
	// A nil shell or options is a no-op, not a panic.
	(*Shell)(nil).CopyIMHooksTo(&opts)
	home.CopyIMHooksTo(nil)
}
