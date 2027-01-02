//go:build darwin || linux

package tool

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// startDetached is the reaper used by fire-and-forget launchers such as the
// simulator frontend `open -a`. A short-lived child must be Wait()ed and
// disappear from ps, not remain as a zombie for the life of the process.
func TestStartDetachedReapsShortLivedChild(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("/bin/sh not present")
	}

	cmd := exec.Command("/bin/sh", "-c", "exit 0")
	if err := startDetached(cmd); err != nil {
		t.Fatalf("startDetached: %v", err)
	}
	pid := cmd.Process.Pid

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		out, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
		if err != nil || strings.TrimSpace(string(out)) == "" {
			return
		}
		if strings.HasPrefix(strings.TrimSpace(string(out)), "Z") {
			t.Fatalf("pid %d is a zombie after startDetached: state %q", pid, strings.TrimSpace(string(out)))
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("pid %d was not reaped within 5s after startDetached", pid)
}
