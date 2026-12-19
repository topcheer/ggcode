package wailskit

import (
	"os"
	"strings"
	"sync"
	"testing"
)

// fakeRuntimeCore counts how often the bridge releases it; it stands in for
// *agentruntime.InteractiveRuntimeCore, whose release stops MCP server
// processes, hot-reload watchers and the per-core loops.
type fakeRuntimeCore struct {
	mu       sync.Mutex
	releases int
}

func (f *fakeRuntimeCore) ReleaseForRebuild() {
	f.mu.Lock()
	f.releases++
	f.mu.Unlock()
}

func (f *fakeRuntimeCore) releaseCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.releases
}

func newBridgeForCoreLifecycleTest(t *testing.T) *ChatBridge {
	t.Helper()
	home, err := os.MkdirTemp("", "wailskit-core-home-")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	b, err := NewChatBridge()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// InitAgent re-entry (/clear, new/switched/resumed session) and Close both go
// through releaseRuntimeCore: the previous core is released exactly once and
// the slot is cleared, so neither a later InitAgent nor Close releases it a
// second time.
func TestRuntimeCoreReleasedExactlyOnceOnReinitAndClose(t *testing.T) {
	b := newBridgeForCoreLifecycleTest(t)

	// No core yet (first init, or Close after a release): a no-op.
	b.releaseRuntimeCore()

	first := &fakeRuntimeCore{}
	b.setRuntimeCore(first)

	// InitAgent re-entry: release the previous core, then build + install
	// the next one (the order InitAgent follows).
	b.releaseRuntimeCore()
	if got := first.releaseCount(); got != 1 {
		t.Fatalf("previous core must be released exactly once on re-entry, got %d", got)
	}
	if b.runtimeCore != nil {
		t.Fatal("release must clear the slot so the same core is never released twice")
	}

	second := &fakeRuntimeCore{}
	b.setRuntimeCore(second)
	b.Close()
	if got := second.releaseCount(); got != 1 {
		t.Fatalf("Close must release the current core exactly once, got %d", got)
	}
	if got := first.releaseCount(); got != 1 {
		t.Fatalf("Close must not release an already released core again, got %d", got)
	}
}

// Wails runs every bound call on its own goroutine: a Close racing an
// InitAgent must not release any core twice, and the slot hand-off must be
// race-free (run under -race).
func TestRuntimeCoreReleaseIsExactlyOnceUnderConcurrency(t *testing.T) {
	b := newBridgeForCoreLifecycleTest(t)

	var mu sync.Mutex
	var fakes []*fakeRuntimeCore
	install := func() {
		f := &fakeRuntimeCore{}
		mu.Lock()
		fakes = append(fakes, f)
		mu.Unlock()
		b.setRuntimeCore(f)
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 32; j++ {
				install()
				b.releaseRuntimeCore()
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		b.Close()
	}()
	wg.Wait()
	b.Close()
	if b.runtimeCore != nil {
		t.Fatal("Close must leave no runtime core behind")
	}
	for i, f := range fakes {
		if got := f.releaseCount(); got > 1 {
			t.Fatalf("core %d released %d times; release must be at most once", i, got)
		}
	}
}

func funcBody(src, header string) string {
	start := strings.Index(src, header)
	if start < 0 {
		return ""
	}
	end := strings.Index(src[start:], "\nfunc ")
	if end < 0 {
		return src[start:]
	}
	return src[start : start+end]
}

// InitAgent must release the previous core BEFORE building the new one (so
// the old MCP server processes are gone instead of running side by side with
// the new core's) and must install the new core; Close must release too.
func TestInitAgentReleasesPreviousCoreBeforeBuildingAndInstallsNew(t *testing.T) {
	src, err := os.ReadFile("chat.go")
	if err != nil {
		t.Fatal(err)
	}
	init := funcBody(string(src), "func (b *ChatBridge) InitAgent(")
	for _, needle := range []string{"b.initMu.Lock()", "b.releaseRuntimeCore()", "agentruntime.BuildInteractiveRuntimeCore(", "b.setRuntimeCore(core)"} {
		if !strings.Contains(init, needle) {
			t.Fatalf("InitAgent must contain %q:\n%s", needle, init)
		}
	}
	release := strings.Index(init, "b.releaseRuntimeCore()")
	build := strings.Index(init, "agentruntime.BuildInteractiveRuntimeCore(")
	install := strings.Index(init, "b.setRuntimeCore(core)")
	lock := strings.Index(init, "b.initMu.Lock()")
	if !(lock < release && release < build && build < install) {
		t.Fatalf("InitAgent order must be lock < release previous core < build < install (got lock=%d release=%d build=%d install=%d)", lock, release, build, install)
	}

	closeFn := funcBody(string(src), "func (b *ChatBridge) Close() {")
	if !strings.Contains(closeFn, "b.releaseRuntimeCore()") {
		t.Fatalf("ChatBridge.Close must release the current runtime core:\n%s", closeFn)
	}
	if !strings.Contains(closeFn, "b.initMu.Lock()") {
		t.Fatalf("ChatBridge.Close must serialize with InitAgent:\n%s", closeFn)
	}
}
