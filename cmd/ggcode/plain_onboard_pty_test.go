package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty/v2"
	"github.com/topcheer/ggcode/internal/config"
)

// The plain wizard reads the API key with terminal echo switched off (B3
// review B1): on a pty, a typed key must not appear anywhere in the
// terminal transcript, while still reaching keys.env. The Bubble Tea wizard
// masks the field with bullets; before this fix the pty line discipline
// echoed the key in cleartext.

const (
	ptyChildEnv  = "GGCODE_PLAIN_ONBOARD_PTY_CHILD"
	ptyKeyEnv    = "GGCODE_PLAIN_ONBOARD_PTY_KEY"
	ptyHomeEnv   = "GGCODE_PLAIN_ONBOARD_PTY_HOME"
	ptyVendorEnv = "GGCODE_PLAIN_ONBOARD_PTY_VENDOR"
)

// TestPlainOnboardPtyChild is the re-exec'd child of
// TestPlainOnboardPtyDoesNotEchoTypedKey: it runs the real wizard on the pty
// it was started with and reports whether the typed key reached keys.env.
func TestPlainOnboardPtyChild(t *testing.T) {
	if os.Getenv(ptyChildEnv) != "1" {
		t.Skip("child of TestPlainOnboardPtyDoesNotEchoTypedKey only")
	}
	home := os.Getenv(ptyHomeEnv)
	path := filepath.Join(home, ".ggcode", "ggcode.yaml")
	cfg, err := config.LoadWithInstance(path, home)
	if err != nil {
		fmt.Println("CHILD_ERR config:", err)
		os.Exit(2)
	}
	if err := runPlainOnboardAndRestart(cfg, false); err != nil {
		fmt.Println("CHILD_ERR wizard:", err)
		os.Exit(3)
	}
	keysEnv, _ := os.ReadFile(config.KeysEnvPath())
	fmt.Printf("CHILD_DONE keymatch=%v\n", strings.Contains(string(keysEnv), os.Getenv(ptyKeyEnv)))
	os.Exit(0)
}

type ptyTranscript struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (p *ptyTranscript) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.buf.Write(b)
}

func (p *ptyTranscript) String() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.buf.String()
}

func ptyWaitFor(t *testing.T, tr *ptyTranscript, what string, cond func(string) bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if cond(tr.String()) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s; transcript:\n%s", what, tr.String())
}

func TestPlainOnboardPtyDoesNotEchoTypedKey(t *testing.T) {
	if testing.Short() {
		t.Skip("pty re-exec test")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Skipf("no test binary: %v", err)
	}
	home := t.TempDir()
	key := "sk-pty-SECRET-key-98765"
	// Prefer a preset that ships a literal key hint and asks for a key
	// (Google Gemini / Moonshot / Z.ai on the shipped list), so the hint
	// guard is exercised on the pty too; any key-asking preset otherwise.
	vendor := ""
	for _, p := range config.VendorPresets() {
		if p.NeedsAPIKey && len(strings.TrimSpace(p.APIKeyEnvHint)) >= 8 && !plainOnboardLooksLikeEnvName(p.APIKeyEnvHint) {
			vendor = p.DisplayName
			break
		}
	}
	if vendor == "" {
		for _, p := range config.VendorPresets() {
			if p.NeedsAPIKey {
				vendor = p.DisplayName
				break
			}
		}
	}
	if vendor == "" {
		t.Skip("no vendor preset asks for an API key")
	}

	cmd := exec.Command(exe, "-test.run=^TestPlainOnboardPtyChild$")
	for _, e := range os.Environ() {
		if strings.HasPrefix(e, "HOME=") || strings.HasPrefix(e, "TERM=") || strings.HasPrefix(e, "HTTPS_PROXY=") || strings.HasPrefix(e, "HTTP_PROXY=") || strings.HasPrefix(e, "https_proxy=") || strings.HasPrefix(e, "http_proxy=") {
			continue
		}
		cmd.Env = append(cmd.Env, e)
	}
	cmd.Dir = home
	cmd.Env = append(cmd.Env,
		"TERM=dumb",
		"GGCODE_PLAIN_ONBOARD_PTY_CHILD=1",
		ptyKeyEnv+"="+key,
		ptyHomeEnv+"="+home,
		// Model discovery must not leave the machine: a dead proxy fails it
		// at once and the wizard falls back to the preset list.
		"HTTPS_PROXY=http://127.0.0.1:9",
		"HTTP_PROXY=http://127.0.0.1:9",
	)
	tr := &ptyTranscript{}
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: 100, Rows: 40})
	if err != nil {
		t.Skipf("cannot start a pty here: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := ptmx.Read(buf)
			if n > 0 {
				tr.Write(buf[:n])
			}
			if err != nil {
				break
			}
		}
	}()
	go func() { done <- cmd.Wait() }()

	ptyWaitFor(t, tr, "the language menu", func(s string) bool { return strings.Contains(s, "Language") })
	ptmx.Write([]byte("1\n"))
	ptyWaitFor(t, tr, "the provider menu", func(s string) bool { return strings.Contains(s, "Provider") })
	ptmx.Write([]byte(vendor + "\n"))
	// Vendors with several endpoints ask which one first; single-endpoint
	// vendors go straight to the key.
	ptyWaitFor(t, tr, "the endpoint menu or the key prompt", func(s string) bool {
		return strings.Contains(s, "Endpoint:") || strings.Contains(s, "API key")
	})
	if strings.Contains(tr.String(), "Endpoint:") {
		_, _ = ptmx.Write([]byte("\n"))
		ptyWaitFor(t, tr, "the API key prompt", func(s string) bool { return strings.Contains(s, "API key") })
	}
	if before := tr.String(); !strings.Contains(before, "input hidden") {
		t.Fatalf("on a terminal the key prompt must say the input is hidden:\n%s", before)
	}
	_, _ = ptmx.Write([]byte(key + "\n"))
	// Endpoint/model defaults, permission mode, A2A: Enter everywhere.
	time.Sleep(300 * time.Millisecond)
	_, _ = ptmx.Write([]byte("\n\n\n\n\n"))

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("child: %v\ntranscript:\n%s", err, tr.String())
		}
	case <-time.After(60 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatalf("child did not finish; transcript:\n%s", tr.String())
	}
	transcript := tr.String()
	if !strings.Contains(transcript, "CHILD_DONE keymatch=true") {
		t.Fatalf("the typed key must reach keys.env; transcript tail:\n%s", tailOf(transcript, 600))
	}
	if strings.Contains(transcript, key) {
		t.Fatalf("the typed key is echoed in cleartext in the pty transcript")
	}
	for _, p := range config.VendorPresets() {
		hint := strings.TrimSpace(p.APIKeyEnvHint)
		if len(hint) < 8 || plainOnboardLooksLikeEnvName(hint) {
			continue
		}
		if strings.Contains(transcript, hint) {
			t.Fatalf("vendor %s: literal key hint leaked into the pty transcript", p.ID)
		}
	}
}

func tailOf(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}
