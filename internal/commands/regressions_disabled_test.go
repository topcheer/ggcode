// disabled regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package commands

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ---- from zz_combined_cache_test.go ----

// manualClock is the Manager.now seam for the memo TTL pins: tests advance it
// instead of sleeping past combinedCommandsTTL.
type manualClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *manualClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *manualClock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// countingProvider is an extra provider that counts its calls and, like the
// real ones (BuildMCPSkillCommands), returns fresh *Command values on every
// call, so a rebuild is observable through the pointers too.
type countingProvider struct {
	calls atomic.Int32
	mu    sync.Mutex
	names []string
}

func (p *countingProvider) fn() []*Command {
	p.calls.Add(1)
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]*Command, 0, len(p.names))
	for _, n := range p.names {
		out = append(out, &Command{Name: n, Enabled: true})
	}
	return out
}

func (p *countingProvider) set(names ...string) {
	p.mu.Lock()
	p.names = names
	p.mu.Unlock()
}

func (p *countingProvider) count() int { return int(p.calls.Load()) }

// newCombinedFixture returns a manager over the reload fixture (one skill,
// one command, isolated HOME and disabled-state cache) with one counting
// provider and the manual clock installed as the TTL seam.
func newCombinedFixture(t *testing.T) (*Manager, *countingProvider, *manualClock) {
	t.Helper()
	resetDisabledCache(t)
	m, _, _ := newReloadFixture(t)
	prov := &countingProvider{}
	prov.set("prov-skill")
	m.SetExtraProviders(prov.fn)
	clock := &manualClock{t: time.Now()}
	m.now = clock.now
	return m, prov, clock
}

// TestCombinedCommandsMemoizedWithinTTL pins the memo: every reader goes
// through combinedCommands(), and the TUI sidebar calls several of them per
// render frame (Skills -> SkillNames + one Get per skill), so within the TTL
// the providers must not run again; after it they must.
func TestCombinedCommandsMemoizedWithinTTL(t *testing.T) {
	readers := []struct {
		name string
		call func(m *Manager)
	}{
		{"UserSlashCommands", func(m *Manager) { m.UserSlashCommands() }},
		{"List", func(m *Manager) { m.List() }},
		{"SkillNames", func(m *Manager) { m.SkillNames() }},
		{"Get", func(m *Manager) { m.Get("deploy-app") }},
		{"Commands", func(m *Manager) { m.Commands() }},
	}
	for _, tc := range readers {
		m, prov, clock := newCombinedFixture(t)
		for i := 0; i < 50; i++ {
			tc.call(m)
		}
		clock.advance(combinedCommandsTTL / 2)
		for i := 0; i < 50; i++ {
			tc.call(m)
		}
		if got, want := prov.count(), 1; got != want {
			t.Errorf("%s: provider ran %d times for 100 reads within the TTL, want %d", tc.name, got, want)
		}
		clock.advance(combinedCommandsTTL)
		tc.call(m)
		if got, want := prov.count(), 2; got != want {
			t.Errorf("%s: provider ran %d times after the TTL expired, want %d", tc.name, got, want)
		}
	}

	// Commands() hands out a copy: a caller's mutation must not leak into the
	// memoized map the other readers share.
	m, _, _ := newCombinedFixture(t)
	owned := m.Commands()
	owned["injected"] = &Command{Name: "injected"}
	delete(owned, "deploy-app")
	owned["prov-skill"] = nil
	if _, ok := m.Commands()["injected"]; ok {
		t.Error("Commands() insert leaked into the next Commands() call")
	}
	if got, ok := m.Get("deploy-app"); !ok || got == nil {
		t.Errorf("Commands() delete leaked into Get: %v %v", got, ok)
	}
	if got, ok := m.Get("prov-skill"); !ok || got == nil {
		t.Errorf("Commands() nil assignment leaked into Get: %v %v", got, ok)
	}
}

