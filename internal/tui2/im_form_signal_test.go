package tui2

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/im"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
)

// imSignalTestState records what the fake host saw and lets a test steer the
// probe / install answers.
type imSignalTestState struct {
	mu         sync.Mutex
	checks     []string
	checkErr   error
	checkGate  chan struct{} // when set, a probe blocks on it (to catch "Checking...")
	installs   int
	installOut string
	installErr error
	// installGate, when set, blocks an install on it (to catch "installing").
	installGate chan struct{}
	saved       []IMAdapterConfigInfo
}

func (st *imSignalTestState) snapshot() (checks []string, installs int) {
	st.mu.Lock()
	defer st.mu.Unlock()
	return append([]string(nil), st.checks...), st.installs
}

func (st *imSignalTestState) setCheck(err error, gate chan struct{}) {
	st.mu.Lock()
	st.checkErr, st.checkGate = err, gate
	st.mu.Unlock()
}

func (st *imSignalTestState) setInstall(out string, err error, gate chan struct{}) {
	st.mu.Lock()
	st.installOut, st.installErr, st.installGate = out, err, gate
	st.mu.Unlock()
}

// imSignalStatusText reads the daemon status line on the UI thread (use it
// inside a waitForUI / uiEval condition; posting from there would deadlock).
func imSignalStatusText(sh *Shell) string {
	if sh == nil || sh.imForm == nil || sh.imForm.daemon == nil || sh.imForm.daemon.status == nil {
		return ""
	}
	return sh.imForm.daemon.status.Value
}

// imSignalFormShell opens the Signal form (/signal, then n) with a fake host;
// docker decides whether the install is offered.
func imSignalFormShell(t *testing.T, language string, docker bool) (*Shell, tcell.SimulationScreen, *opentui.App, *imSignalTestState) {
	t.Helper()
	st := &imSignalTestState{}
	old := imSignalDaemonSettle
	imSignalDaemonSettle = 10 * time.Millisecond
	t.Cleanup(func() { imSignalDaemonSettle = old })
	sim := newSim(t, 110, 34)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "im-signal", Backend: &fakeBackend{},
		IMConfigProvider: func() []IMAdapterConfigInfo { return nil },
		OnIMSave: func(original string, in IMAdapterConfigInfo) (IMSaveResult, error) {
			st.mu.Lock()
			st.saved = append(st.saved, in)
			st.mu.Unlock()
			return IMSaveResult{}, nil
		},
		OnIMSignalDaemonCheck: func(baseURL string) error {
			st.mu.Lock()
			st.checks = append(st.checks, baseURL)
			err, gate := st.checkErr, st.checkGate
			st.mu.Unlock()
			if gate != nil {
				<-gate
			}
			return err
		},
		OnIMSignalDockerAvailable: func() bool { return docker },
		OnIMSignalDaemonInstall: func() (string, error) {
			st.mu.Lock()
			st.installs++
			out, err, gate := st.installOut, st.installErr, st.installGate
			st.mu.Unlock()
			if gate != nil {
				<-gate
			}
			return out, err
		},
	})
	if language != "" {
		sh.SetLanguage(language)
	}
	stop := startRun(t, app)
	t.Cleanup(stop)
	waitText(t, app, sim, "im-signal")
	typeAndEnter(sim, "/signal")
	waitForUI(t, app, "scoped panel open", func() bool { return sh.imPanel != nil })
	sim.InjectKey(tcell.KeyRune, 'n', 0)
	waitText(t, app, sim, "Setup Signal")
	waitForUI(t, app, "signal form open", func() bool { return sh.imForm != nil && sh.imForm.platform.ID == "signal" && sh.imForm.daemon != nil })
	return sh, sim, app, st
}

// imSignalKey sends a bare key through the form's root key handler, the way
// it reaches the form when no text field has the focus.
func imSignalKey(t *testing.T, app *opentui.App, sh *Shell, r rune) bool {
	t.Helper()
	return uiEval(t, app, func() bool {
		return sh.imForm.dlg.Root.KeyFunc(nil, &core.KeyEvent{Key: core.KeyRune, Rune: r})
	})
}

