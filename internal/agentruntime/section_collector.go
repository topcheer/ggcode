package agentruntime

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/vcs"
)

const (
	sectionRefreshInterval = 10 * time.Second

	sectionIdleInterval = 30 * time.Second

	firstRefreshBudget = 800 * time.Millisecond

	// stableRefreezeInterval bounds how long the marker- and tree-derived
	// head sections may go stale in a long-lived session. Recomputing them
	// rewrites the cached system head once, which is negligible over hours.
	stableRefreezeInterval = 6 * time.Hour
)

// SectionCollector feeds the cached system head and the per-turn repo-state
// tail.
//
// Two classes of content, two refresh policies:
//
//   - Marker- and tree-derived head sections (project layout, project
//     profile, project commands, toolchain, package symbols, dependencies)
//     are computed once and frozen for stableRefreezeInterval. The head is
//     rebuilt and byte-compared at every run start, so any of them following
//     the working tree would rewrite the cached prefix - and with it the
//     cache of the whole history - on every commit, scaffold or edit. They
//     are orientation aids; live detail comes from the tools they point at.
//   - Live repository state (HEAD, uncommitted files) is read on every
//     refresh: it rides the per-turn tail, which is an append, and the
//     frozen-at-build sections of one-shot (sub-agent) prompts.
type SectionCollector struct {
	mu      sync.RWMutex
	working string

	overview  string
	modified  string
	commands  string
	toolchain string
	symbols   string
	repoHead  string
	deps      string
	profile   string

	// repoState is the live repo-state paragraph of the per-turn tail
	// (VolatileRepoState), refreshed in the background so a turn pays no git
	// call.
	repoState string

	// stableFrozenAt is when the frozen head sections were last computed
	// (zero = not yet: keep recomputing until the layout is non-empty, so a
	// brand-new empty project still gets one as soon as files appear).
	stableFrozenAt time.Time

	lastSnapshot string
	idle         bool

	stop chan struct{}
	done chan struct{}

	loopStarted atomic.Bool

	stopped sync.Once
}

var (
	globalCollectorMu sync.Mutex

	globalSectionCollector *SectionCollector
	// sectionCollectors holds one collector per working directory: a process
	// may host several main agents (internal/peers), each with its own
	// workspace, and each prompt must describe its own project.
	sectionCollectors = map[string]*SectionCollector{}
)

// EnsureSectionCollector returns the collector serving workingDir, starting
// one when none exists yet (the home workspace's collector is started by
// InitGlobalSectionCollector; spawned agents in other workspaces get theirs
// here). It blocks for the first refresh like the global one does.
func EnsureSectionCollector(workingDir string) *SectionCollector {
	globalCollectorMu.Lock()
	if cur := globalSectionCollector; cur != nil && cur.working == workingDir {
		globalCollectorMu.Unlock()
		return cur
	}
	if cur, ok := sectionCollectors[workingDir]; ok && cur.working == workingDir {
		globalCollectorMu.Unlock()
		return cur
	}
	globalCollectorMu.Unlock()
	sc := newSectionCollector(workingDir)
	refreshDone := make(chan struct{})
	go func() {
		defer close(refreshDone)
		defer safego.Recover("agentruntime.sectionCollector.firstRefresh")
		sc.refresh()
	}()
	select {
	case <-refreshDone:
	case <-time.After(firstRefreshBudget):
		debug.Log("agentruntime", "section collector first refresh exceeded %s (slow filesystem?); starting with empty sections", firstRefreshBudget)
	}
	sc.Start()
	globalCollectorMu.Lock()
	if old, ok := sectionCollectors[workingDir]; ok && old != sc {
		old.Stop()
	}
	sectionCollectors[workingDir] = sc
	globalCollectorMu.Unlock()
	return sc
}

// sectionCollectorFor returns the collector registered for workingDir.
func sectionCollectorFor(workingDir string) *SectionCollector {
	globalCollectorMu.Lock()
	defer globalCollectorMu.Unlock()
	if cur := globalSectionCollector; cur != nil && cur.working == workingDir {
		return cur
	}
	return sectionCollectors[workingDir]
}