// TestCombinedCommandsInvalidatedByReloadAndProviders pins the explicit
// invalidation: a Reload that changed the command set and a
// SetExtraProviders call are each visible on the very next read, with no
// TTL wait, while an unchanged (stat-only) Reload keeps the memo.
func TestCombinedCommandsInvalidatedByReloadAndProviders(t *testing.T) {
	m, prov, _ := newCombinedFixture(t)
	m.Get("deploy-app")
	if got, want := prov.count(), 1; got != want {
		t.Fatalf("initial build: provider ran %d times, want %d", got, want)
	}

	if m.Reload() {
		t.Fatal("Reload reported a change on an untouched disk")
	}
	m.Get("deploy-app")
	if got, want := prov.count(), 1; got != want {
		t.Fatalf("unchanged Reload dropped the memo: provider ran %d times, want %d", got, want)
	}

	skillDir := filepath.Join(m.loader.projectDir, ".ggcode", "skills", "new-skill")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: new-skill\ndescription: New\n---\nNew body"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !m.Reload() {
		t.Fatal("Reload did not report the new skill file")
	}
	// Reload drops the memo outright rather than leaving it to the signature
	// guard on the next read: the previous command set (templates included)
	// must be collectable right away, even for a frontend that reads rarely.
	m.mu.RLock()
	dropped := m.combined == nil
	m.mu.RUnlock()
	if !dropped {
		t.Fatal("Reload replaced the command set but left the memoized combined list in place")
	}
	if got, ok := m.Get("new-skill"); !ok || got == nil {
		t.Fatalf("new skill not visible right after Reload (memo not invalidated): %v %v", got, ok)
	}
	if got, want := prov.count(), 2; got != want {
		t.Fatalf("changed Reload: provider ran %d times, want %d (one rebuild)", got, want)
	}

	replacement := &countingProvider{}
	replacement.set("fresh-skill")
	m.SetExtraProviders(replacement.fn)
	m.mu.RLock()
	dropped = m.combined == nil
	m.mu.RUnlock()
	if !dropped {
		t.Fatal("SetExtraProviders left the memoized combined list in place")
	}
	if _, ok := m.Get("fresh-skill"); !ok {
		t.Fatal("new provider output not visible right after SetExtraProviders (memo not invalidated)")
	}
	if _, ok := m.Get("prov-skill"); ok {
		t.Fatal("previous provider output still served after SetExtraProviders")
	}
	if got, want := replacement.count(), 1; got != want {
		t.Fatalf("SetExtraProviders: new provider ran %d times, want %d", got, want)
	}
}

// TestCombinedCommandsSeesProviderChangeAfterTTL pins the TTL bound itself:
// a provider whose output changes without a Reload is invisible within the
// TTL and visible once the clock has moved past it.
func TestCombinedCommandsSeesProviderChangeAfterTTL(t *testing.T) {
	m, prov, clock := newCombinedFixture(t)
	if _, ok := m.Get("late-skill"); ok {
		t.Fatal("late-skill visible before the provider emitted it")
	}
	prov.set("prov-skill", "late-skill")
	if _, ok := m.Get("late-skill"); ok {
		t.Fatal("provider change visible within the TTL: memo not honored")
	}
	clock.advance(combinedCommandsTTL)
	if _, ok := m.Get("late-skill"); !ok {
		t.Fatal("provider change invisible after the TTL expired")
	}
}

