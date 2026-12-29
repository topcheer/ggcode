package im

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The dummy adapter's port file is written and removed by the adapter: the
// configured path is kept only under the working directory or the temp dir
// (the eval example's ".tmp/...", a test's t.TempDir()), never an arbitrary
// file a config could aim it at.
func TestDummyPortFileStaysUnderTheWorkingDirectoryOrTemp(t *testing.T) {
	wd := t.TempDir()
	t.Chdir(wd)
	sep := string(os.PathSeparator)

	if got := dummyPortFile(map[string]interface{}{"port_file": ".tmp/dummy-adapter-port"}); got != filepath.Join(wd, ".tmp", "dummy-adapter-port") {
		t.Fatalf("a relative port file resolves under the working directory, got %q", got)
	}
	inTmp := filepath.Join(t.TempDir(), "x.port")
	if got := dummyPortFile(map[string]interface{}{"port_file": inTmp}); got != inTmp {
		t.Fatalf("a port file under the temp dir is kept, got %q", got)
	}
	if got := dummyPortFile(map[string]interface{}{"port_file": " "}); got != "" {
		t.Fatalf("no port file configured, got %q", got)
	}
	// Out of both: /etc directly, and a relative climb that lands there.
	escape := strings.Repeat(".."+sep, 12) + "etc" + sep + "passwd"
	for _, raw := range []string{sep + "etc" + sep + "passwd", escape} {
		if got := dummyPortFile(map[string]interface{}{"port_file": raw}); got != "" {
			t.Fatalf("a port file outside the working directory and the temp dir must be ignored, %q -> %q", raw, got)
		}
	}
}