func newSectionCollector(workingDir string) *SectionCollector {
	return &SectionCollector{
		working: workingDir,
		stop:    make(chan struct{}),
		done:    make(chan struct{}),
	}
}

type sectionSnapshot struct {
	Overview  string
	Modified  string
	Commands  string
	Toolchain string
	Symbols   string
	RepoHead  string
	Deps      string
	Profile   string
}

func InitGlobalSectionCollector(workingDir string) {

	globalCollectorMu.Lock()
	if cur := globalSectionCollector; cur != nil && cur.working == workingDir {
		globalCollectorMu.Unlock()
		return
	}
	globalCollectorMu.Unlock()

	sc := newSectionCollector(workingDir)

	refreshDone := make(chan struct{})
	go func() {

		defer close(refreshDone)
		defer safego.Recover("agentruntime.sectionCollector.firstRefresh")
		sc.refresh()
	}()
	select {
	case <-refreshDone:
	case <-time.After(firstRefreshBudget):
		debug.Log("agentruntime", "section collector first refresh exceeded %s (slow filesystem?); starting with empty sections", firstRefreshBudget)
	}
	sc.Start()

	globalCollectorMu.Lock()
	old := globalSectionCollector
	globalSectionCollector = sc
	sectionCollectors[sc.working] = sc
	globalCollectorMu.Unlock()
	if old != nil && old != sc {
		old.Stop()
	}
}

func StopGlobalSectionCollector() {
	globalCollectorMu.Lock()
	cur := globalSectionCollector
	globalSectionCollector = nil
	all := sectionCollectors
	sectionCollectors = map[string]*SectionCollector{}
	globalCollectorMu.Unlock()
	for _, sc := range all {
		if sc != nil {
			sc.Stop()
		}
	}
	if cur != nil {
		cur.Stop()
	}
}

func (sc *SectionCollector) Start() {
	if !sc.loopStarted.CompareAndSwap(false, true) {
		return
	}
	go safego.Run("agentruntime.sectionCollector.loop", sc.loop)
}

func (sc *SectionCollector) Stop() {
	sc.stopped.Do(func() { close(sc.stop) })
	if sc.loopStarted.Load() {
		<-sc.done
	}
}

func (sc *SectionCollector) loop() {
	defer close(sc.done)

	defer safego.Recover("agentruntime.sectionCollector.loop")
	interval := sectionRefreshInterval
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-sc.stop:
			return
		case <-ticker.C:
			sc.refresh()
			newInterval := sectionRefreshInterval
			sc.mu.RLock()
			idle := sc.idle
			sc.mu.RUnlock()
			if idle {
				newInterval = sectionIdleInterval
			}
			if newInterval != interval {
				ticker.Reset(newInterval)
				interval = newInterval
			}
		}
	}
}

func (sc *SectionCollector) Snapshot() sectionSnapshot {
	sc.mu.RLock()
	defer sc.mu.RUnlock()
	return sectionSnapshot{
		Overview:  sc.overview,
		Modified:  sc.modified,
		Commands:  sc.commands,
		Toolchain: sc.toolchain,
		Symbols:   sc.symbols,
		RepoHead:  sc.repoHead,
		Deps:      sc.deps,
		Profile:   sc.profile,
	}
}

