package tui2

import (
	"context"
	"encoding/base64"
	"strings"
	"sync"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/permission"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/go-opentui/opentui"
)

// oscSink captures the records the emitter writes (the UI goroutine writes;
// the test reads).
type oscSink struct {
	mu      sync.Mutex
	records []string
}

func (s *oscSink) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records = append(s.records, string(p))
	return len(p), nil
}

func (s *oscSink) list() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.records...)
}

func (s *oscSink) text() string { return strings.Join(s.list(), "") }

// installOCSSink routes the emitter into a sink for the test (TTY or not).
func installOCSSink(t *testing.T, tty bool) *oscSink {
	t.Helper()
	sink := &oscSink{}
	origOut, origTTY := oscOut, oscIsTTY
	oscOut, oscIsTTY = sink, func() bool { return tty }
	t.Cleanup(func() { oscOut, oscIsTTY = origOut, origTTY })
	return sink
}

func decodeOSCMsg(record string) string {
	i := strings.Index(record, ":msg=")
	if i < 0 {
		return ""
	}
	b, err := base64.StdEncoding.DecodeString(strings.TrimSuffix(record[i+5:], "\x1b\\"))
	if err != nil {
		return "<invalid base64>"
	}
	return string(b)
}

// The record shape of docs/guide/statusline.md: state, kind only on blocked,
// app, optional base64 msg truncated to 120 runes, ST terminator.
func TestOSCRecordShape(t *testing.T) {
	if got := oscRecord(oscStateWorking, "", ""); got != "\x1b]7501;state=working:app=ggcode\x1b\\" {
		t.Fatalf("working record = %q", got)
	}
	// kind is blocked-only; msg is optional on every state.
	if got := oscRecord(oscStateWorking, oscKindQuestion, ""); got != "\x1b]7501;state=working:app=ggcode\x1b\\" {
		t.Fatalf("kind must only appear on blocked records: %q", got)
	}
	if got := oscRecord(oscStateWorking, "", "hint"); strings.Contains(got, "kind=") || decodeOSCMsg(got) != "hint" {
		t.Fatalf("msg must be carried on a working record without a kind: %q", got)
	}
	got := oscRecord(oscStateBlocked, oscKindPermission, "Approval needed: bash")
	wantMsg := base64.StdEncoding.EncodeToString([]byte("Approval needed: bash"))
	if got != "\x1b]7501;state=blocked:kind=permission:app=ggcode:msg="+wantMsg+"\x1b\\" {
		t.Fatalf("blocked record = %q", got)
	}
	long := strings.Repeat("错", 200)
	truncated := oscRecord(oscStateDone, "", long)
	msg := decodeOSCMsg(truncated)
	if n := len([]rune(msg)); n != 120 {
		t.Fatalf("msg truncated to %d runes, want 120", n)
	}
	if got := oscRecord(oscStateIdle, "", "   "); strings.Contains(got, "msg=") {
		t.Fatalf("a blank msg must be omitted: %q", got)
	}
}