// TestCombinedCommandsReflectsSetEnabled pins SetEnabled through the memo: a
// loaded command toggles on the very next read (shared *Command), and a
// provider command - which SetEnabled only records in the disabled set - is
// picked up by the next rebuild, i.e. within the TTL.
func TestCombinedCommandsReflectsSetEnabled(t *testing.T) {
	m, _, clock := newCombinedFixture(t)
	if got, _ := m.Get("deploy-app"); got == nil || !got.Enabled {
		t.Fatalf("deploy-app not enabled before the toggle: %+v", got)
	}
	m.SetEnabled("deploy-app", false)
	if got, _ := m.Get("deploy-app"); got == nil || got.Enabled {
		t.Fatalf("deploy-app still enabled right after SetEnabled(false): %+v", got)
	}
	for _, name := range m.SkillNames() {
		if name == "deploy-app" {
			t.Fatal("SkillNames still lists deploy-app right after SetEnabled(false)")
		}
	}
	m.SetEnabled("deploy-app", true)
	if got, _ := m.Get("deploy-app"); got == nil || !got.Enabled {
		t.Fatalf("deploy-app not re-enabled right after SetEnabled(true): %+v", got)
	}

	m.SetEnabled("prov-skill", false)
	clock.advance(combinedCommandsTTL)
	if got, _ := m.Get("prov-skill"); got == nil || got.Enabled {
		t.Fatalf("provider command still enabled after the disabled set was applied: %+v", got)
	}
	m.SetEnabled("prov-skill", true)
	clock.advance(combinedCommandsTTL)
	if got, _ := m.Get("prov-skill"); got == nil || !got.Enabled {
		t.Fatalf("provider command not re-enabled after the disabled set was applied: %+v", got)
	}
}

// TestCombinedCommandsAllocationBudget pins the cost of the memo: a Get
// within the TTL used to rebuild the whole list - measured ~7.8 KB and 26
// allocations per call on this hermetic fixture (one skill, one command,
// eight bundled skills, ten provider commands), far more on a real seat whose
// providers snapshot the MCP servers. Now only the first call builds; the
// rest read the memo.
func TestCombinedCommandsAllocationBudget(t *testing.T) {
	m, prov, _ := newCombinedFixture(t)
	prov.set("p0", "p1", "p2", "p3", "p4", "p5", "p6", "p7", "p8", "p9")
	m.Get("deploy-app") // build the memo once, outside the measurement
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	const calls = 200
	for i := 0; i < calls; i++ {
		m.Get("deploy-app")
	}
	runtime.ReadMemStats(&after)
	total := after.TotalAlloc - before.TotalAlloc
	t.Logf("memoized Get: %d bytes and %d allocations over %d calls (%d bytes/call)", total, after.Mallocs-before.Mallocs, calls, total/calls)
	if total > 32*1024 {
		t.Fatalf("%d memoized Get calls allocate %d bytes, want <= 32 KiB", calls, total)
	}
}

// TestCombinedCommandsConcurrentReadersRaceFree runs the memo under -race:
// the TUI reads (Skills/Get) while the reload ticker and create_skill
// (Reload), the skills panel (SetEnabled) and the startup wiring
// (SetExtraProviders) write. Every read must see a complete command set.
func TestCombinedCommandsConcurrentReadersRaceFree(t *testing.T) {
	m, prov, _ := newCombinedFixture(t)
	m.Get("deploy-app")
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				switch i % 4 {
				case 0:
					m.Reload()
				case 1:
					if got, ok := m.Get("deploy-app"); !ok || got == nil {
						t.Errorf("reader %d: deploy-app missing during concurrent reload", i)
					}
					if got, ok := m.Get("prov-skill"); !ok || got == nil {
						t.Errorf("reader %d: prov-skill missing during concurrent reload", i)
					}
				case 2:
					m.SetEnabled("deploy-app", j%2 == 0)
				case 3:
					m.SetExtraProviders(prov.fn)
				}
			}
		}(i)
	}
	wg.Wait()
	m.SetEnabled("deploy-app", true)
	m.Reload()
	if got, _ := m.Get("deploy-app"); got == nil || !got.Enabled {
		t.Fatalf("final read after the race: %+v", got)
	}
	if got, ok := m.Get("prov-skill"); !ok || got == nil {
		t.Fatalf("provider output missing after the race: %v %v", got, ok)
	}
}

