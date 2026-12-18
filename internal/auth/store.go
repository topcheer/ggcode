package auth

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/util"
)

const (
	ProviderGitHubCopilot = "github-copilot"
	ProviderAnthropic     = "anthropic"
)

type Info struct {
	ProviderID    string    `json:"provider_id"`
	Type          string    `json:"type"`
	AccessToken   string    `json:"access_token,omitempty"`
	RefreshToken  string    `json:"refresh_token,omitempty"`
	EnterpriseURL string    `json:"enterprise_url,omitempty"`
	OAuthIssuer   string    `json:"oauth_issuer,omitempty"`
	OAuthResource string    `json:"oauth_resource,omitempty"`
	OAuthClientID string    `json:"oauth_client_id,omitempty"`
	OAuthSecret   string    `json:"oauth_client_secret,omitempty"`
	ExpiresAt     time.Time `json:"expires_at,omitempty"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type Store struct {
	path string
}

var (
	storeMuRegistryMu sync.Mutex
	storeMuRegistry   = map[string]*sync.Mutex{}
)

func muFor(path string) *sync.Mutex {
	storeMuRegistryMu.Lock()
	defer storeMuRegistryMu.Unlock()
	if m, ok := storeMuRegistry[path]; ok {
		return m
	}
	m := &sync.Mutex{}
	storeMuRegistry[path] = m
	return m
}

func DefaultPath() string {
	return filepath.Join(util.HomeDir(), ".ggcode", "provider_auth.json")
}

func NewStore(path string) *Store {
	path = strings.TrimSpace(path)
	if path == "" {
		path = DefaultPath()
	}
	return &Store{path: path}
}

func DefaultStore() *Store {
	return NewStore(DefaultPath())
}

func (s *Store) Load(providerID string) (*Info, error) {
	m := muFor(s.path)
	m.Lock()
	defer m.Unlock()
	return s.loadLocked(providerID)
}

func (s *Store) loadLocked(providerID string) (*Info, error) {
	all, err := s.loadAll()
	if err != nil {
		return nil, err
	}
	info, ok := all[strings.TrimSpace(providerID)]
	if !ok {
		return nil, nil
	}
	copy := info
	return &copy, nil
}

func (s *Store) Save(info *Info) error {
	m := muFor(s.path)
	m.Lock()
	defer m.Unlock()
	if info == nil {
		return fmt.Errorf("auth info is nil")
	}
	providerID := strings.TrimSpace(info.ProviderID)
	if providerID == "" {
		return fmt.Errorf("provider id is empty")
	}
	if strings.TrimSpace(info.Type) == "" {
		return fmt.Errorf("auth type is empty")
	}

	all, err := s.loadAll()
	if err != nil {
		return err
	}
	next := *info
	next.ProviderID = providerID
	next.UpdatedAt = time.Now()
	all[providerID] = next
	return s.withFileLock(s.saveAll, all)
}

func (s *Store) Delete(providerID string) error {
	m := muFor(s.path)
	m.Lock()
	defer m.Unlock()
	all, err := s.loadAll()
	if err != nil {
		return err
	}
	delete(all, strings.TrimSpace(providerID))
	return s.withFileLock(s.saveAll, all)
}

func (s *Store) withFileLock(fn func(map[string]Info) error, all map[string]Info) error {
	return s.withLock(func() error { return fn(all) })
}

// withLock runs fn under the store's cross-process file lock. Fail-open like
// the save paths: an unwritable directory must not make every store
// operation fail, and the per-path in-process mutex still holds.
func (s *Store) withLock(fn func() error) error {
	unlock, err := util.FileLock(s.path + ".lock")
	if err != nil {
		debug.Log("auth", "auth store lock unavailable (proceeding unlocked): %v", err)
		return fn()
	}
	defer unlock()
	return fn()
}

// sameRefreshSnapshot reports whether the on-disk record cur is still the
// snapshot a refresh was started from.
func sameRefreshSnapshot(cur, stale Info) bool {
	return cur.UpdatedAt.Equal(stale.UpdatedAt) &&
		cur.RefreshToken == stale.RefreshToken &&
		cur.AccessToken == stale.AccessToken
}

// SaveIfStale persists fresh unless the on-disk record for the provider has
// moved on since the caller read stale - another ggcode process completed the
// same refresh meanwhile, or the user re-logged in or out. A moved-on record
// is kept and returned untouched so a slow refresher never overwrites a
// credential fresher than its own; an absent one is not resurrected (nil).
// The comparison and the write both run under the store's cross-process
// file lock with a fresh read inside it.
func (s *Store) SaveIfStale(stale, fresh *Info) (*Info, error) {
	if stale == nil || fresh == nil {
		return nil, fmt.Errorf("auth info is nil")
	}
	return s.swapIfStale(stale, fresh)
}

// DeleteIfStale removes stale.ProviderID unless the on-disk record has moved
// on since the caller read stale. A refresh token the server rejects because
// another process already rotated it must not take that process's new
// credential down with it. Returns the record kept on disk (nil when it was
// deleted or already gone).
func (s *Store) DeleteIfStale(stale *Info) (*Info, error) {
	if stale == nil {
		return nil, fmt.Errorf("auth info is nil")
	}
	return s.swapIfStale(stale, nil)
}

// swapIfStale is the compare-and-swap behind SaveIfStale/DeleteIfStale:
// fresh replaces the record when it is still the stale snapshot, nil removes
// it; otherwise the current record wins and is returned as kept.
func (s *Store) swapIfStale(stale, fresh *Info) (*Info, error) {
	providerID := strings.TrimSpace(stale.ProviderID)
	if providerID == "" {
		return nil, fmt.Errorf("provider id is empty")
	}
	m := muFor(s.path)
	m.Lock()
	defer m.Unlock()

	var kept *Info
	err := s.withLock(func() error {
		all, err := s.loadAll()
		if err != nil {
			return err
		}
		cur, ok := all[providerID]
		if !ok || !sameRefreshSnapshot(cur, *stale) {
			if ok {
				c := cur
				kept = &c
			}
			return nil
		}
		if fresh == nil {
			delete(all, providerID)
		} else {
			next := *fresh
			next.ProviderID = providerID
			next.UpdatedAt = time.Now()
			all[providerID] = next
			kept = &next
		}
		return s.saveAll(all)
	})
	return kept, err
}

func (i *Info) IsExpired() bool {
	if i == nil {
		return true
	}
	if i.ExpiresAt.IsZero() {
		return false
	}
	return time.Now().Add(5 * time.Minute).After(i.ExpiresAt)
}

func (s *Store) HasUsableToken(providerID string) (bool, error) {
	m := muFor(s.path)
	m.Lock()
	defer m.Unlock()
	info, err := s.loadLocked(providerID)
	if err != nil || info == nil {
		return false, err
	}
	if strings.TrimSpace(info.AccessToken) == "" {
		return false, nil
	}
	if !info.ExpiresAt.IsZero() && time.Now().After(info.ExpiresAt) {
		if time.Now().Sub(info.ExpiresAt) < 30*time.Second {
			return true, nil
		}
		return false, nil
	}
	return true, nil
}

func (s *Store) loadAll() (map[string]Info, error) {
	data, err := os.ReadFile(s.path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]Info{}, nil
		}
		return nil, fmt.Errorf("reading auth store: %w", err)
	}
	if len(data) == 0 {
		return map[string]Info{}, nil
	}
	var all map[string]Info
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, fmt.Errorf("parsing auth store: %w", err)
	}
	if all == nil {
		all = map[string]Info{}
	}
	return all, nil
}

func (s *Store) saveAll(all map[string]Info) error {
	if all == nil {
		all = map[string]Info{}
	}
	data, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return fmt.Errorf("marshaling auth store: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return fmt.Errorf("creating auth store directory: %w", err)
	}
	f, err := os.CreateTemp(filepath.Dir(s.path), filepath.Base(s.path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("creating auth store temp file: %w", err)
	}
	tmp := f.Name()
	if _, err := f.Write(append(data, '\n')); err != nil {
		f.Close()
		_ = os.Remove(tmp)
		return fmt.Errorf("writing auth store: %w", err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("writing auth store: %w", err)
	}
	if err := os.Rename(tmp, s.path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("renaming auth store: %w", err)
	}
	return nil
}
