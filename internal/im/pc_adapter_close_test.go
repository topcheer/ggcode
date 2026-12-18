package im

import (
	"context"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
)

// pcAdapter.Close() used to publish adapter state through the manager, which
// takes m.mu - the same mutex every stopAdapter caller holds for the whole
// stop. The reentrant lock attempt wedged the entire IM manager on
// StopAdapter/UnbindSession/MuteAll/DisableAll/binding watcher paths.
func TestPCAdapterStopDoesNotDeadlockManager(t *testing.T) {
	mgr := NewManager()
	adapter, err := newPCAdapter("_pc_builtin", config.IMConfig{}, config.IMAdapterConfig{Enabled: true, Platform: string(PlatformPrivateClaw)}, mgr, NewMemoryPCSessionStore())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr.RegisterAdapterCancel("_pc_builtin", cancel)
	mgr.RegisterSink(adapter)
	adapter.Start(ctx)

	done := make(chan struct{})
	go func() {
		defer close(done)
		mgr.StopAdapter("_pc_builtin") // same path as UnbindSession/MuteAll/DisableAll/binding watcher
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("StopAdapter(_pc_builtin) did not return within 2s: pcAdapter.Close() re-entered the manager mutex")
	}

	// The manager must still be usable afterwards (the lock is not left held).
	responsive := make(chan struct{})
	go func() {
		defer close(responsive)
		_ = mgr.CurrentBindings()
	}()
	select {
	case <-responsive:
	case <-time.After(1 * time.Second):
		t.Fatal("Manager.mu still held after StopAdapter returned")
	}

	// Behaviour preserved: the stopped adapter is recorded as disconnected and
	// its sink/cancel are gone, exactly as for every other adapter.
	mgr.mu.Lock()
	state, hasState := mgr.adapters["_pc_builtin"]
	_, sinkRegistered := mgr.sinks["_pc_builtin"]
	_, cancelRegistered := mgr.adapterCancels["_pc_builtin"]
	mgr.mu.Unlock()
	if sinkRegistered {
		t.Fatal("sink still registered after StopAdapter")
	}
	if cancelRegistered {
		t.Fatal("adapter cancel func still registered after StopAdapter")
	}
	if !hasState || state.Status != "disconnected" || state.Healthy {
		t.Fatalf("adapter state after stop = %+v (present=%v), want Status=disconnected Healthy=false", state, hasState)
	}

	// Daemon shutdown path: UnbindSession stops every adapter under m.mu too.
	mgr.BindSession(SessionBinding{Workspace: t.TempDir(), SessionID: "s1"})
	adapter2, err := newPCAdapter("_pc_builtin", config.IMConfig{}, config.IMAdapterConfig{Enabled: true, Platform: string(PlatformPrivateClaw)}, mgr, NewMemoryPCSessionStore())
	if err != nil {
		t.Fatal(err)
	}
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	mgr.RegisterAdapterCancel("_pc_builtin", cancel2)
	mgr.RegisterSink(adapter2)
	adapter2.Start(ctx2)
	unbound := make(chan struct{})
	go func() {
		defer close(unbound)
		mgr.UnbindSession()
	}()
	select {
	case <-unbound:
	case <-time.After(2 * time.Second):
		t.Fatal("UnbindSession() did not return within 2s: pcAdapter.Close() re-entered the manager mutex")
	}
}
