package commands

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"sort"
	"strings"
	"sync"
	"time"
)

// combinedCommandsTTL bounds how long a built combined command list is reused
// before the bundled skills, the extra providers and the process-wide
// disabled set are consulted again. It is the same staleness bound the TUI
// sidebar already applies to the skill count and the MCP summary.
const combinedCommandsTTL = time.Second

type Manager struct {
	loader    *Loader
	mu        sync.RWMutex
	commands  map[string]*Command
	signature string
	// fingerprint is the loader digest the current commands were loaded
	// under; Reload returns early while it is unchanged (stat-only).
	fingerprint    string
	extraProviders []func() []*Command

	// combined memoizes the last combinedCommands() build for
	// combinedCommandsTTL. The TUI sidebar re-reads the list on every render
	// frame through Skills()/SkillNames()/Get() (N+1 rebuilds per frame, ~271
	// frames/s on the surveyed seat, ~15 MB/s): each rebuild re-ran every
	// extra provider, which snapshots the MCP servers and formats every tool
	// name. combinedSig/combinedProviders record the inputs the memo was
	// built from so a Reload or SetExtraProviders can never serve a stale
	// build even if the explicit invalidation raced the build. Guarded by mu.
	combined          map[string]*Command
	combinedAt        time.Time
	combinedSig       string
	combinedProviders int
	combinedDisabled  uint64
	combinedGen       uint64
	// gen counts input changes (Reload replacing the set, SetExtraProviders);
	// the memo records the generation it was built from.
	gen uint64
	// now is the clock seam for the TTL (tests advance it); nil means time.Now.
	now func() time.Time
}

func NewManager(projectDir string) *Manager {
	m := &Manager{loader: NewLoader(projectDir), now: time.Now}
	m.Reload()
	return m
}

func (m *Manager) Reload() bool {
	if m == nil {
		return false
	}
	// Nothing Load() reads can have changed: skip the parse entirely. The
	// periodic reload loops call this every few seconds per seat.
	fp := m.loader.Fingerprint()
	m.mu.RLock()
	unchanged := fp != "" && fp == m.fingerprint
	m.mu.RUnlock()
	if unchanged {
		return false
	}
	cmds := m.loader.Load()
	ApplyDisabledState(cmds)
	sig := commandSetSignature(cmds)
	m.mu.Lock()
	defer m.mu.Unlock()
	m.fingerprint = fp
	if sig == m.signature {
		return false
	}
	m.commands = cmds
	m.signature = sig
	// The memo was built from the previous command set: drop it so the next
	// reader rebuilds immediately instead of waiting out the TTL.
	m.combined = nil
	m.gen++
	return true
}

// Commands returns a fresh map on every call: callers own the result and
// some mutate it, so the memoized list itself must never leak.
func (m *Manager) Commands() map[string]*Command {
	cached := m.combinedCommands()
	out := make(map[string]*Command, len(cached))
	for name, cmd := range cached {
		out[name] = cmd
	}
	return out
}

func (m *Manager) UserSlashCommands() map[string]*Command {
	all := m.combinedCommands()
	out := make(map[string]*Command)
	for name, cmd := range all {
		if !cmd.UserSlashVisible() {
			continue
		}
		out[name] = cmd
	}
	return out
}

