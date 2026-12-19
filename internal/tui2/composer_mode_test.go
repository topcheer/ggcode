package tui2

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/opentui"
)

type fakeLanChatSink struct {
	mu           sync.Mutex
	available    bool
	participants []LANChatParticipant
	broadcasts   []string
	directs      []string
}

func (f *fakeLanChatSink) Available() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.available
}

func (f *fakeLanChatSink) Participants() []LANChatParticipant {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]LANChatParticipant(nil), f.participants...)
}

func (f *fakeLanChatSink) SendBroadcast(text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.broadcasts = append(f.broadcasts, text)
	return nil
}

func (f *fakeLanChatSink) SendDirect(nodeID, role, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.directs = append(f.directs, nodeID+"|"+role+"|"+text)
	return nil
}

func newModeTestShell(t *testing.T, sink LANChatSink) (*Shell, *opentui.App, tcell.SimulationScreen, func()) {
	t.Helper()
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{WorkingDir: t.TempDir(), SessionID: "mode-test"}}
	sh := New(Options{
		App:             app,
		SessionName:     "modes",
		Backend:         backend,
		ActiveSessionID: "mode-test",
		LANChat:         sink,
	})
	stop := startRun(t, app)
	return sh, app, sim, stop
}

func TestComposerShellModeEntryPromptAndExit(t *testing.T) {
	sh, app, sim, stop := newModeTestShell(t, nil)
	defer stop()

	sim.InjectKey(tcell.KeyRune, '$', 0)
	waitForUI(t, app, "shell mode", func() bool { return sh.composerMode == composerShell })
	if got := sh.composerPrompt.Value; got != "$ " {
		t.Fatalf("shell prompt = %q, want %q", got, "$ ")
	}
	if !strings.Contains(strings.ToLower(sh.composer.Placeholder), "shell") {
		t.Fatalf("shell placeholder = %q", sh.composer.Placeholder)
	}
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "normal mode", func() bool { return sh.composerMode == composerNormal })
	if got := sh.composerPrompt.Value; got != "❯" {
		t.Fatalf("normal prompt = %q", got)
	}
}

func TestComposerShellModeRunsCommand(t *testing.T) {
	sh, app, sim, stop := newModeTestShell(t, nil)
	defer stop()

	sim.InjectKey(tcell.KeyRune, '$', 0)
	waitForUI(t, app, "shell mode", func() bool { return sh.composerMode == composerShell })
	typeAndEnter(sim, "printf shell-ok")
	waitForUI(t, app, "shell command finished", func() bool {
		return sh.shellRun == nil && len(sh.entries) > 0 && sh.entries[len(sh.entries)-1].ShellStatus == "success"
	})
	text := uiText(t, app, sim)
	if !strings.Contains(text, "$ printf shell-ok") {
		t.Fatalf("shell command header missing:\n%s", text)
	}
}

func TestComposerShellModeBangAlias(t *testing.T) {
	sh, app, sim, stop := newModeTestShell(t, nil)
	defer stop()

	sim.InjectKey(tcell.KeyRune, '!', 0)
	waitForUI(t, app, "shell mode via bang", func() bool { return sh.composerMode == composerShell })
	if got := sh.composerPrompt.Value; got != "$ " {
		t.Fatalf("bang prompt = %q", got)
	}
}

func TestComposerShellModeRejectsSecondCommandAndCancels(t *testing.T) {
	sh, app, sim, stop := newModeTestShell(t, nil)
	defer stop()

	sim.InjectKey(tcell.KeyRune, '$', 0)
	waitForUI(t, app, "shell mode", func() bool { return sh.composerMode == composerShell })
	typeAndEnter(sim, "sleep 2")
	waitForUI(t, app, "first command running", func() bool { return sh.shellRun != nil && sh.shellRun.running })
	typeAndEnter(sim, "printf second")
	waitText(t, app, sim, "already running")
	// The rejected command may leave a draft; Esc clears it first, and the
	// second Esc cancels the running shell command.
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "command cancelled", func() bool {
		if sh.shellRun != nil {
			return false
		}
		for _, e := range sh.entries {
			if e.Kind == EntryShell && e.ShellCommand == "sleep 2" && e.ShellStatus == "cancelled" {
				return true
			}
		}
		return false
	})
}

func TestComposerShellModeCtrlCCancels(t *testing.T) {
	sh, app, sim, stop := newModeTestShell(t, nil)
	defer stop()

	sim.InjectKey(tcell.KeyRune, '$', 0)
	waitForUI(t, app, "shell mode", func() bool { return sh.composerMode == composerShell })
	typeAndEnter(sim, "sleep 2")
	waitForUI(t, app, "command running", func() bool { return sh.shellRun != nil && sh.shellRun.running })
	sim.InjectKey(tcell.KeyCtrlC, 0, 0)
	waitForUI(t, app, "command cancelled", func() bool {
		if sh.shellRun != nil {
			return false
		}
		for _, e := range sh.entries {
			if e.Kind == EntryShell && e.ShellCommand == "sleep 2" && e.ShellStatus == "cancelled" {
				return true
			}
		}
		return false
	})
}

