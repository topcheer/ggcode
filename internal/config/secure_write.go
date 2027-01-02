package config

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/util"
)

const (
	secureConfigDirMode  os.FileMode = 0o700
	secureConfigFileMode os.FileMode = 0o600
)

func ensureSecureConfigDir(dir string) error {
	if err := os.MkdirAll(dir, secureConfigDirMode); err != nil {
		return fmt.Errorf("creating config directory: %w", err)
	}
	if err := os.Chmod(dir, secureConfigDirMode); err != nil {
		return fmt.Errorf("chmod config directory: %w", err)
	}
	return nil
}

// writeSecureConfigFile is the one write path behind every config file
// (ggcode.yaml, vendors.yaml, im.yaml, mcp_servers.yaml, instance and keys
// files; writeFileAtomic and rewriteYAML delegate here).
//
// A file that already holds exactly these bytes is left untouched. Load ends
// in Save, and Save re-derives the external files, so every Load used to
// rewrite all four files byte-identically and only bump their mtimes - on the
// shared host that made 35 seats' hot-reload watchers re-hash the "change" at
// once (2027-01-02 13:20:13). The comparison is a plain os.ReadFile, which
// works on Windows while another process holds the file open (Go opens with
// the share flags); the temp-file + rename mechanism below it is unchanged.
func writeSecureConfigFile(path string, data []byte) error {
	if skip, err := unchangedConfigFile(path, data); skip || err != nil {
		return err
	}
	if err := ensureSecureConfigDir(filepath.Dir(path)); err != nil {
		return err
	}
	if err := util.AtomicWriteFile(path, data, secureConfigFileMode); err != nil {
		return err
	}
	if err := os.Chmod(path, secureConfigFileMode); err != nil {
		return fmt.Errorf("chmod config file: %w", err)
	}
	return nil
}

// unchangedConfigFile reports whether path already holds exactly data. The
// file mode is tightened in that case, so a loosened file converges exactly
// as a write would have made it.
func unchangedConfigFile(path string, data []byte) (bool, error) {
	existing, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(existing, data) {
		return false, nil
	}
	if info, statErr := os.Stat(path); statErr == nil && info.Mode().Perm() != secureConfigFileMode {
		if err := os.Chmod(path, secureConfigFileMode); err != nil {
			return false, fmt.Errorf("chmod config file: %w", err)
		}
	}
	debug.Log("config", "skip write of %s: content unchanged", path)
	return true, nil
}