// The Signal form carries the legacy "signal-cli Daemon" step (S4#10): the
// probe runs when the form opens (against the blank base_url = the adapter's
// default) and shows reachable; r re-probes against the ENTERED base_url and
// an unreachable answer shows the legacy unavailable line with the install
// hint and the error; d installs only while docker is offered, shows
// "installing", records the result and re-probes to ok.
func TestIMSignalFormDaemonStatusRecheckAndInstall(t *testing.T) {
	sh, sim, app, st := imSignalFormShell(t, "", true)
	waitText(t, app, sim, "signal-cli Daemon")
	waitForUI(t, app, "initial probe reachable", func() bool { return imSignalStatusText(sh) == "✓ signal-cli-rest-api is reachable" })
	if checks, installs := st.snapshot(); len(checks) != 1 || checks[0] != "" || installs != 0 {
		t.Fatalf("initial probe = %v (installs %d), want one probe of the blank base_url and no install", checks, installs)
	}

	// The entered base_url is what gets probed; an unreachable daemon shows
	// the legacy lines with the error under them.
	uiEval(t, app, func() bool { return setIMFormField(sh.imForm, "base_url", " http://127.0.0.1:9999 ") })
	st.setCheck(errors.New("signal-cli daemon not reachable at http://127.0.0.1:9999: dial: refused"), nil)
	clickText(t, sim, app, "Re-check (r)")
	waitForUI(t, app, "unreachable after re-check", func() bool { return imSignalStatusText(sh) == "✕ signal-cli-rest-api is NOT reachable" })
	if got := uiEval(t, app, func() string { return sh.imForm.daemon.detail.Value }); !strings.Contains(got, "Press d to install via Docker, r to re-check") || !strings.Contains(got, "dial: refused") {
		t.Fatalf("detail = %q, want the legacy install hint and the probe error", got)
	}
	if checks, _ := st.snapshot(); strings.Join(checks, "|") != "|http://127.0.0.1:9999" {
		t.Fatalf("probes = %q, want the blank default first, then the entered base_url trimmed", checks)
	}
	// The bare r key reaches the form's key handler too (outside a text field).
	if !imSignalKey(t, app, sh, 'r') {
		t.Fatal("`r` on the signal form must be consumed as a re-check")
	}
	waitForUI(t, app, "r re-probed", func() bool { checks, _ := st.snapshot(); return len(checks) == 3 })

	// d installs: the installing note (the fake holds the install until the
	// note was seen), the transcript row, then the re-probe.
	installGate := make(chan struct{})
	st.setInstall("deadbeef", nil, installGate)
	st.setCheck(nil, nil)
	if !imSignalKey(t, app, sh, 'd') {
		t.Fatal("`d` on the signal form must be consumed as an install")
	}
	waitForUI(t, app, "installing", func() bool {
		return imSignalStatusText(sh) == "Installing signal-cli-rest-api via Docker (this may take a minute)..."
	})
	// The status line is set before the install goroutine records the
	// install, so under load the count can still read 0 here: poll for it
	// while the fake still holds the install (flaked at 0.06 s under
	// `make verify-ci` load; passed 5/5 in isolation).
	waitForUI(t, app, "install in flight", func() bool {
		_, installs := st.snapshot()
		return installs == 1 && imSignalStatusText(sh) == "Installing signal-cli-rest-api via Docker (this may take a minute)..."
	})
	close(installGate)
	waitForUI(t, app, "installed then reachable", func() bool {
		_, installs := st.snapshot()
		return installs == 1 && imSignalStatusText(sh) == "✓ signal-cli-rest-api is reachable"
	})
	if md := uiEval(t, app, func() string { return sh.TranscriptMarkdown() }); !strings.Contains(md, "signal-cli-rest-api installed via Docker · deadbeef") {
		t.Fatalf("transcript = %q, want the install row with the command output", md)
	}
	// A failing install is reported in the transcript and leaves the form usable.
	st.setInstall("docker: command not found", errors.New("exit status 127"), nil)
	st.setCheck(errors.New("still down"), nil)
	imSignalKey(t, app, sh, 'd')
	waitForUI(t, app, "failed install reported", func() bool {
		_, installs := st.snapshot()
		return installs == 2 && imSignalStatusText(sh) == "✕ signal-cli-rest-api is NOT reachable"
	})
	if md := uiEval(t, app, func() string { return sh.TranscriptMarkdown() }); !strings.Contains(md, "signal-cli daemon install failed: ") || !strings.Contains(md, "exit status 127") {
		t.Fatalf("transcript = %q, want the install failure with its output", md)
	}

	// Saving is never blocked by the daemon result: with the daemon "down"
	// the form still saves the adapter.
	uiEval(t, app, func() bool {
		sh.imForm.name.SetValue("sig-main")
		sh.imForm.workspace.SetValue("/tmp/ws")
		setIMFormField(sh.imForm, "account", "+15551234567")
		return true
	})
	clickText(t, sim, app, "Save & connect")
	waitForUI(t, app, "saved", func() bool {
		st.mu.Lock()
		defer st.mu.Unlock()
		return len(st.saved) == 1
	})
	st.mu.Lock()
	in := st.saved[0]
	st.mu.Unlock()
	if in.Name != "sig-main" || in.Platform != "signal" || !in.Enabled || in.Extra["base_url"] != "http://127.0.0.1:9999" || in.Extra["account"] != "+15551234567" {
		t.Fatalf("saved = %+v", in)
	}
}