func TestComposerShellModeFailure(t *testing.T) {
	sh, app, sim, stop := newModeTestShell(t, nil)
	defer stop()

	sim.InjectKey(tcell.KeyRune, '$', 0)
	waitForUI(t, app, "shell mode", func() bool { return sh.composerMode == composerShell })
	typeAndEnter(sim, "definitely-missing-command-xyz")
	waitForUI(t, app, "command failed", func() bool {
		return sh.shellRun == nil && len(sh.entries) > 0 && sh.entries[len(sh.entries)-1].ShellStatus == "failed"
	})
}

func TestComposerChatModeBroadcastAndDirect(t *testing.T) {
	sink := &fakeLanChatSink{available: true, participants: []LANChatParticipant{
		{NodeID: "node-a", HumanNick: "alice", AgentNick: "alice_agent", Role: "developer", Online: true},
	}}
	sh, app, sim, stop := newModeTestShell(t, sink)
	defer stop()

	sim.InjectKey(tcell.KeyRune, '#', 0)
	waitForUI(t, app, "chat mode", func() bool { return sh.composerMode == composerChat })
	typeAndEnter(sim, "hello everyone")
	waitText(t, app, sim, "hello everyone")

	sim.InjectKey(tcell.KeyRune, '@', 0)
	waitForUI(t, app, "mention picker", func() bool { return sh.lanChatMentionPanel != nil })
	sim.InjectKeyBytes([]byte("alice"))
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "mention picker closed", func() bool { return sh.lanChatMentionPanel == nil })
	waitForUI(t, app, "mention inserted", func() bool {
		return strings.Contains(sh.composer.Value(), "@alice")
	})

	sim.InjectKeyBytes([]byte("hi"))
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "direct sent", func() bool {
		sink.mu.Lock()
		defer sink.mu.Unlock()
		return len(sink.directs) == 1
	})
	sink.mu.Lock()
	got := append([]string(nil), sink.directs...)
	sink.mu.Unlock()
	if len(got) != 1 || got[0] != "node-a|human|hi" {
		t.Fatalf("direct messages = %#v", got)
	}

	sh.ui(func() { sh.submitChatMessage("@alice_agent run the tests") })
	waitForUI(t, app, "agent direct sent", func() bool {
		sink.mu.Lock()
		defer sink.mu.Unlock()
		return len(sink.directs) == 2
	})
	sink.mu.Lock()
	got = append([]string(nil), sink.directs...)
	sink.mu.Unlock()
	if len(got) != 2 || got[1] != "node-a|agent|run the tests" {
		t.Fatalf("agent direct messages = %#v", got)
	}
}

func TestLanChatTargetRole(t *testing.T) {
	p := LANChatParticipant{NodeID: "node-a", HumanNick: "alice", AgentNick: "alice_agent", Role: "developer"}
	for _, tc := range []struct {
		target string
		want   string
	}{
		{target: "alice", want: lanChatRoleHuman},
		{target: "@alice", want: lanChatRoleHuman},
		{target: "alice_agent", want: lanChatRoleAgent},
		{target: "@alice_agent", want: lanChatRoleAgent},
		{target: "node-a", want: lanChatRoleHuman},
	} {
		if got := lanChatTargetRole(p, tc.target); got != tc.want {
			t.Fatalf("lanChatTargetRole(%q) = %q, want %q", tc.target, got, tc.want)
		}
	}
}