func (m *Manager) List() []*Command {
	all := m.combinedCommands()
	out := make([]*Command, 0, len(all))
	for _, cmd := range all {
		out = append(out, cmd)
	}
	usage := loadUsageSnapshot()
	now := time.Now()
	sort.Slice(out, func(i, j int) bool {
		iScore := usageScoreForCommand(out[i], usage, now)
		jScore := usageScoreForCommand(out[j], usage, now)
		if iScore != jScore {
			return iScore > jScore
		}
		if out[i].Source != out[j].Source {
			return out[i].Source < out[j].Source
		}
		if out[i].LoadedFrom != out[j].LoadedFrom {
			return out[i].LoadedFrom < out[j].LoadedFrom
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func (m *Manager) RecordUsage(name string) {
	_ = RecordUsage(name)
}

func (m *Manager) SkillNames() []string {
	cmds := m.combinedCommands()
	names := make([]string, 0, len(cmds))
	for name, cmd := range cmds {
		if cmd == nil || !cmd.Enabled || cmd.DisableModelInvocation {
			continue
		}
		names = append(names, name)
	}
	return names
}

func usageScoreForCommand(cmd *Command, usage map[string]skillUsageEntry, now time.Time) float64 {
	if cmd == nil {
		return 0
	}
	return usageScore(usage[normalizeSkillName(cmd.Name)], now)
}

func loadUsageSnapshot() map[string]skillUsageEntry {
	skillUsageMu.Lock()
	defer skillUsageMu.Unlock()
	usage, err := loadUsageLocked()
	if err != nil {
		return map[string]skillUsageEntry{}
	}
	return usage
}

func (m *Manager) Get(name string) (*Command, bool) {
	all := m.combinedCommands()
	cmd, ok := all[strings.TrimPrefix(strings.TrimSpace(name), "/")]
	return cmd, ok
}

func (m *Manager) SetExtraProviders(providers ...func() []*Command) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.extraProviders = append([]func() []*Command(nil), providers...)
	// The memo was built from the previous providers; the provider count
	// recorded on the memo also guards the fast path, but drop it explicitly
	// and bump the generation so a same-arity replacement is seen on the next
	// call, not after the TTL - and a build that was under way when the swap
	// landed cannot publish itself.
	m.combined = nil
	m.gen++
}

func (m *Manager) WatchedDirs() []string {
	if m == nil || m.loader == nil {
		return nil
	}
	return m.loader.CommandDirs()
}

func (m *Manager) SetEnabled(name string, enabled bool) {
	if m == nil {
		return
	}
	normalized := normalizeSkillName(name)
	m.mu.Lock()
	if cmd, ok := m.commands[normalized]; ok && cmd != nil {
		cmd.Enabled = enabled
	}
	m.mu.Unlock()
	PersistEnabledState(normalized, enabled)
}

// clock returns the manager's time source. A zero-value Manager (built as a
// literal) has no seam and falls back to the real clock.
func (m *Manager) clock() time.Time {
	if m.now != nil {
		return m.now()
	}
	return time.Now()
}

// cachedCombined returns the memoized list when it is still valid, else nil.
// The returned map is shared and must be treated as read-only.
func (m *Manager) cachedCombined() map[string]*Command {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.combined == nil {
		return nil
	}
	if m.combinedSig != m.signature || m.combinedProviders != len(m.extraProviders) || m.combinedGen != m.gen || m.combinedDisabled != disabledGen.Load() {
		return nil
	}
	if m.clock().Sub(m.combinedAt) >= combinedCommandsTTL {
		return nil
	}
	return m.combined
}

// combinedCommands returns the merged command set (bundled skills, extra
// providers, loaded commands; disabled state applied). The result is shared
// for combinedCommandsTTL and must not be mutated by callers; Commands()
// hands out a copy for the callers that do.
//
// SetEnabled keeps its immediate semantics through the memo: it mutates the
// shared *Command of a loaded command, which the memoized map points at too.
// A disabled-set change for a bundled or provider command (which
// SetEnabled only records via PersistEnabledState) is applied by the next
// rebuild, i.e. within the TTL, instead of on the very next call as before.
func (m *Manager) combinedCommands() map[string]*Command {
	if cached := m.cachedCombined(); cached != nil {
		return cached
	}
	m.mu.RLock()
	base := make(map[string]*Command, len(m.commands))
	for name, cmd := range m.commands {
		base[name] = cmd
	}
	providers := append([]func() []*Command(nil), m.extraProviders...)
	sig, nProviders, gen := m.signature, len(m.extraProviders), m.gen
	m.mu.RUnlock()

	out := make(map[string]*Command)
	for _, cmd := range bundledSkills() {
		if cmd == nil || strings.TrimSpace(cmd.Name) == "" {
			continue
		}
		out[cmd.Name] = cmd
	}
	for _, provider := range providers {
		if provider == nil {
			continue
		}
		for _, cmd := range provider() {
			if cmd == nil || strings.TrimSpace(cmd.Name) == "" {
				continue
			}
			out[cmd.Name] = cmd
		}
	}
	for name, cmd := range base {
		out[name] = cmd
	}
	m.mu.Lock()
	// The disabled set is read inside ApplyDisabledState; a toggle that lands
	// during the build must not be pinned under the new generation with the
	// old state, so publish only when the generation did not move.
	genBefore := disabledGen.Load()
	ApplyDisabledState(out)
	// Publish the memo only if the inputs it was built from are still the
	// current ones: a Reload or SetExtraProviders that landed mid-build has
	// already dropped the memo, and a build from the previous inputs must not
	// pin them for a TTL. (Same-arity provider swaps are the one case the
	// inputs cannot distinguish; they are startup-time only and bounded by
	// the TTL anyway.)
	if genAfter := disabledGen.Load(); sig == m.signature && nProviders == len(m.extraProviders) && m.gen == gen && genBefore == genAfter {
		m.combined = out
		m.combinedAt = m.clock()
		m.combinedSig = sig
		m.combinedProviders = nProviders
		m.combinedDisabled = genAfter
		m.combinedGen = gen
	}
	m.mu.Unlock()
	return out
}

// commandSetSignature identifies the loaded command set by content: the
// same fields that decide what a prompt or a slash expansion produces,
// hashed (sha256) instead of concatenated - the concatenated form held a
// copy of every skill's description, when-to-use and template (about a
// megabyte for ~130 skills) on each reload, several times a minute per
// seat, which showed up as the top Go allocation site of long-running
// sessions. Equality of the digest means equality of the set.
func commandSetSignature(cmds map[string]*Command) string {
	if len(cmds) == 0 {
		return ""
	}
	names := make([]string, 0, len(cmds))
	for name := range cmds {
		names = append(names, name)
	}
	sort.Strings(names)
	h := sha256.New()
	for _, name := range names {
		cmd := cmds[name]
		for _, part := range []string{
			name, "|",
			string(cmd.Source), "|",
			string(cmd.LoadedFrom), "|",
			cmd.Path, "|",
			cmd.Description, "|",
			cmd.WhenToUse, "|",
			cmd.Template, "\n",
		} {
			_, _ = io.WriteString(h, part)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}
