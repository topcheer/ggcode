package tmux

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/util"
)

type LayoutPane struct {
	Purpose    string `json:"purpose"`
	Command    string `json:"command"`
	Horizontal bool   `json:"horizontal"`
	Size       string `json:"size"`
}

type paneStoreFile struct {
	Workspaces map[string]workspacePaneStore `json:"workspaces"`
}

type workspacePaneStore struct {
	Workspace string                  `json:"workspace"`
	Panes     []Pane                  `json:"panes"`
	Layouts   map[string][]LayoutPane `json:"layouts,omitempty"`
}

func defaultPaneStorePath() string {
	home := os.Getenv("HOME")
	if strings.TrimSpace(home) == "" {
		if userHome := util.HomeDir(); userHome != "" {
			home = userHome
		}
	}
	if strings.TrimSpace(home) == "" {
		return filepath.Join(".ggcode", "tmux-panes.json")
	}
	return filepath.Join(home, ".ggcode", "tmux-panes.json")
}

func workspaceKey(workspace string) string {
	sum := sha256.Sum256([]byte(normalizeWorkspace(workspace)))
	return hex.EncodeToString(sum[:])
}

func loadWorkspaceState(path, workspace string) ([]Pane, map[string][]LayoutPane, error) {
	store, err := readPaneStore(path)
	if err != nil {
		return nil, nil, err
	}
	entry, ok := store.Workspaces[workspaceKey(workspace)]
	if !ok {
		return nil, nil, nil
	}
	panes := make([]Pane, 0, len(entry.Panes))
	for _, pane := range entry.Panes {
		if strings.TrimSpace(pane.ID) == "" {
			continue
		}
		if strings.TrimSpace(pane.Workspace) == "" {
			pane.Workspace = entry.Workspace
		}
		panes = append(panes, pane)
	}
	layouts := cloneLayouts(entry.Layouts)
	return panes, layouts, nil
}

func saveWorkspaceState(path, workspace string, panes []Pane, layouts map[string][]LayoutPane) error {

	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create tmux pane store directory: %w", err)
	}

	unlock, err := lockTmuxStore(path)
	if err != nil {
		return fmt.Errorf("lock tmux pane store: %w", err)
	}
	defer unlock()

	store, err := readPaneStore(path)
	if err != nil {
		return err
	}
	if store.Workspaces == nil {
		store.Workspaces = make(map[string]workspacePaneStore)
	}
	workspace = normalizeWorkspace(workspace)
	key := workspaceKey(workspace)
	filtered := make([]Pane, 0, len(panes))
	for _, pane := range panes {
		if strings.TrimSpace(pane.ID) == "" {
			continue
		}
		if strings.TrimSpace(pane.Workspace) == "" {
			pane.Workspace = workspace
		}
		filtered = append(filtered, pane)
	}
	store.Workspaces[key] = workspacePaneStore{Workspace: workspace, Panes: filtered, Layouts: cloneLayouts(layouts)}
	data, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal tmux pane store: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create tmux pane store directory: %w", err)
	}

	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".tmp*")
	if err != nil {
		return fmt.Errorf("create tmux pane store temp: %w", err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		_ = os.Remove(tmpName)
		return fmt.Errorf("write tmux pane store: %w", err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("close tmux pane store temp: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("rename tmux pane store: %w", err)
	}
	return nil
}

func cloneLayouts(layouts map[string][]LayoutPane) map[string][]LayoutPane {
	if len(layouts) == 0 {
		return nil
	}
	clone := make(map[string][]LayoutPane, len(layouts))
	for name, panes := range layouts {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		clone[name] = append([]LayoutPane(nil), panes...)
	}
	return clone
}

func readPaneStore(path string) (paneStoreFile, error) {
	var store paneStoreFile
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		store.Workspaces = make(map[string]workspacePaneStore)
		return store, nil
	}
	if err != nil {
		return store, fmt.Errorf("read tmux pane store: %w", err)
	}
	if len(data) == 0 {
		store.Workspaces = make(map[string]workspacePaneStore)
		return store, nil
	}
	if err := json.Unmarshal(data, &store); err != nil {

		quarantine := fmt.Sprintf("%s.corrupt-%d", path, time.Now().Unix())
		if rerr := os.Rename(path, quarantine); rerr == nil {
			debug.Log("tmux", "pane store unparseable (%v); quarantined to %s, rebuilding from empty (#4681)", err, quarantine)
			store = paneStoreFile{Workspaces: make(map[string]workspacePaneStore)}
			return store, nil
		}
		return store, fmt.Errorf("parse tmux pane store: %w", err)
	}
	if store.Workspaces == nil {
		store.Workspaces = make(map[string]workspacePaneStore)
	}
	return store, nil
}

func lockTmuxStore(path string) (func(), error) {
	return lockStoreFileCrossProc(path)
}
