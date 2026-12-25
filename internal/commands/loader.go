package commands

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/topcheer/ggcode/internal/config"
)

type loadTarget struct {
	Dir        string
	Source     Source
	LoadedFrom LoadedFrom
}

type frontmatter struct {
	Name                   string             `yaml:"name"`
	Description            string             `yaml:"description"`
	AllowedTools           []string           `yaml:"allowed-tools,omitempty"`
	ArgumentHint           string             `yaml:"argument-hint,omitempty"`
	Arguments              []string           `yaml:"arguments,omitempty"`
	WhenToUse              string             `yaml:"when_to_use,omitempty"`
	RequiresTools          []string           `yaml:"requires-tools,omitempty"`
	Dependencies           []string           `yaml:"dependencies,omitempty"`
	Version                string             `yaml:"version,omitempty"`
	UserInvocable          *bool              `yaml:"user-invocable,omitempty"`
	DisableModelInvocation bool               `yaml:"disable-model-invocation,omitempty"`
	Context                string             `yaml:"context,omitempty"`
	Precondition           string             `yaml:"precondition,omitempty"`
	Postcondition          string             `yaml:"postcondition,omitempty"`
	StateContract          string             `yaml:"state-contract,omitempty"`
	FailureModes           []SkillFailureMode `yaml:"failure-modes,omitempty"`
}

type SkillFailureMode struct {
	Name    string `yaml:"name"`
	Detect  string `yaml:"detect"`
	Recover string `yaml:"recover"`
}

type Loader struct {
	targets    []loadTarget
	projectDir string
	// loadCalls counts Load() invocations (the parse-everything path) so a
	// test can prove Reload skipped it. Atomic: the periodic reload loops
	// of one process call Reload() concurrently.
	loadCalls atomic.Int64
}

func NewLoader(projectDir string) *Loader {
	home := config.HomeDir()
	native := []loadTarget{
		{Dir: filepath.Join(home, ".agents", "skills"), Source: SourceUser, LoadedFrom: LoadedFromSkills},
		{Dir: filepath.Join(home, ".ggcode", "skills"), Source: SourceUser, LoadedFrom: LoadedFromSkills},
		{Dir: filepath.Join(home, ".ggcode", "commands"), Source: SourceUser, LoadedFrom: LoadedFromCommands},
		{Dir: filepath.Join(projectDir, ".agents", "skills"), Source: SourceProject, LoadedFrom: LoadedFromSkills},
		{Dir: filepath.Join(projectDir, ".ggcode", "skills"), Source: SourceProject, LoadedFrom: LoadedFromSkills},
		{Dir: filepath.Join(projectDir, ".ggcode", "commands"), Source: SourceProject, LoadedFrom: LoadedFromCommands},
	}
	targets := dedupeLoadTargets(append(agentPluginSkillTargets(projectDir), native...))
	return &Loader{
		targets:    targets,
		projectDir: projectDir,
	}
}

func dedupeLoadTargets(targets []loadTarget) []loadTarget {
	out := make([]loadTarget, 0, len(targets))
	seen := make(map[string]struct{}, len(targets))
	for _, target := range targets {
		key := canonicalTargetDir(target.Dir)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, target)
	}
	return out
}

func canonicalTargetDir(dir string) string {
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	} else if abs, absErr := filepath.Abs(dir); absErr == nil {
		dir = abs
	}
	return filepath.Clean(dir)
}

func (l *Loader) Load() map[string]*Command {
	l.loadCalls.Add(1)
	cmds := make(map[string]*Command)
	lockState := newSkillLockState(l.projectDir)
	for _, target := range l.targets {
		loadFromDir(target, lockState, cmds)
	}
	return cmds
}

// Fingerprint is a stat-only digest of everything Load() would read: the
// project lock file, the strict-lock env flag and, per target, the exact
// files the loader discovers (path, size, mtime - "missing" for a skill
// directory without SKILL.md, so its later appearance changes the digest).
// Equal fingerprints mean the command set cannot have changed, which lets
// Reload skip re-parsing every skill file on its periodic ticks: the
// TUI's 2-second and the ACP/daemon reload loops otherwise parse ~160
// files and build the full signature several times a minute, per seat.
//
// Known limit: an edit that preserves both the file's size and its mtime
// (a tool that restores timestamps) more than fingerprintFreshWindow after
// the previous write is invisible to the digest; such a file is re-read on
// the next unrelated change or restart.
// fingerprintFreshWindow is how long after a file's mtime the fingerprint
// also digests its content (see Fingerprint).
const fingerprintFreshWindow = 3 * time.Second