// Every transition of the protocol's table emits its record from the shell's
// real state changes: startup idle, run submitted working, approval blocked
// permission (the dialog that also carries the diff preview), the answer
// back to working, the questionnaire blocked question and its answer back to
// working, a finished run done, a failed run error and a cancelled run idle.
func TestOSCTransitionsThroughTheShell(t *testing.T) {
	sink := installOCSSink(t, true)
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	release := make(chan struct{}, 4)
	backend := &fakeBackend{info: SessionInfo{WorkingDir: t.TempDir(), SessionID: "osc", Model: "m1"}}
	backend.runFn = func(_ context.Context, _ string, _ TurnRequest) error {
		<-release
		return nil
	}
	sh := New(Options{
		App: app, SessionName: "osc", Backend: backend,
		StatusLine: config.StatusLineConfig{OSC7501: true},
	})
	// Startup is the idle boundary.
	if got := sink.text(); got != "\x1b]7501;state=idle:app=ggcode\x1b\\" {
		t.Fatalf("startup record = %q, want idle", got)
	}
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	typeAndEnter(sim, "hello")
	waitForUI(t, app, "run submitted", func() bool { return sh.Running() })
	if got := sink.list(); len(got) != 2 || got[1] != "\x1b]7501;state=working:app=ggcode\x1b\\" {
		t.Fatalf("records after submit = %q, want working", got)
	}

	// Approval dialog shown (edit tools use the same dialog for the diff).
	uiEval(t, app, func() bool {
		sh.openApprovalDialog("apr-osc", "bash", "ls", make(chan permission.Decision, 1))
		return true
	})
	waitForUI(t, app, "approval open", func() bool { return sh.approval != nil })
	got := sink.list()
	last := got[len(got)-1]
	if !strings.HasPrefix(last, "\x1b]7501;state=blocked:kind=permission:app=ggcode:msg=") {
		t.Fatalf("approval record = %q, want blocked permission with a msg", last)
	}
	if msg := decodeOSCMsg(last); msg != "Approval needed: bash" {
		t.Fatalf("approval msg = %q", msg)
	}
	uiEval(t, app, func() bool { sh.resolveApproval("apr-osc", permission.Allow, approvalOnce); return true })
	waitForUI(t, app, "approval resolved", func() bool { return sh.approval == nil })
	if last := sink.list()[len(sink.list())-1]; last != "\x1b]7501;state=working:app=ggcode\x1b\\" {
		t.Fatalf("record after the approval answer = %q, want working", last)
	}

	// Questionnaire shown and answered.
	uiEval(t, app, func() bool {
		sh.openAskUserDialog("ask-osc", toolpkg.AskUserRequest{Title: "Pick one", Questions: []toolpkg.AskUserQuestion{{
			ID: "q1", Title: "Pick one", Kind: "single", Choices: []toolpkg.AskUserChoice{{ID: "a", Label: "A"}},
		}}}, make(chan toolpkg.AskUserResponse, 1))
		return true
	})
	waitForUI(t, app, "question open", func() bool { return sh.askUser != nil })
	last = sink.list()[len(sink.list())-1]
	if !strings.HasPrefix(last, "\x1b]7501;state=blocked:kind=question:app=ggcode:msg=") {
		t.Fatalf("question record = %q, want blocked question with a msg", last)
	}
	if msg := decodeOSCMsg(last); msg != "Question: Pick one" {
		t.Fatalf("question msg = %q", msg)
	}
	uiEval(t, app, func() bool { sh.resolveAskUser(sh.askUser, toolpkg.AskUserStatusSubmitted); return true })
	if last := sink.list()[len(sink.list())-1]; last != "\x1b]7501;state=working:app=ggcode\x1b\\" {
		t.Fatalf("record after the question answer = %q, want working", last)
	}

	// Turn finished ok -> done.
	release <- struct{}{}
	waitForUI(t, app, "run finished", func() bool { return !sh.Running() })
	if last := sink.list()[len(sink.list())-1]; last != "\x1b]7501;state=done:app=ggcode:msg="+base64.StdEncoding.EncodeToString([]byte("Run finished"))+"\x1b\\" {
		t.Fatalf("record after a finished run = %q, want done", last)
	}
	records := len(sink.list())

	// A failed run -> error; a cancelled run -> idle. Driven through the
	// shell's own finish path (startTurnAs + finishTurn) with the UI running.
	uiEval(t, app, func() bool {
		sh.startTurnAs("fail please", nil, "")
		sh.finishTurn(int(sh.nextTurn), context.DeadlineExceeded)
		return true
	})
	got = sink.list()
	if len(got) != records+2 || got[records] != "\x1b]7501;state=working:app=ggcode\x1b\\" ||
		!strings.HasPrefix(got[records+1], "\x1b]7501;state=error:app=ggcode:msg=") {
		t.Fatalf("records for a failed run = %q, want working then error", got[records:])
	}
	release <- struct{}{} // the backend goroutine of the driven turn may exit
	records = len(sink.list())
	uiEval(t, app, func() bool {
		sh.startTurnAs("cancel please", nil, "")
		sh.cancelRequested = true
		sh.finishTurn(int(sh.nextTurn), context.Canceled)
		return true
	})
	got = sink.list()
	if len(got) != records+2 || got[records+1] != "\x1b]7501;state=idle:app=ggcode\x1b\\" {
		t.Fatalf("records for a cancelled run = %q, want working then idle", got[records:])
	}
	release <- struct{}{}
}

// Piping output to a file (stdout not a TTY) stays clean, and the protocol
// stays off unless statusline.osc_7501 is set.
func TestOSCWritesNothingWithoutTTYOrFlag(t *testing.T) {
	for _, tc := range []struct {
		name string
		tty  bool
		flag bool
	}{
		{name: "no tty", tty: false, flag: true},
		{name: "flag off", tty: true, flag: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sink := installOCSSink(t, tc.tty)
			sim := newSim(t, 80, 24)
			app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
			sh := New(Options{App: app, SessionName: "osc-off", Backend: &fakeBackend{info: SessionInfo{WorkingDir: t.TempDir()}},
				StatusLine: config.StatusLineConfig{OSC7501: tc.flag}})
			sh.osc.idle()
			sh.osc.working()
			sh.osc.blocked(oscKindQuestion, "Question: x")
			sh.osc.done()
			if got := sink.text(); got != "" {
				t.Fatalf("records written with %s: %q", tc.name, got)
			}
			if sh.osc.writes != 0 {
				t.Fatalf("write count = %d, want 0", sh.osc.writes)
			}
		})
	}
}

// A write error is logged, never surfaced.
func TestOSCWriteErrorIsBestEffort(t *testing.T) {
	origOut, origTTY := oscOut, oscIsTTY
	t.Cleanup(func() { oscOut, oscIsTTY = origOut, origTTY })
	oscOut, oscIsTTY = failingWriter{}, func() bool { return true }
	o := newOSCStatus(true)
	o.done() // must not panic
	if o.writes != 1 {
		t.Fatalf("writes = %d, want 1 (attempted)", o.writes)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, context.DeadlineExceeded }

// The emitter is nil-safe for a zero-value shell (tests build Shell{} by hand).
func TestOSCNilSafeOnZeroShell(t *testing.T) {
	var sh Shell
	sh.osc.working()
	sh.osc.outcome(true, false)
	if sh.osc != nil {
		t.Fatal("a zero shell must keep a nil emitter")
	}
}