// A toggle through SetEnabled for a bundled or provider command changes the
// process-wide disabled set, not a loaded *Command: the memo must drop the
// moment PersistEnabledState lands, so the skill the user just disabled is
// refused on the very next request (#6333 CI: the agentruntime skill-tool
// pin caught the memo serving the pre-toggle state for up to a TTL).
func TestCombinedCommandsInvalidatedByDisabledSet(t *testing.T) {
	m, prov, clock := newCombinedFixture(t)
	if c, ok := m.Get("prov-skill"); !ok || c == nil || !c.Enabled {
		t.Fatalf("prov-skill before the toggle = %+v, want enabled", c)
	}
	m.SetEnabled("prov-skill", false)
	clock.advance(0) // no TTL wait: the very next call must already see it
	if c, ok := m.Get("prov-skill"); !ok || c == nil || c.Enabled {
		t.Fatalf("prov-skill right after SetEnabled(false) = %+v, want disabled on the very next call (the disabled set must invalidate the memo, not the TTL)", c)
	}
	if prov.count() < 2 {
		t.Fatalf("provider calls = %d, want a rebuild after the toggle", prov.count())
	}
	m.SetEnabled("prov-skill", true)
	if c, ok := m.Get("prov-skill"); !ok || c == nil || !c.Enabled {
		t.Fatalf("prov-skill after re-enabling = %+v, want enabled on the very next call", c)
	}
}

// A provider swap that lands while a build is under way must not be pinned by
// that build: providers run without the lock, so a same-arity swap from inside
// one (the one input change the signature and the provider count cannot see)
// bumps the generation, the finished build is not published, and the next call
// rebuilds with the new provider immediately (#6333 review).
func TestCombinedCommandsMidBuildSwapIsNotPinned(t *testing.T) {
	m, _, clock := newCombinedFixture(t)
	var swapped atomic.Bool
	replacing := &countingProvider{}
	replacing.set("prov-new")
	old := &countingProvider{}
	old.set("prov-old")
	swapping := func() []*Command {
		if swapped.CompareAndSwap(false, true) {
			m.SetExtraProviders(replacing.fn)
		}
		return old.fn()
	}
	m.SetExtraProviders(swapping)
	if c, ok := m.Get("prov-old"); !ok || c == nil {
		t.Fatalf("first build must still return the provider it ran (prov-old)")
	}
	clock.advance(0) // no TTL wait
	if c, ok := m.Get("prov-new"); !ok || c == nil {
		t.Fatal("prov-new not visible right after a mid-build same-arity swap: the stale build was published")
	}
	if _, ok := m.Get("prov-old"); ok {
		t.Fatal("prov-old still visible after a mid-build swap")
	}
}

// ---- from zz_raceprobe_test.go ----

// TestLoadDisabledSetUnlockedWriteRace is a -race probe: the first-load path
// of loadDisabledSet must publish the cache only under the disabledMu write
// lock while PersistEnabledState swaps the set. Whatever the interleaving,
// both orders converge on the same visible state, which is asserted here:
// the toggle lands in the cache and on disk exactly once.
func TestLoadDisabledSetUnlockedWriteRace(t *testing.T) {
	home := withIsolatedHome(t)
	resetDisabledCache(t)

	done := make(chan struct{})
	go func() {
		defer close(done)
		PersistEnabledState("race-probe-skill", false)
	}()
	got := loadDisabledSet()
	<-done

	if got == nil {
		t.Fatal("loadDisabledSet must return a map, never nil")
	}
	disabledMu.RLock()
	cacheOK := disabledCacheOK
	disabledMu.RUnlock()
	if !cacheOK {
		t.Fatal("the cache must be marked loaded once loadDisabledSet returned")
	}
	if final := loadDisabledSet(); !final[normalizeSkillName("race-probe-skill")] {
		t.Fatalf("disabled set after the race = %v, want the persisted toggle present", final)
	}
	data, err := os.ReadFile(filepath.Join(home, ".ggcode", "disabled_skills.json"))
	if err != nil {
		t.Fatalf("PersistEnabledState did not write the disabled set: %v", err)
	}
	var names []string
	if err := json.Unmarshal(data, &names); err != nil {
		t.Fatalf("disabled_skills.json: %v", err)
	}
	if len(names) != 1 || names[0] != "race-probe-skill" {
		t.Fatalf("persisted disabled skills = %v, want exactly race-probe-skill", names)
	}
}
