package tui2

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

// D4 (S4#54): transcript system rows - and the toast-only notices projected
// beside them - reach the mobile share through SetSystemRowSink, with share
// credentials redacted. These tests drive a real shell on the sim screen.

// projectionDenylist matches every credential key a share URL can carry; no
// projected line may match it.
var projectionDenylist = regexp.MustCompile(`auth_ticket=|renew_token=|kx_pub=|#token=`)

type projectionRecorder struct {
	mu    sync.Mutex
	lines []string
}

func (r *projectionRecorder) sink(text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lines = append(r.lines, text)
}

func (r *projectionRecorder) list() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.lines...)
}

// newProjectionShell starts a real shell with the system row sink installed.
func newProjectionShell(t *testing.T, rec *projectionRecorder) (*Shell, *opentui.App, tcell.SimulationScreen, func()) {
	t.Helper()
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "projection", Backend: &fakeBackend{}})
	sh.SetSystemRowSink(rec.sink)
	stop := startRun(t, app)
	return sh, app, sim, stop
}

func TestShellSystemRowsReachProjectionSink(t *testing.T) {
	rec := &projectionRecorder{}
	sh, app, _, stop := newProjectionShell(t, rec)
	defer stop()

	sh.ui(func() {
		sh.appendEntry(&Entry{Kind: EntryUser, Text: "user text"}, true)
		sh.appendEntry(&Entry{Kind: EntrySystem, Text: "cron fired at 10:00"}, true)
		sh.appendEntry(&Entry{Kind: EntryAssistant, Text: "assistant text"}, true)
		sh.appendEntry(&Entry{Kind: EntryError, Text: "boom"}, true)
		sh.appendEntry(&Entry{Kind: EntryTool, Tool: ToolState{Name: "read_file"}}, true)
	})
	waitForUI(t, app, "rows appended", func() bool { return len(sh.entries) == 5 })
	// Only the system row is projected, verbatim.
	if got := rec.list(); !slices.Equal(got, []string{"cron fired at 10:00"}) {
		t.Fatalf("projected lines = %q, want only the system row", got)
	}

	// A transient notice is rewritten in place and is never a durable row: it
	// must not be projected, neither the first time nor when rewritten.
	sh.ui(func() { sh.appendSystemNotice("thinking…") })
	sh.ui(func() { sh.appendSystemNotice("still thinking…") })
	waitForUI(t, app, "notice appended", func() bool { return len(sh.entries) == 6 })
	if got := rec.list(); !slices.Equal(got, []string{"cron fired at 10:00"}) {
		t.Fatalf("transient notice leaked to the projection: %q", got)
	}
}

func TestShellProjectionRedactsShareCredentials(t *testing.T) {
	rec := &projectionRecorder{}
	sh, app, _, stop := newProjectionShell(t, rec)
	defer stop()

	rows := []string{
		"Share URL: http://127.0.0.1:8090/?auth_ticket=SECRET-TICKET&kx_pub=PUBKEY1",
		"WebUI: http://127.0.0.1:8090#token=WEBUITOKEN",
		"Share URL: https://relay.example/x?renew_token=RENEWSECRET",
		"plain system row",
	}
	sh.ui(func() {
		for _, r := range rows {
			sh.appendEntry(&Entry{Kind: EntrySystem, Text: r}, true)
		}
	})
	waitForUI(t, app, "rows appended", func() bool { return len(sh.entries) == len(rows) })

	got := rec.list()
	if len(got) != len(rows) {
		t.Fatalf("projected %d lines, want %d: %q", len(got), len(rows), got)
	}
	for _, line := range got {
		if projectionDenylist.MatchString(line) {
			t.Fatalf("projected line still carries a credential key: %q", line)
		}
		for _, secret := range []string{"SECRET-TICKET", "PUBKEY1", "WEBUITOKEN", "RENEWSECRET"} {
			if strings.Contains(line, secret) {
				t.Fatalf("projected line still carries %q: %q", secret, line)
			}
		}
	}
	want := []string{
		"Share URL: http://127.0.0.1:8090/?<redacted>",
		"WebUI: http://127.0.0.1:8090<redacted>",
		"Share URL: https://relay.example/x?<redacted>",
		"plain system row",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("projected lines = %q, want %q", got, want)
	}
	// The transcript keeps the real URL: the operator copies it from the screen.
	if !strings.Contains(sh.entries[0].Text, "auth_ticket=SECRET-TICKET") {
		t.Fatalf("transcript row lost the real share URL: %q", sh.entries[0].Text)
	}
}

func TestShellProjectSystemLineWithoutTranscriptRow(t *testing.T) {
	rec := &projectionRecorder{}
	sh, app, sim, stop := newProjectionShell(t, rec)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	before := uiEval(t, app, func() int { return len(sh.entries) })
	sh.ui(func() {
		sh.ProjectSystemLine("Switched model to glm-5")
		sh.ProjectSystemLine("Share URL: http://x/?auth_ticket=TICKET&kx_pub=PUB")
		sh.ProjectSystemLine("   ")
		sh.ProjectSwitchedTo("my-session")
	})
	waitForUI(t, app, "notices projected", func() bool { return len(rec.list()) == 3 })
	after := uiEval(t, app, func() int { return len(sh.entries) })
	if after != before {
		t.Fatalf("projection added transcript rows: %d -> %d", before, after)
	}
	want := []string{"Switched model to glm-5", "Share URL: http://x/?<redacted>", "Switched to my-session"}
	if got := rec.list(); !slices.Equal(got, want) {
		t.Fatalf("projected notices = %q, want %q", got, want)
	}
	for _, line := range rec.list() {
		if projectionDenylist.MatchString(line) || strings.Contains(line, "TICKET") {
			t.Fatalf("projected notice carries a credential: %q", line)
		}
	}
}

func TestShellProjectSwitchedToTranslatedLikeToast(t *testing.T) {
	rec := &projectionRecorder{}
	sh, app, sim, stop := newProjectionShell(t, rec)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	sh.ui(func() { sh.SetLanguage("zh") })
	waitForUI(t, app, "language switched", func() bool { return sh.language == "zh" })
	sh.ui(func() { sh.ProjectSwitchedTo("sess-1") })
	waitForUI(t, app, "notice projected", func() bool { return len(rec.list()) == 1 })
	if got := rec.list()[0]; got != "已切换到 sess-1" {
		t.Fatalf("zh projection = %q, want the toast's translated wording", got)
	}
	if got := fmt.Sprintf(sh.trUI("Switched to %s"), "sess-1"); got != "已切换到 sess-1" {
		t.Fatalf("toast wording = %q, want the projection's wording", got)
	}
}

func TestRedactProjection(t *testing.T) {
	cases := []struct{ in, want string }{
		{"Share URL: http://h/p?auth_ticket=S&kx_pub=P", "Share URL: http://h/p?<redacted>"},
		{"WebUI: http://h#token=T", "WebUI: http://h<redacted>"},
		{"Share URL: https://r/x?renew_token=R copied", "Share URL: https://r/x?<redacted> copied"},
		{"[cron] firing (10:00)", "[cron] firing (10:00)"},
		{"", ""},
	}
	for _, c := range cases {
		if got := RedactProjection(c.in); got != c.want {
			t.Fatalf("RedactProjection(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
