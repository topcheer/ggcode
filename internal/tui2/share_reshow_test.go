package tui2

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

// S4#40: a second /share while the share is live re-shows the same invite.
// TunnelHost.StartShare is idempotent for a live session (it no longer
// replaces the relay session and drops a paired phone), so the shell only has
// to re-render whatever OnShareStart returns: the QR dialog comes back with the
// same URL, no "Share failed" flicker, and /share stop calls OnShareStop once.
func TestShareTwiceReshowsSameInviteAndStopStopsOnce(t *testing.T) {
	sim := newSim(t, 100, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	invite := ShareInvite{URL: "https://share.example/#token=same", QRCode: "QR-LINE-1\nQR-LINE-2"}
	var mu sync.Mutex
	starts, stops := 0, 0
	sh := New(Options{
		App: app, SessionName: "share-reshow", Backend: &fakeBackend{},
		OnShareStart: func() (ShareInvite, error) {
			mu.Lock()
			starts++
			mu.Unlock()
			return invite, nil
		},
		OnShareStop: func() error {
			mu.Lock()
			stops++
			mu.Unlock()
			return nil
		},
		OnShareStatus: func() string {
			mu.Lock()
			defer mu.Unlock()
			if starts > 0 && stops == 0 {
				return invite.URL
			}
			return ""
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "/share")
	waitForUI(t, app, "first share invite", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return starts == 1 && sh.qrDlg != nil && sh.lastShareInvite.URL == invite.URL
	})
	waitText(t, app, sim, invite.URL)
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "first QR closed", func() bool { return sh.qrDlg == nil })

	// Second /share with the share still live: the same invite comes back.
	typeAndEnter(sim, "/share")
	waitForUI(t, app, "second /share re-shows the same invite", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return starts == 2 && sh.qrDlg != nil && sh.lastShareInvite.URL == invite.URL
	})
	screen := waitText(t, app, sim, "QR-LINE-1")
	if !strings.Contains(screen, invite.URL) {
		t.Fatalf("second QR dialog does not show the invite URL; screen:\n%s", screen)
	}
	if strings.Contains(screen, "Share failed") {
		t.Fatalf("second /share flickered into an error state; screen:\n%s", screen)
	}
	mu.Lock()
	got, gotStarts := sh.lastShareInvite, starts
	mu.Unlock()
	if got.URL != invite.URL || got.QRCode != invite.QRCode {
		t.Fatalf("second invite differs from the first:\n got=%+v\nwant=%+v", got, invite)
	}
	if gotStarts != 2 {
		t.Fatalf("OnShareStart called %d times, want 2", gotStarts)
	}
	joined := strings.Join(entriesText(sh), "\n")
	if strings.Contains(joined, "Share failed") {
		t.Fatalf("no share failure expected while the share is live; entries:\n%s", joined)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "second QR closed", func() bool { return sh.qrDlg == nil })

	// The explicit stop path is unchanged: exactly one OnShareStop.
	typeAndEnter(sim, "/share stop")
	waitForUI(t, app, "share stopped", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return stops == 1 && strings.Contains(strings.Join(entriesText(sh), "\n"), "Share tunnel stopped")
	})
	mu.Lock()
	gotStarts, gotStops := starts, stops
	mu.Unlock()
	if gotStarts != 2 || gotStops != 1 {
		t.Fatalf("OnShareStart=%d OnShareStop=%d, want 2/1", gotStarts, gotStops)
	}
	if sh.ShareActive() {
		t.Fatal("ShareActive() must be false after /share stop")
	}
}

// S4#40: the refresh message and the share flow's other fixed strings have zh
// translations (entries are translated at the call site, status lines through
// SetStatus -> trUI). Pinned on the entry texts, which are not rendered.
func TestShareRefreshStringsLocalizedZh(t *testing.T) {
	sim := newSim(t, 100, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	invite := ShareInvite{URL: "https://share.example/#token=same", QRCode: "QR-LINE-1"}
	var starts, stops atomic.Int32
	sh := New(Options{
		App: app, SessionName: "share-reshow-zh", Backend: &fakeBackend{}, Language: "zh",
		OnShareStart: func() (ShareInvite, error) { starts.Add(1); return invite, nil },
		OnShareStop:  func() error { stops.Add(1); return nil },
		OnShareStatus: func() string {
			if starts.Load() > 0 && stops.Load() == 0 {
				return invite.URL
			}
			return ""
		},
	})
	startRun(t, app)
	waitForUI(t, app, "zh shell ready", func() bool { return sh.composer != nil && sh.composer.Placeholder != "" })
	typeAndEnter(sim, "/share")
	waitForUI(t, app, "first share invite", func() bool { return starts.Load() == 1 && sh.qrDlg != nil })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "first QR closed", func() bool { return sh.qrDlg == nil })
	typeAndEnter(sim, "/share")
	waitForUI(t, app, "second share invite", func() bool { return starts.Load() == 2 && sh.qrDlg != nil })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "second QR closed", func() bool { return sh.qrDlg == nil })
	typeAndEnter(sim, "/share stop")
	waitForUI(t, app, "share stopped", func() bool { return stops.Load() == 1 })
	joined := strings.Join(entriesText(sh), "\n")
	for _, want := range []string{"正在启动共享隧道…", "正在刷新共享邀请…", "共享隧道已停止。"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("zh share entry %q missing; entries:\n%s", want, joined)
		}
	}
	for _, english := range []string{"Starting share tunnel", "Refreshing share invite", "Share tunnel stopped"} {
		if strings.Contains(joined, english) {
			t.Fatalf("untranslated %q in the zh share flow; entries:\n%s", english, joined)
		}
	}
}

