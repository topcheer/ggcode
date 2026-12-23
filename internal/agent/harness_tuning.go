package agent

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/util"
)

// Manual guidance-tag overrides.
//
// `/guidance suppress <tag>` writes a tier-0 override for a guidance
// hint tag into ~/.ggcode/harness-overrides.json and the guidance budget
// stops delivering that tag; `/guidance reset <tag>` removes it again.
//
// The automatic tuner that used to live here (end-of-run flush -> stale
// heuristic detector -> "override accepted") was removed: it silently
// suppressed hints for the model across every workspace based on a proxy
// (whether later runs delivered any hint whose text contained "error" or
// "fail"), with no config key and no user-visible event.

const tuningSuppressTier = 0

type tierOverride struct {
	Tier      int       `json:"tier"`
	Version   int       `json:"version"`
	Model     string    `json:"model,omitempty"`
	AppliedAt time.Time `json:"applied_at"`
}

type harnessOverride map[string]tierOverride

var (
	harnessMu        sync.Mutex
	harnessOverrides harnessOverride
	harnessPathFn    = defaultHarnessOverridesPath
)

func defaultHarnessOverridesPath() string {
	home := util.HomeDir()
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".ggcode", "harness-overrides.json")
}

func loadHarnessOverrides(path string) harnessOverride {
	o := harnessOverride{}
	b, err := os.ReadFile(path)
	if err != nil {
		return o
	}
	if err := json.Unmarshal(b, &o); err != nil {
		debug.Log("harness-tuning", "corrupt override store %s (%v), backed up", path, err)
		_ = os.Rename(path, path+".bak")
		return harnessOverride{}
	}
	if o == nil {
		o = harnessOverride{}
	}
	return o
}

func storeHarnessOverrides(path string, o harnessOverride) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(o, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "harness-overrides-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return err
	}
	if err := os.Chmod(tmpName, 0644); err != nil {
		os.Remove(tmpName)
		return err
	}
	return os.Rename(tmpName, path)
}

func harnessOverrideSuppresses(tag string) bool {
	return !ApplyOverridesToAllow(func(string) bool { return true })(tag)
}

func ApplyOverridesToAllow(allow func(tag string) bool) func(tag string) bool {
	return func(tag string) bool {
		if path := harnessPathFn(); path != "" {
			harnessMu.Lock()
			if harnessOverrides == nil {
				harnessOverrides = loadHarnessOverrides(path)
			}
			ov, ok := harnessOverrides[tag]
			harnessMu.Unlock()
			if ok && ov.Tier <= tuningSuppressTier {
				return false
			}
		}
		if allow == nil {
			return true
		}
		return allow(tag)
	}
}

// SetHarnessSuppressed records a manual suppress for a guidance tag.
func SetHarnessSuppressed(tag string) error {
	if tag == "" {
		return errors.New("harness override: empty tag")
	}
	path := harnessPathFn()
	if path == "" {
		return errors.New("harness override: store path unavailable")
	}
	harnessMu.Lock()
	defer harnessMu.Unlock()
	cur := loadHarnessOverrides(path)
	cur[tag] = tierOverride{Tier: tuningSuppressTier, Version: 1, Model: "manual", AppliedAt: time.Now().UTC()}
	if err := storeHarnessOverrides(path, cur); err != nil {
		return err
	}
	harnessOverrides = cur
	debug.Log("harness-tuning", "manual suppress: %q", tag)
	return nil
}

// ClearHarnessOverride removes a manual suppress; it reports whether one existed.
func ClearHarnessOverride(tag string) (bool, error) {
	if tag == "" {
		return false, errors.New("harness override: empty tag")
	}
	path := harnessPathFn()
	if path == "" {
		return false, errors.New("harness override: store path unavailable")
	}
	harnessMu.Lock()
	defer harnessMu.Unlock()
	cur := loadHarnessOverrides(path)
	if _, ok := cur[tag]; !ok {
		return false, nil
	}
	delete(cur, tag)
	if err := storeHarnessOverrides(path, cur); err != nil {
		return false, err
	}
	harnessOverrides = cur
	debug.Log("harness-tuning", "manual reset: %q", tag)
	return true, nil
}