func (sc *SectionCollector) refresh() {
	start := time.Now()

	// Frozen head sections: reuse them, or recompute when they went stale.
	sc.mu.RLock()
	stable := sectionSnapshot{
		Overview:  sc.overview,
		Commands:  sc.commands,
		Toolchain: sc.toolchain,
		Symbols:   sc.symbols,
		Deps:      sc.deps,
		Profile:   sc.profile,
	}
	frozen := !sc.stableFrozenAt.IsZero() && time.Since(sc.stableFrozenAt) < stableRefreezeInterval
	sc.mu.RUnlock()

	var (
		live      sectionSnapshot
		repoState string
		wg        sync.WaitGroup
	)

	// One pass over git serves the live tail paragraph and the
	// frozen-at-build sections of one-shot (sub-agent) prompts.
	wg.Add(1)
	go safego.Run("section.repo", func() {
		defer wg.Done()
		if v := vcs.Detect(sc.working); v != nil {
			ctx, cancel := context.WithTimeout(context.Background(), repoStateTimeout)
			defer cancel()
			rs := collectRepoStateWith(ctx, v, sc.working)
			live.Modified = renderModifiedFilesSection(rs.modified)
			live.RepoHead = renderRepoHeadSection(rs)
			repoState = renderRepoState(rs)
		}
	})

	if !frozen {
		wg.Add(5)
		go safego.Run("section.overview", func() {
			defer wg.Done()
			stable.Overview = projectOverviewSection(sc.working)
			stable.Profile = config.DetectProfileText(sc.working)
		})
		go safego.Run("section.commands", func() { defer wg.Done(); stable.Commands = projectCommandsSection(sc.working) })
		go safego.Run("section.toolchain", func() { defer wg.Done(); stable.Toolchain = toolchainSection(sc.working) })
		go safego.Run("section.symbols", func() {
			defer wg.Done()
			stable.Symbols = buildGoPackageSymbolsSection(sc.working)
			stable.Symbols += buildTSSymbolsSection(sc.working)
			stable.Symbols += buildPythonSymbolsSection(sc.working)
		})
		go safego.Run("section.deps", func() { defer wg.Done(); stable.Deps = buildPackageDepsSection(sc.working) })
	}

	done := make(chan struct{})
	go safego.Run("section.waitAndClose", func() { wg.Wait(); close(done) })
	select {
	case <-done:
		stable.Modified, stable.RepoHead = live.Modified, live.RepoHead
		sc.store(stable, repoState, start, !frozen)
	case <-time.After(10 * time.Minute):
		debug.Log("agentruntime", "section collector refresh hung >10m; skipping update")
	}
}

// store publishes a refresh. freezeStable marks the head sections of snap as
// freshly computed, to be reused until they go stale.
func (sc *SectionCollector) store(snap sectionSnapshot, repoState string, start time.Time, freezeStable bool) {
	sc.mu.Lock()
	sc.overview = snap.Overview
	sc.modified = snap.Modified
	sc.commands = snap.Commands
	sc.toolchain = snap.Toolchain
	sc.symbols = snap.Symbols
	sc.deps = snap.Deps
	sc.repoHead = snap.RepoHead
	sc.repoState = repoState
	sc.profile = snap.Profile

	// An empty layout means there was nothing to describe yet (a brand-new
	// project): keep looking instead of freezing the emptiness.
	if freezeStable && snap.Overview != "" {
		sc.stableFrozenAt = start
	}

	currentSig := snap.Overview + "\x00" + snap.Modified + "\x00" + snap.Commands + "\x00" +
		snap.Toolchain + "\x00" + snap.Symbols + "\x00" + snap.Deps + "\x00" + snap.RepoHead + "\x00" +
		snap.Profile + "\x00" + repoState

	if currentSig == sc.lastSnapshot {
		sc.idle = true
	} else {
		sc.idle = false
		sc.lastSnapshot = currentSig
		debug.Log("agentruntime", "section collector refreshed in %s", time.Since(start).Round(time.Millisecond))
	}
	sc.mu.Unlock()
}

func GlobalSectionSnapshot() (sectionSnapshot, bool) {

	globalCollectorMu.Lock()
	sc := globalSectionCollector
	globalCollectorMu.Unlock()
	if sc == nil {
		return sectionSnapshot{}, false
	}
	return sc.Snapshot(), true
}

// globalSectionSnapshotFor is the collector's snapshot when the collector
// serves workingDir - the directory the caller builds a prompt for. A
// snapshot of another directory describes the wrong project, so for any
// other directory the answer is "none": the caller then reads the directory
// itself (a process may serve several directories, one ACP session each).
func globalSectionSnapshotFor(workingDir string) (sectionSnapshot, bool) {
	sc := sectionCollectorFor(workingDir)
	if sc == nil {
		return sectionSnapshot{}, false
	}
	return sc.Snapshot(), true
}