// S4#21 review: the share panel's own notes go through trUI too (lifecycle.go
// and connection_panel.go used to set them as fixed English, so a zh user saw
// "Share active." on a zh panel).
//
// Per direction, exactly one of the two setters that write the same note is
// pinned by the visible outcome (each single-setter mutation was run): the
// panel's start callback runs BEFORE the /share flow's setNote (lifecycle.go),
// so for "Share active." the LIFECYCLE setter wins and the panel setter alone
// is masked; for "Share stopped." the lifecycle note is written inside
// stopShare() before the panel action writes its own, so the PANEL setter wins
// and the lifecycle setter alone is masked. The lifecycle-only setter for
// "Sharing is not available." is pinned by TestShareStopUnavailableNoteLocalizedZh.
// The translation entries themselves are checked through trUI at the end.
func TestSharePanelNotesLocalizedZh(t *testing.T) {
	sim := newSim(t, 100, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var sh *Shell
	var starts, stops atomic.Int32
	sh = New(Options{
		App: app, SessionName: "share-panel-zh", Backend: &fakeBackend{}, Language: "zh",
		OnShareStart: func() (ShareInvite, error) {
			starts.Add(1)
			return ShareInvite{URL: "https://share.example/#token=zh"}, nil
		},
		OnShareStop: func() error { stops.Add(1); return nil },
		// ShareActive() itself calls OnShareStatus, so the state is tracked
		// through the start/stop counters instead of asking the shell.
		OnShareStatus: func() string {
			if starts.Load() > 0 && stops.Load() == 0 {
				return "https://share.example/#token=zh"
			}
			return ""
		},
	})
	startRun(t, app)
	waitForUI(t, app, "zh shell ready", func() bool { return sh.composer != nil && sh.composer.Placeholder != "" })
	uiEval(t, app, func() bool { sh.OpenSharePanel(); return true })
	waitForUI(t, app, "share panel", func() bool { return sh.sharePanel != nil })
	// CJK glyphs come back spaced out of the simulated screen, so the note is
	// read from the panel state (on the UI goroutine, like every waitForUI
	// predicate) rather than the rendered text.
	note := func() string {
		if sh.sharePanel == nil {
			return ""
		}
		return sh.sharePanel.note
	}
	expectNote := func(label, want string) {
		t.Helper()
		var got string
		waitForUI(t, app, label, func() bool { got = note(); return got == want })
		if got != want {
			t.Fatalf("%s: panel note = %q, want %q", label, got, want)
		}
	}
	// The 'q' action with no share yet speaks zh on the panel (checked before
	// the first start: lastShareInvite stays set after a stop).
	uiEval(t, app, func() bool {
		sh.sharePanel.actions['q'].run(sh.sharePanel)
		return true
	})
	waitForUI(t, app, "zh qr-first note", func() bool { return sh.sharePanel.note == "请先启动共享。" })
	uiEval(t, app, func() bool {
		sh.sharePanel.actions['s'].run(sh.sharePanel)
		return true
	})
	expectNote("zh share active note", "共享已开启。")
	uiEval(t, app, func() bool {
		sh.sharePanel.actions['s'].run(sh.sharePanel)
		return true
	})
	expectNote("zh already-active note", "共享已处于开启状态。")
	uiEval(t, app, func() bool {
		sh.sharePanel.actions['x'].run(sh.sharePanel)
		return true
	})
	expectNote("zh share stopped note", "共享已停止。")
	// The /share flow's own panel notes (lifecycle.go) and the panel's remaining
	// strings have entries as well.
	for key, want := range map[string]string{
		"Share active.": "共享已开启。", "Share stopped.": "共享已停止。", "Sharing is not available.": "共享不可用。",
		"Starting share tunnel…": "正在启动共享隧道…", "Start the share first.": "请先启动共享。", "Stop failed: %s": "停止失败：%s",
	} {
		if got := sh.trUI(key); got != want {
			t.Fatalf("trUI(%q) = %q, want %q", key, got, want)
		}
	}
}

// The /share stop path with no OnShareStop callback sets the panel note from
// lifecycle.go (the only setter of "Sharing is not available."); the panel's
// stop action then overwrites it with its translated "Stop failed: ..." prefix.
func TestShareStopUnavailableNoteLocalizedZh(t *testing.T) {
	sim := newSim(t, 100, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	// OnShareStart only opens the panel; it is never called here (no 's').
	sh := New(Options{
		App: app, SessionName: "share-stop-unavailable-zh", Backend: &fakeBackend{}, Language: "zh",
		OnShareStart: func() (ShareInvite, error) { return ShareInvite{URL: "https://share.example/#token=none"}, nil },
	})
	startRun(t, app)
	waitForUI(t, app, "zh shell ready", func() bool { return sh.composer != nil && sh.composer.Placeholder != "" })
	uiEval(t, app, func() bool { sh.OpenSharePanel(); return true })
	waitForUI(t, app, "share panel", func() bool { return sh.sharePanel != nil })
	uiEval(t, app, func() bool { _ = sh.stopShare(); return true })
	waitForUI(t, app, "zh unavailable note from the /share stop path", func() bool { return sh.sharePanel.note == "共享不可用。" })
	uiEval(t, app, func() bool {
		sh.sharePanel.actions['x'].run(sh.sharePanel)
		return true
	})
	waitForUI(t, app, "zh stop-failed prefix from the panel action", func() bool {
		return strings.HasPrefix(sh.sharePanel.note, "停止失败：")
	})
}