// Without docker on PATH the install is not offered: no install button, the
// unavailable line says docker is missing (and still offers r), and d does
// nothing (#6219-style pin for the S4#10 gate).
func TestIMSignalFormInstallOnlyWithDocker(t *testing.T) {
	sh, sim, app, st := imSignalFormShell(t, "", false)
	st.setCheck(errors.New("dial: refused"), nil)
	imSignalKey(t, app, sh, 'r')
	waitForUI(t, app, "unreachable without docker", func() bool { return imSignalStatusText(sh) == "✕ signal-cli-rest-api is NOT reachable" })
	if uiEval(t, app, func() bool { return sh.imForm.daemon.install != nil }) {
		t.Fatal("the install button must not exist without docker on PATH")
	}
	if got := uiEval(t, app, func() string { return sh.imForm.daemon.detail.Value }); !strings.Contains(got, "docker was not found on PATH") || strings.Contains(got, "Press d to install") {
		t.Fatalf("detail = %q, want the docker-missing hint, not the install hint", got)
	}
	if _, installs := st.snapshot(); installs != 0 {
		t.Fatalf("installs = %d, want none offered", installs)
	}
	imSignalKey(t, app, sh, 'd')
	// Bounded "never enters Installing" wait instead of one synchronous read:
	// the Installing line is set on the UI thread but the install itself is
	// recorded by a goroutine, so an install that slipped past the docker
	// gate could land just after a single snapshot. Poll both for well past
	// the 10 ms daemon settle (JollyFinch's item from #6230).
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		installing := uiEval(t, app, func() bool {
			return imSignalStatusText(sh) == "Installing signal-cli-rest-api via Docker (this may take a minute)..."
		})
		if _, installs := st.snapshot(); installing || installs != 0 {
			t.Fatalf("`d` must not install when docker is not on PATH (installing=%v, installs=%d)", installing, installs)
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Re-check is still there as a button.
	clickText(t, sim, app, "Re-check (r)")
	waitForUI(t, app, "re-check without docker", func() bool { checks, _ := st.snapshot(); return len(checks) == 3 })
}

// zh strings: the legacy zh wording for the daemon lines, the buttons and
// the docker-missing hint; "Checking..." is caught by a gated probe.
func TestIMSignalFormZhStrings(t *testing.T) {
	sh, _, app, st := imSignalFormShell(t, "zh", false)
	// The simulation screen pads CJK cells with spaces, so the zh wording is
	// read from the widgets rather than the screen.
	if got := uiEval(t, app, func() []string {
		d := sh.imForm.daemon
		return []string{d.label.Value, d.recheck.Label, d.status.Value, d.detail.Value}
	}); got[0] != "signal-cli 守护进程" || got[1] != "重新检查 (r)" || got[2] != "✓ signal-cli-rest-api 可达" || got[3] != "按 r 重新检查" {
		t.Fatalf("zh widgets = %q", got)
	}
	gate := make(chan struct{})
	st.setCheck(nil, gate)
	imSignalKey(t, app, sh, 'r')
	waitForUI(t, app, "checking in zh", func() bool { return imSignalStatusText(sh) == "检查中..." })
	close(gate)
	waitForUI(t, app, "reachable in zh again", func() bool { return imSignalStatusText(sh) == "✓ signal-cli-rest-api 可达" })
	st.setCheck(errors.New("down"), nil)
	imSignalKey(t, app, sh, 'r')
	waitForUI(t, app, "unreachable in zh", func() bool { return imSignalStatusText(sh) == "✕ signal-cli-rest-api 不可达" })
	if got := uiEval(t, app, func() string { return sh.imForm.daemon.detail.Value }); !strings.HasPrefix(got, "未在 PATH 中找到 docker — 请自行安装 signal-cli-rest-api，按 r 重新检查") {
		t.Fatalf("zh docker-missing hint = %q", got)
	}
}

// The real path: the form probes the real im.CheckSignalDaemonContext against
// a fake signal-cli-rest-api, shows reachable, and saving starts the real
// Signal adapter against that fake (health check, then the receive stream) -
// the OnIMSave here is shaped like the host's (config + im.StartNamedAdapter).
func TestIMSignalFormSaveStartsAdapterAgainstFakeDaemon(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		switch r.URL.Path {
		case "/v1/about", "/v1/health":
			_, _ = w.Write([]byte(`{"versions":[]}`))
		case "/v1/receive/+15551234567":
			// The adapter's long poll: hold it until the test ends.
			select {
			case <-done:
			case <-r.Context().Done():
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	defer srv.Close()
	defer close(done)
	store, err := im.NewJSONFileBindingStore(t.TempDir() + "/bindings.json")
	if err != nil {
		t.Fatal(err)
	}
	mgr := im.NewManager()
	if err := mgr.SetBindingStore(store); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{FilePath: t.TempDir() + "/ggcode.yaml", IM: config.IMConfig{Enabled: true, Adapters: map[string]config.IMAdapterConfig{}}}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	sim := newSim(t, 110, 34)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App: app, SessionName: "im-signal-real", Backend: &fakeBackend{},
		IMConfigProvider: func() []IMAdapterConfigInfo { return nil },
		OnIMSave: func(original string, in IMAdapterConfigInfo) (IMSaveResult, error) {
			cfg.IM.Adapters[in.Name] = config.IMAdapterConfig{Enabled: in.Enabled, Platform: in.Platform, Extra: map[string]interface{}{"base_url": in.Extra["base_url"], "account": in.Extra["account"]}}
			return IMSaveResult{}, im.StartNamedAdapter(ctx, cfg.IMSnapshot(), in.Name, mgr)
		},
		OnIMSignalDaemonCheck: func(baseURL string) error {
			probeCtx, probeCancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer probeCancel()
			return im.CheckSignalDaemonContext(probeCtx, baseURL)
		},
		OnIMSignalDockerAvailable: func() bool { return false },
	})
	stop := startRun(t, app)
	t.Cleanup(stop)
	waitText(t, app, sim, "im-signal-real")
	// The form itself is opened directly here: the flow under test is probe
	// -> save -> adapter, the keyboard path is the other tests' business.
	spec, _ := imPlatformByID("signal")
	uiEval(t, app, func() bool { sh.openIMFormFor(spec, "", false, ""); return true })
	waitForUI(t, app, "signal form open", func() bool { return sh.imForm != nil && sh.imForm.daemon != nil })
	// The first probe ran against the blank base_url (the adapter's default,
	// whatever answers there); wait for it to settle, then r against the fake.
	waitForUI(t, app, "default probe answered", func() bool { return imSignalStatusText(sh) != "Checking..." })
	uiEval(t, app, func() bool {
		sh.imForm.name.SetValue("sig-main")
		sh.imForm.workspace.SetValue("/tmp/ws")
		setIMFormField(sh.imForm, "base_url", srv.URL)
		setIMFormField(sh.imForm, "account", "+15551234567")
		return true
	})
	imSignalKey(t, app, sh, 'r')
	waitForUI(t, app, "probe against the fake daemon", func() bool { return imSignalStatusText(sh) == "✓ signal-cli-rest-api is reachable" })
	mu.Lock()
	sawAbout := strings.Join(paths, ",")
	mu.Unlock()
	if !strings.Contains(sawAbout, "/v1/about") {
		t.Fatalf("fake daemon saw %q, want the /v1/about probe", sawAbout)
	}
	// Save: the daemon result never blocks it; the adapter starts and
	// connects to the fake.
	uiEval(t, app, func() bool { sh.saveIMForm(sh.imForm); return true })
	waitForUI(t, app, "adapter connected to the fake daemon", func() bool {
		for _, a := range mgr.Snapshot().Adapters {
			if a.Name == "sig-main" && a.Status == "connected" {
				return true
			}
		}
		return false
	})
	// "connected" is published right after the health check; the receive
	// long poll follows at once, so wait for it rather than race it.
	deadline := time.Now().Add(3 * time.Second)
	var saw string
	for time.Now().Before(deadline) {
		mu.Lock()
		saw = strings.Join(paths, ",")
		mu.Unlock()
		if strings.Contains(saw, "/v1/receive/+15551234567") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	for _, p := range []string{"/v1/about", "/v1/health", "/v1/receive/+15551234567"} {
		if !strings.Contains(saw, p) {
			t.Fatalf("fake daemon saw %q, want the adapter's %s request too", saw, p)
		}
	}
	if got := cfg.IM.Adapters["sig-main"]; !got.Enabled || got.Platform != "signal" || got.Extra["base_url"] != srv.URL {
		t.Fatalf("saved adapter = %+v", got)
	}
}
