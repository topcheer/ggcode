package im

import (
	"errors"
	"strings"
	"sync"
	"testing"
)

// EnableAll is transactional per adapter: a binding whose restart fails goes
// back into the disabled set, the ones that restarted stay current, and the
// error names the failed adapter. DisabledBindings then tells the tui2
// enable-all exactly which config flags to restore (#6217 follow-up).
func TestEnableAllRollsBackFailedRestarts(t *testing.T) {
	mgr := NewManager()
	mgr.BindSession(SessionBinding{SessionID: "s1", Workspace: "/tmp"})
	_, _ = mgr.BindChannel(ChannelBinding{Workspace: "/tmp", Platform: PlatformQQ, Adapter: "qq-1", ChannelID: "ch-1"})
	_, _ = mgr.BindChannel(ChannelBinding{Workspace: "/tmp", Platform: PlatformQQ, Adapter: "qq-2", ChannelID: "ch-2"})
	if count, err := mgr.DisableAll(); err != nil || count != 2 {
		t.Fatalf("DisableAll = %d, %v; want 2, nil", count, err)
	}
	halfStarted := &rollbackTestSink{testSink: testSink{name: "qq-2"}}
	mgr.SetOnRestart(func(name string) error {
		if name == "qq-2" {
			// A half-started adapter: its sink is registered by the time the
			// restart gives up, so the rollback must stop it like DisableAll
			// does (Close under the lock, sink removed).
			mgr.mu.Lock()
			mgr.sinks["qq-2"] = halfStarted
			mgr.mu.Unlock()
			return errors.New("dial: refused")
		}
		return nil
	})

	count, err := mgr.EnableAll()
	if err == nil || !strings.Contains(err.Error(), "adapter qq-2") || !strings.Contains(err.Error(), "dial: refused") {
		t.Fatalf("EnableAll err = %v, want the failed adapter named", err)
	}
	if count != 2 {
		t.Fatalf("count = %d, want the 2 bindings that were moved back", count)
	}
	current := map[string]bool{}
	for _, b := range mgr.Snapshot().CurrentBindings {
		current[b.Adapter] = true
	}
	if !current["qq-1"] {
		t.Fatal("qq-1 restarted and must stay current")
	}
	if current["qq-2"] {
		t.Fatal("qq-2 failed to restart and must not stay a live binding")
	}
	disabled := mgr.DisabledBindings()
	if len(disabled) != 1 || disabled[0].Adapter != "qq-2" {
		t.Fatalf("disabled bindings = %v, want qq-2 back so E can retry it", disabled)
	}
	if !mgr.IsBindingDisabled("qq-2") || mgr.IsBindingDisabled("qq-1") {
		t.Fatal("IsBindingDisabled must agree with the sets")
	}
	// The rolled-back adapter is stopped: its half-started sink was closed
	// under the lock and unregistered, like DisableAll does.
	halfStarted.mu.Lock()
	closed := halfStarted.closed
	halfStarted.mu.Unlock()
	if !closed {
		t.Fatal("the rolled-back adapter's sink must be closed")
	}
	mgr.mu.Lock()
	_, stillRegistered := mgr.sinks["qq-2"]
	mgr.mu.Unlock()
	if stillRegistered {
		t.Fatal("the rolled-back adapter's sink must be unregistered")
	}

	// The retry succeeds once the restart works again.
	mgr.SetOnRestart(func(string) error { return nil })
	if count, err := mgr.EnableAll(); err != nil || count != 1 {
		t.Fatalf("retry EnableAll = %d, %v; want 1, nil", count, err)
	}
	if n := len(mgr.DisabledBindings()); n != 0 {
		t.Fatalf("disabled bindings after the retry = %d, want 0", n)
	}
}

// rollbackTestSink is a sink whose Close is recorded, so a test can assert
// that the enable-all rollback stopped the half-started adapter.
type rollbackTestSink struct {
	testSink
	mu     sync.Mutex
	closed bool
}

func (s *rollbackTestSink) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	return nil
}