func TestSubmitCronShowsSystemRowNotUserInput(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{WorkingDir: t.TempDir(), SessionID: "cron"}}
	got := make(chan string, 1)
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		got <- prompt
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sh := New(Options{App: app, SessionName: "cron", Backend: backend})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	sh.SubmitCron("check the build", false)
	select {
	case prompt := <-got:
		if prompt != WithCronDocSyncReminder("check the build") {
			t.Fatalf("agent prompt = %q", prompt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cron prompt did not start an agent turn")
	}
	waitForUI(t, app, "cron system row", func() bool {
		for _, e := range sh.entries {
			if e.Kind == EntrySystem && strings.Contains(e.Text, "[cron] firing") {
				return true
			}
		}
		return false
	})
	for _, e := range sh.entries {
		if e.Kind == EntryUser {
			t.Fatalf("cron prompt leaked as user input: %q", e.Text)
		}
	}
}

func TestSubmitExternalBypassesChatMode(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &fakeBackend{info: SessionInfo{WorkingDir: t.TempDir(), SessionID: "external"}}
	got := make(chan string, 1)
	backend.runFn = func(ctx context.Context, prompt string, req TurnRequest) error {
		got <- prompt
		req.OnEvent(provider.StreamEvent{Type: provider.StreamEventDone})
		return nil
	}
	sink := &fakeLanChatSink{available: true}
	sh := New(Options{App: app, SessionName: "external", Backend: backend, LANChat: sink})
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")

	sh.ui(func() { sh.enterComposerMode(composerChat) })
	waitForUI(t, app, "chat mode", func() bool { return sh.composerMode == composerChat })

	sh.SubmitExternal("[LAN Chat from peer]: run the tests")
	select {
	case prompt := <-got:
		if prompt != "[LAN Chat from peer]: run the tests" {
			t.Fatalf("agent prompt = %q", prompt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("external prompt did not start an agent turn")
	}

	sink.mu.Lock()
	defer sink.mu.Unlock()
	if len(sink.broadcasts) != 0 || len(sink.directs) != 0 {
		t.Fatalf("external prompt leaked into LAN chat: broadcasts=%#v directs=%#v", sink.broadcasts, sink.directs)
	}
}

func TestComposerChatModeUnavailable(t *testing.T) {
	sh, app, sim, stop := newModeTestShell(t, nil)
	defer stop()

	sim.InjectKey(tcell.KeyRune, '#', 0)
	waitForUI(t, app, "chat mode", func() bool { return sh.composerMode == composerChat })
	typeAndEnter(sim, "hello")
	text := waitText(t, app, sim, "LAN chat is unavailable")
	if !strings.Contains(text, "LAN chat is unavailable") {
		t.Fatalf("missing unavailable notice:\n%s", text)
	}
}

func TestComposerAtOpensFileMentionPicker(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hello.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App:             app,
		SessionName:     "mention",
		Backend:         &fakeBackend{info: SessionInfo{WorkingDir: dir, SessionID: "mention-test"}},
		ActiveSessionID: "mention-test",
	})
	stop := startRun(t, app)
	defer stop()

	sim.InjectKey(tcell.KeyRune, '@', 0)
	waitForUI(t, app, "file mention picker", func() bool { return sh.filesPanel != nil && sh.fileMentionMode })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "picker closed", func() bool { return sh.filesPanel == nil })
	if got := sh.composer.Value(); got != "" {
		t.Fatalf("Esc should not insert a mention, got %q", got)
	}
	if app.Focused() != sh.composer.Node {
		t.Fatal("composer focus not restored after picker cancel")
	}

	sim.InjectKey(tcell.KeyRune, '@', 0)
	waitForUI(t, app, "file mention picker reopen", func() bool { return sh.filesPanel != nil && sh.fileMentionMode })
	sim.InjectKeyBytes([]byte("hello"))
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "mention inserted", func() bool {
		return strings.Contains(sh.composer.Value(), "@hello.txt")
	})
	if !strings.Contains(sh.composer.Value(), "@hello.txt") {
		t.Fatalf("composer value = %q", sh.composer.Value())
	}
}

func TestComposerMentionExpandsBeforeSubmit(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "note.txt"), []byte("file-body"), 0o644); err != nil {
		t.Fatal(err)
	}
	promptCh := make(chan string, 1)
	backend := &fakeBackend{info: SessionInfo{WorkingDir: dir, SessionID: "mention-expand"}}
	backend.runFn = func(_ context.Context, prompt string, _ TurnRequest) error {
		promptCh <- prompt
		return nil
	}
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{
		App:             app,
		SessionName:     "mention-expand",
		Backend:         backend,
		ActiveSessionID: "mention-expand",
	})
	stop := startRun(t, app)
	defer stop()

	sim.InjectKey(tcell.KeyRune, '@', 0)
	waitForUI(t, app, "picker open", func() bool { return sh.filesPanel != nil })
	sim.InjectKeyBytes([]byte("note"))
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "mention inserted", func() bool {
		return strings.Contains(sh.composer.Value(), "@note.txt")
	})
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForUI(t, app, "prompt row", func() bool {
		for _, e := range sh.entries {
			if e.Kind == EntryUser {
				return true
			}
		}
		return false
	})
	entries := uiEval(t, app, func() []*Entry { return append([]*Entry(nil), sh.entries...) })
	for _, e := range entries {
		if e.Kind != EntryUser {
			continue
		}
		if strings.Contains(e.Text, "file-body") || !strings.Contains(e.Text, "@note.txt") {
			t.Fatalf("transcript should keep the mention, got %q", e.Text)
		}
	}
	select {
	case prompt := <-promptCh:
		if !strings.Contains(prompt, "[Referenced files]") || !strings.Contains(prompt, "file-body") {
			t.Fatalf("expanded prompt = %q", prompt)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("backend did not receive expanded prompt")
	}
}
