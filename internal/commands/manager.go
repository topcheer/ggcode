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

type Manager struct {
	loader    *Loader
	mu        sync.RWMutex
	commands  map[string]*Command
	signature string
	// fingerprint is the loader digest the current commands were loaded
	// under; Reload returns early while it is unchanged (stat-only).
	fingerprint    string
	extraProviders []func() []*Command
}

func NewManager(projectDir string) *Manager {
	m := &Manager{loader: NewLoader(projectDir)}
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
	return true
}

func (m *Manager) Commands() map[string]*Command {
	return m.combinedCommands()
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

func (m *Manager) combinedCommands() map[string]*Command {
	m.mu.RLock()
	base := make(map[string]*Command, len(m.commands))
	for name, cmd := range m.commands {
		base[name] = cmd
	}
	providers := append([]func() []*Command(nil), m.extraProviders...)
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
	ApplyDisabledState(out)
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
