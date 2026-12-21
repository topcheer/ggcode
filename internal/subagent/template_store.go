package subagent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/util"
)

const (
	// namedAgentTemplateVersion is the schema version Save writes. Files
	// created before versioning have no "version" field; they load as this
	// version (0 on disk means "legacy", never a second format to support).
	namedAgentTemplateVersion = 1

	// templateLockFileName is the cross-process lock inside a template store
	// directory. Two ggcode processes sharing a workspace share this dir, so
	// Save/Delete must serialize on a file, not only on the in-process mutex.
	templateLockFileName = ".lock"

	// templateLockRetryInterval is how often a blocked writer retries while
	// another process holds the lock.
	templateLockRetryInterval = 50 * time.Millisecond

	// templateLockTimeout bounds the wait for a live holder. A writer that
	// cannot get the lock in time reports an error instead of blocking the
	// tool call forever.
	templateLockTimeout = 2 * time.Second

	// templateLockStaleAfter is the age at which a lock file is treated as
	// abandoned: its owner died (crash, kill -9) without removing it. Reclaim
	// it so a dead process cannot wedge every later Save/Delete.
	templateLockStaleAfter = 30 * time.Second
)

type NamedAgentTemplate struct {
	Name         string    `json:"name"`
	Description  string    `json:"description"`
	SystemPrompt string    `json:"system_prompt"`
	Tools        []string  `json:"tools,omitempty"`
	BlockedTools []string  `json:"blocked_tools,omitempty"`
	MCPServers   []string  `json:"mcp_servers,omitempty"`
	Model        string    `json:"model,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	Version      int       `json:"version,omitempty"`
}

type TemplateStore struct {
	dir string

	touchOnce sync.Once

	mu sync.Mutex
}

func NewTemplateStore(workspace string) *TemplateStore {
	home := config.HomeDir()
	normalized := normalizeWorkspacePath(workspace)
	h := sha256Hash(normalized)
	return &TemplateStore{
		dir: filepath.Join(home, ".ggcode", "subagents", h),
	}
}

func (s *TemplateStore) TemplateDir() string {
	return s.dir
}

// acquireTemplateLock takes the cross-process lock for a template store
// directory and returns the function that releases it. The lock is a file
// created with O_CREATE|O_EXCL: the process that creates it owns the store
// until release removes it, so a portable filesystem is enough (no flock and
// no platform-specific syscall).
//
// A live holder is retried every templateLockRetryInterval for at most
// templateLockTimeout; a lock older than templateLockStaleAfter is treated as
// abandoned and reclaimed, so a process that died without releasing cannot
// wedge the store. Callers must take this lock BEFORE the in-process mutex
// and defer both releases, which keeps one global lock order (file, then mu)
// and makes an in-process deadlock impossible.
func acquireTemplateLock(dir string) (release func(), err error) {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, fmt.Errorf("create subagent dir: %w", err)
	}
	path := filepath.Join(dir, templateLockFileName)
	deadline := time.Now().Add(templateLockTimeout)
	for {
		f, openErr := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if openErr == nil {
			// The pid is diagnostic only (a human reading the dir understands
			// which process owns it); a write failure does not void the lock.
			if _, werr := fmt.Fprintf(f, "%d\n", os.Getpid()); werr != nil {
				debug.Log("subagent", "template lock: writing owner pid to %s: %v", path, werr)
			}
			if cerr := f.Close(); cerr != nil {
				debug.Log("subagent", "template lock: closing %s: %v", path, cerr)
			}
			return func() {
				if rerr := os.Remove(path); rerr != nil && !os.IsNotExist(rerr) {
					debug.Log("subagent", "template lock: releasing %s: %v", path, rerr)
				}
			}, nil
		}
		if !os.IsExist(openErr) {
			return nil, fmt.Errorf("acquire template lock %s: %w", path, openErr)
		}
		if info, statErr := os.Stat(path); statErr == nil && time.Since(info.ModTime()) > templateLockStaleAfter {
			if rerr := os.Remove(path); rerr == nil {
				debug.Log("subagent", "template lock: removed stale lock %s", path)
				continue
			}
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("template store %s is locked by another process (lock file %s): timed out after %s", dir, path, templateLockTimeout)
		}
		time.Sleep(templateLockRetryInterval)
	}
}

func (s *TemplateStore) Save(t NamedAgentTemplate) error {
	release, err := acquireTemplateLock(s.dir)
	if err != nil {
		return err
	}
	defer release()

	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()

	if existing, err := s.loadByName(t.Name); err == nil && !existing.CreatedAt.IsZero() {
		t.CreatedAt = existing.CreatedAt
	} else if t.CreatedAt.IsZero() {
		t.CreatedAt = now
	}
	t.UpdatedAt = now
	t.Version = namedAgentTemplateVersion
	data, err := json.MarshalIndent(t, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal template: %w", err)
	}
	path := filepath.Join(s.dir, sanitizeName(t.Name)+".json")

	if raw, rerr := os.ReadFile(path); rerr == nil {
		var onDisk NamedAgentTemplate

		if jerr := json.Unmarshal(raw, &onDisk); jerr == nil {
			if onDisk.Name != "" &&
				strings.TrimSpace(strings.ToLower(onDisk.Name)) != strings.TrimSpace(strings.ToLower(t.Name)) {
				return fmt.Errorf("template name %q collides with existing %q (same sanitized filename); choose a different name", t.Name, onDisk.Name)
			}
		} else {

			debug.Log("subagent", "Save: template file %s is unparseable (%v); overwriting to rebuild it", path, jerr)
		}
	}

	if err := util.AtomicWriteFile(path, data, 0644); err != nil {
		return fmt.Errorf("write template: %w", err)
	}
	return nil
}

func (s *TemplateStore) LoadExisting(name string) (NamedAgentTemplate, bool) {
	t, err := s.Load(name)
	if err != nil {
		return NamedAgentTemplate{}, false
	}
	return t, true
}

func (s *TemplateStore) Load(name string) (NamedAgentTemplate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loadByName(name)
}

func (s *TemplateStore) loadByName(name string) (NamedAgentTemplate, error) {
	path := filepath.Join(s.dir, sanitizeName(name)+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		return NamedAgentTemplate{}, fmt.Errorf("load template %q: %w", name, err)
	}
	var t NamedAgentTemplate
	if err := json.Unmarshal(data, &t); err != nil {
		return NamedAgentTemplate{}, fmt.Errorf("unmarshal template %q: %w", name, err)
	}
	if t.Version == 0 {
		// Legacy file written before versioning: present it as the current
		// version so callers see one shape. Save upgrades it on next write.
		t.Version = namedAgentTemplateVersion
	}

	if t.Name != "" && strings.TrimSpace(strings.ToLower(t.Name)) != strings.TrimSpace(strings.ToLower(name)) {
		return NamedAgentTemplate{}, fmt.Errorf("load template %q: filename collision with %q", name, t.Name)
	}

	s.touchOnce.Do(func() {
		now := time.Now()
		if err := os.Chtimes(s.dir, now, now); err != nil {

			debug.Log("subagent", "template store: Chtimes liveness touch failed for %s: %v", s.dir, err)
		}
	})
	return t, nil
}

func (s *TemplateStore) List() ([]NamedAgentTemplate, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("list templates: %w", err)
	}
	var result []NamedAgentTemplate
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.dir, entry.Name()))
		if err != nil {

			debug.Log("subagent", "List: skipping unreadable template file %s: %v", entry.Name(), err)
			continue
		}
		var t NamedAgentTemplate
		if jerr := json.Unmarshal(data, &t); jerr != nil {

			debug.Log("subagent", "List: skipping unparseable template file %s: %v", entry.Name(), jerr)
			continue
		}
		if t.Version == 0 {
			t.Version = namedAgentTemplateVersion
		}
		result = append(result, t)
	}
	sort.Slice(result, func(i, j int) bool {
		return result[i].Name < result[j].Name
	})
	return result, nil
}

func (s *TemplateStore) Delete(name string) error {
	release, err := acquireTemplateLock(s.dir)
	if err != nil {
		return err
	}
	defer release()

	s.mu.Lock()
	defer s.mu.Unlock()

	path := filepath.Join(s.dir, sanitizeName(name)+".json")
	data, err := os.ReadFile(path)
	if err == nil {
		var stored NamedAgentTemplate

		if jsonErr := json.Unmarshal(data, &stored); jsonErr == nil && stored.Name != "" &&
			strings.TrimSpace(strings.ToLower(stored.Name)) != strings.TrimSpace(strings.ToLower(name)) {
			return fmt.Errorf("template file %q belongs to %q, not %q — refusing to delete the wrong template", sanitizeName(name)+".json", stored.Name, name)
		}
	}
	if err := os.Remove(path); err != nil {
		return fmt.Errorf("delete template %q: %w", name, err)
	}
	return nil
}

func sanitizeName(name string) string {
	r := strings.NewReplacer("/", "_", "\\", "_", ":", "_", " ", "_")
	return r.Replace(strings.ToLower(strings.TrimSpace(name)))
}

func normalizeWorkspacePath(workspace string) string {
	trimmed := strings.TrimSpace(workspace)
	if trimmed == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(trimmed); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(trimmed)
}

func sha256Hash(s string) string {
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])[:16]
}

func SubagentsRoot() string {
	return filepath.Join(config.HomeDir(), ".ggcode", "subagents")
}

func SweepStaleWorkspaceDirs(currentWorkspace string, olderThan time.Duration) int {
	root := SubagentsRoot()
	entries, err := os.ReadDir(root)
	if err != nil {
		return 0
	}
	keep := ""
	if normalized := normalizeWorkspacePath(currentWorkspace); normalized != "" {
		keep = sha256Hash(normalized)
	}
	cutoff := time.Now().Add(-olderThan)
	removed := 0
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		if name == keep {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.ModTime().After(cutoff) {
			continue
		}
		if err := os.RemoveAll(filepath.Join(root, name)); err != nil {
			debug.Log("subagent", "sweep: removing stale workspace dir %s: %v", name, err)
			continue
		}
		removed++
	}
	if removed > 0 {
		debug.Log("subagent", "sweep: removed %d stale subagent workspace dir(s) older than %s", removed, olderThan)
	}
	return removed
}