func (l *Loader) Fingerprint() string {
	h := sha256.New()
	var buf []byte
	now := time.Now()
	writeStat := func(path string) {
		buf = buf[:0]
		st, err := os.Stat(path)
		if err != nil {
			buf = append(buf, path...)
			buf = append(buf, "|missing\n"...)
			_, _ = h.Write(buf)
			return
		}
		buf = append(buf, path...)
		buf = append(buf, '|')
		buf = strconv.AppendInt(buf, st.Size(), 10)
		buf = append(buf, '|')
		buf = strconv.AppendInt(buf, st.ModTime().UnixNano(), 10)
		// A file written moments ago could be rewritten again inside the
		// filesystem's timestamp granularity with the same size; such a
		// change would be invisible to (size, mtime), so a fresh file also
		// contributes a content digest. Old files - the common case - are
		// stat-only.
		if now.Sub(st.ModTime()) < fingerprintFreshWindow {
			buf = append(buf, '|')
			if data, err := os.ReadFile(path); err == nil {
				sum := sha256.Sum256(data)
				buf = append(buf, hex.EncodeToString(sum[:])...)
			} else {
				buf = append(buf, "unreadable"...)
			}
		}
		buf = append(buf, '\n')
		_, _ = h.Write(buf)
	}
	buf = append(buf[:0], "strict="...)
	buf = append(buf, os.Getenv(SkillLockStrictEnv)...)
	buf = append(buf, '\n')
	_, _ = h.Write(buf)
	writeStat(LockPathFor(l.projectDir))
	for _, target := range l.targets {
		buf = append(buf[:0], "dir="...)
		buf = append(buf, target.Dir...)
		buf = append(buf, '|')
		buf = append(buf, target.Source...)
		buf = append(buf, '|')
		buf = append(buf, target.LoadedFrom...)
		buf = append(buf, '\n')
		_, _ = h.Write(buf)
		// os.ReadDir sorts by filename, so the digest is deterministic.
		entries, err := os.ReadDir(target.Dir)
		if err != nil {
			continue
		}
		if target.LoadedFrom == LoadedFromSkills {
			for _, e := range entries {
				if !e.IsDir() || strings.TrimSpace(e.Name()) == "" {
					continue
				}
				writeStat(filepath.Join(target.Dir, e.Name(), "SKILL.md"))
			}
			continue
		}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
				continue
			}
			if strings.TrimSuffix(e.Name(), ".md") == "" {
				continue
			}
			writeStat(filepath.Join(target.Dir, e.Name()))
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (l *Loader) CommandDirs() []string {
	out := make([]string, 0, len(l.targets))
	for _, target := range l.targets {
		out = append(out, target.Dir)
	}
	return out
}

func (l *Loader) List() []*Command {
	cmds := l.Load()
	out := make([]*Command, 0, len(cmds))
	for _, cmd := range cmds {
		out = append(out, cmd)
	}
	sort.Slice(out, func(i, j int) bool {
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

func loadFromDir(target loadTarget, lockState *skillLockState, cmds map[string]*Command) {
	entries, err := os.ReadDir(target.Dir)
	if err != nil {
		return
	}
	if target.LoadedFrom == LoadedFromSkills {
		loadSkillsFromDir(target, lockState, entries, cmds)
		return
	}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		name := strings.TrimSuffix(e.Name(), ".md")
		if name == "" {
			continue
		}
		if cmd, ok := loadCommandFile(filepath.Join(target.Dir, e.Name()), name, target, lockState); ok {
			cmds[name] = cmd
		}
	}
}

func loadSkillsFromDir(target loadTarget, lockState *skillLockState, entries []os.DirEntry, cmds map[string]*Command) {
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := strings.TrimSpace(entry.Name())
		if name == "" {
			continue
		}
		path := filepath.Join(target.Dir, name, "SKILL.md")
		if cmd, ok := loadCommandFile(path, name, target, lockState); ok {
			cmds[name] = cmd
		}
	}
}

func loadCommandFile(path, name string, target loadTarget, lockState *skillLockState) (*Command, bool) {
	if lockState != nil && !lockState.allow(path, name, string(target.Source)) {
		return nil, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	template, meta := parseCommandMarkdown(string(data))
	cmd := &Command{
		Name:                   name,
		Template:               template,
		Description:            firstNonEmptyMarkdownLine(meta.Description, template),
		Source:                 target.Source,
		LoadedFrom:             target.LoadedFrom,
		Path:                   path,
		DisplayName:            strings.TrimSpace(meta.Name),
		AllowedTools:           append([]string(nil), meta.AllowedTools...),
		ArgumentHint:           strings.TrimSpace(meta.ArgumentHint),
		Arguments:              append([]string(nil), meta.Arguments...),
		WhenToUse:              strings.TrimSpace(meta.WhenToUse),
		RequiresTools:          append([]string(nil), meta.RequiresTools...),
		Dependencies:           append([]string(nil), meta.Dependencies...),
		Version:                strings.TrimSpace(meta.Version),
		DisableModelInvocation: meta.DisableModelInvocation,
		Context:                strings.TrimSpace(meta.Context),
		Precondition:           strings.TrimSpace(meta.Precondition),
		Postcondition:          strings.TrimSpace(meta.Postcondition),
		StateContract:          strings.TrimSpace(meta.StateContract),
		FailureModes:           append([]SkillFailureMode(nil), meta.FailureModes...),
		UserInvocable:          true,
		Enabled:                true,
	}
	if meta.UserInvocable != nil {
		cmd.UserInvocable = *meta.UserInvocable
	}
	return cmd, true
}

func parseCommandMarkdown(content string) (string, frontmatter) {
	content = strings.ReplaceAll(content, "\r\n", "\n")
	if !strings.HasPrefix(content, "---\n") {
		return content, frontmatter{}
	}
	rest := strings.TrimPrefix(content, "---\n")
	idx := strings.Index(rest, "\n---\n")
	if idx < 0 {
		return content, frontmatter{}
	}
	rawFrontmatter := rest[:idx]
	body := strings.TrimLeft(rest[idx+5:], "\n")
	var meta frontmatter
	if err := yaml.Unmarshal([]byte(rawFrontmatter), &meta); err != nil {
		return content, frontmatter{}
	}
	return body, meta
}

func firstNonEmptyMarkdownLine(values ...string) string {
	for _, value := range values {
		for _, line := range strings.Split(value, "\n") {
			line = strings.TrimSpace(line)
			if line != "" {
				return line
			}
		}
	}
	return ""
}
