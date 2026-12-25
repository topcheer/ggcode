package screencap

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/topcheer/ggcode/internal/debug"
)

// helperName is the boot-disk copy of the running binary.
const helperName = "ggcode-screen-capture"

// HelperSubcommand runs the helper loop inside the copied binary.
const HelperSubcommand = "screen-capture-helper"

var (
	userConfigDirFn = os.UserConfigDir
	executableFn    = os.Executable
	// bootDiskFn reports whether a path sits on the boot disk; darwin+cgo
	// wires it to the mac package's volume rule, every other build keeps
	// the helper unavailable (no in-process capture to serve anyway).
	bootDiskFn = func(string) bool { return false }

	ensureOnce = new(sync.Once)
	ensurePath string
	ensureOK   bool
	ensureWhy  string // the last refusal, for the debug log and pins
)

// HelperDir is where the copy lives: the user's application-support
// directory, which is on the boot disk's Data volume even when the ggcode
// binary itself runs from an external disk.
func HelperDir() (string, error) {
	base, err := userConfigDirFn()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "ggcode", "screen-capture"), nil
}

// ensureHelper places the running binary on the boot disk once per process
// and returns the copy's path. The copy must be byte-identical (size and
// sha256) so a rebuilt binary never serves through a stale copy. ok=false
// means the helper is unavailable: not on the boot disk, unwritable, or the
// binary unreadable - the seat then keeps its screencapture CLI fallback.
func ensureHelper() (string, bool) {
	ensureOnce.Do(func() { ensurePath, ensureOK = copyHelper() })
	return ensurePath, ensureOK
}

func copyHelper() (string, bool) {
	refuse := func(err error) (string, bool) {
		ensureWhy = err.Error()
		debug.Log("screen", "capture helper unavailable: %v", err)
		return "", false
	}
	dir, err := HelperDir()
	if err != nil {
		return refuse(err)
	}
	// Judge the user config dir (always present) before creating anything: a
	// config dir on another disk means no helper - and no stray directory.
	if !bootDiskFn(filepath.Dir(filepath.Dir(dir))) {
		return refuse(fmt.Errorf("%s is not on the boot disk", filepath.Dir(filepath.Dir(dir))))
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return refuse(err)
	}
	if !bootDiskFn(dir) {
		return refuse(fmt.Errorf("%s is not on the boot disk", dir))
	}
	if !bootDiskFn(dir) {
		// The same sandbox rule that breaks replayd for an external
		// executable would break it for a helper placed next to it.
		return refuse(fmt.Errorf("%s is not on the boot disk", dir))
	}
	exe, err := executableFn()
	if err != nil {
		return refuse(err)
	}
	// The kernel's executable path is not symlink-resolved; judge the file.
	if resolved, rerr := filepath.EvalSymlinks(exe); rerr == nil {
		exe = resolved
	}
	size, sum, err := fileDigest(exe)
	if err != nil {
		return refuse(err)
	}
	dst := filepath.Join(dir, helperName)
	if dsize, dsum, derr := fileDigest(dst); derr == nil && dsize == size && dsum == sum {
		return dst, true // the copy already matches: no rewrite
	}
	if err := copyExecutable(exe, dst); err != nil {
		return refuse(err)
	}
	return dst, true
}

// copyExecutable copies src over dst through a temp file in dst's directory
// (one filesystem, so the rename is atomic) with mode 0755.
func copyExecutable(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	tmp, err := os.CreateTemp(filepath.Dir(dst), helperName+".*.tmp")
	if err != nil {
		return err
	}
	if _, err := io.Copy(tmp, in); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Chmod(0o755); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), dst); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return nil
}

// fileDigest returns a file's size and sha256.
func fileDigest(path string) (int64, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return 0, "", err
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return 0, "", err
	}
	return st.Size(), hex.EncodeToString(h.Sum(nil)), nil
}
