package tui2

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/topcheer/go-opentui/opentui"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/checkpoint"
	"github.com/topcheer/ggcode/internal/permission"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tool"
)

var finishedStampRe = regexp.MustCompile(`\d{4}-\d{2}-\d{2} \d{2}:\d{2}:\d{2}`)

type turnSummaryBackend struct {
	*fakeBackend
	digest  string
	changes string
}

func (b *turnSummaryBackend) TurnMetricsDigest(lang string) string {
	if b.digest == "" {
		return ""
	}
	return b.digest + "[" + lang + "]"
}

func (b *turnSummaryBackend) RunChangeSummary() string { return b.changes }

func TestFinishTurnAppendsDigestChangeSummaryAndFinishedStamp(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &turnSummaryBackend{
		fakeBackend: &fakeBackend{},
		digest:      "Turn #1 - ttft 10ms",
		changes:     "Files changed in this run (1 file, +1 -0):\n  A  a.go  (new file)",
	}
	sh := New(Options{App: app, SessionName: "summary", Backend: backend})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "hello")
	waitForUI(t, app, "run finished with report", func() bool {
		if sh.running || len(sh.entries) < 3 {
			return false
		}
		last := sh.entries[len(sh.entries)-1]
		return last.Kind == EntrySystem && strings.HasPrefix(last.Text, "Finished at ")
	})
	waitText(t, app, sim, "Turn #1 - ttft 10ms")
	waitText(t, app, sim, "Finished at ")
	got := uiEval(t, app, func() []string {
		out := make([]string, 0, len(sh.entries))
		for _, e := range sh.entries {
			out = append(out, e.Text)
		}
		return out
	})
	wantOrder := []string{
		"hello",
		"Turn #1 - ttft 10ms[en]",
		"Files changed in this run (1 file, +1 -0):\n  A  a.go  (new file)",
	}
	for _, want := range wantOrder {
		found := false
		for _, text := range got {
			if text == want {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("transcript missing %q: %v", want, got)
		}
	}
	last := got[len(got)-1]
	if !strings.HasPrefix(last, "Finished at ") || finishedStampRe.FindString(last) == "" {
		t.Fatalf("last transcript entry = %q, want finished-at stamp", last)
	}
}

// TestTurnSummaryRowsStayOutOfTheRoomConsoleMirror pins the TUI half of the
// owner report 2027-01-02 ("home agent的轮次stats和完成时间打印到了room窗口"):
// the fleet UI mirrors the home shell's system rows into the Room stream
// through SetConsoleMirror, and the turn summary (metrics digest, changed
// files, the finished stamp) went along with it - home's turn stats and
// completion time printed into the Room window. The summary is the panel's
// own record: it still reaches the mobile share (D4, S4#54) but not the
// mirror; every other system row still does.
func TestTurnSummaryRowsStayOutOfTheRoomConsoleMirror(t *testing.T) {
	rec := &projectionRecorder{}
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	backend := &turnSummaryBackend{
		fakeBackend: &fakeBackend{},
		digest:      "Turn #1 - ttft 10ms",
		changes:     "Files changed in this run (1 file, +1 -0):\n  A  a.go  (new file)",
	}
	sh := New(Options{App: app, SessionName: "summary", Backend: backend})
	sh.SetSystemRowSink(rec.sink)
	var mu sync.Mutex
	var mirrored []string
	sh.SetConsoleMirror(func(text string) {
		mu.Lock()
		mirrored = append(mirrored, text)
		mu.Unlock()
	})
	snapshot := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), mirrored...)
	}
	stop := startRun(t, app)
	defer stop()
	waitText(t, app, sim, "Ask a question")
	// A plain system row is the Room's business (a /webui typed in the Room
	// answers on the hidden home panel): it reaches the mirror.
	sh.ui(func() {
		sh.appendEntry(&Entry{Kind: EntrySystem, Text: "WebUI listening on http://127.0.0.1:8090"}, true)
	})
	waitForUI(t, app, "system row appended", func() bool { return len(snapshot()) == 1 })
	typeAndEnter(sim, "hello")
	waitForUI(t, app, "run finished with report", func() bool {
		if sh.running || len(sh.entries) < 4 {
			return false
		}
		last := sh.entries[len(sh.entries)-1]
		return last.Kind == EntrySystem && strings.HasPrefix(last.Text, "Finished at ")
	})
	// The transcript carries the whole summary block ...
	waitText(t, app, sim, "Turn #1 - ttft 10ms")
	waitText(t, app, sim, "Finished at ")
	// ... the mobile share too ...
	projected := rec.list()
	for _, want := range []string{"Turn #1 - ttft 10ms[en]", "Files changed in this run", "Finished at "} {
		found := false
		for _, line := range projected {
			if strings.Contains(line, want) {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("the mobile share must still carry %q, got %q", want, projected)
		}
	}
	// ... but the Room stream (the console mirror) heard only the plain row.
	if got := snapshot(); !slices.Equal(got, []string{"WebUI listening on http://127.0.0.1:8090"}) {
		t.Fatalf("the turn summary leaked into the Room stream: %q", got)
	}
}

func TestRunFinishedStampPerOutcomeAndLanguage(t *testing.T) {
	fixed := time.Date(2026, 11, 24, 9, 8, 7, 0, time.Local)
	cases := []struct {
		name             string
		canceled, failed bool
		lang, want       string
	}{
		{"finished", false, false, "en", "Finished at 2026-11-24 09:08:07"},
		{"canceled", true, false, "en", "Canceled at 2026-11-24 09:08:07"},
		{"failed", false, true, "en", "Failed at 2026-11-24 09:08:07"},
		{"finished-zh", false, false, "zh", "完成于 2026-11-24 09:08:07"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sh := New(Options{App: opentui.New(opentui.Options{}), SessionName: "stamp"})
			sh.language = tc.lang
			sh.appendRunFinishedStamp(fixed, tc.canceled, tc.failed)
			if len(sh.entries) == 0 {
				t.Fatal("stamp entry missing")
			}
			last := sh.entries[len(sh.entries)-1]
			if last.Kind != EntrySystem || !strings.Contains(last.Text, tc.want) {
				t.Fatalf("stamp = %q, want %q", last.Text, tc.want)
			}
		})
	}
}

func TestAgentBackendTurnMetricsDigestAndTurnIndex(t *testing.T) {
	st, err := session.NewJSONLStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	firstUsage := provider.TokenUsage{InputTokens: 100, OutputTokens: 20, CacheRead: 10}
	secondUsage := provider.TokenUsage{InputTokens: 50, OutputTokens: 10}
	sp := &scriptedProvider{streams: [][]provider.StreamEvent{
		{
			{Type: provider.StreamEventText, Text: "hello"},
			{Type: provider.StreamEventDone, Usage: &firstUsage},
		},
		{
			{Type: provider.StreamEventText, Text: "again"},
			{Type: provider.StreamEventDone, Usage: &secondUsage},
		},
	}}
	ag := agent.NewAgent(sp, tool.NewRegistry(), "", 5)
	pol := permission.NewConfigPolicyWithMode(nil, []string{"."}, permission.ParsePermissionMode("bypass"))
	ag.SetPermissionPolicy(pol)
	backend := NewAgentBackend(ag, pol)
	ses := &session.Session{
		ID: "tui2-turn-digest", Title: "Digest", Workspace: t.TempDir(),
		Vendor: "zai", Endpoint: "default", Model: "glm", CreatedAt: time.Now(),
	}
	backend.AttachSession(st, ses)

	if err := backend.RunTurn(context.Background(), "hi", TurnRequest{}); err != nil {
		t.Fatalf("first RunTurn: %v", err)
	}
	metricsAfterFirst := ses.MetricsSnapshot()
	if len(metricsAfterFirst) == 0 || metricsAfterFirst[0].TurnIndex != 1 {
		t.Fatalf("first metric events = %+v, want TurnIndex 1", metricsAfterFirst)
	}
	if got := ses.UsageHistory; len(got) == 0 || got[0].TurnIndex != 1 {
		t.Fatalf("first usage history = %+v, want TurnIndex 1", got)
	}
	digest := backend.TurnMetricsDigest("en")
	if !strings.Contains(digest, "Turn #1") || !strings.Contains(digest, "Tokens") || !strings.Contains(digest, "100\u2191 20\u2193 10 cache") {
		t.Fatalf("english digest = %q", digest)
	}
	if zh := backend.TurnMetricsDigest("zh"); !strings.Contains(zh, "\u7b2c 1 \u8f6e") {
		t.Fatalf("chinese digest = %q", zh)
	}

	if err := backend.RunTurn(context.Background(), "again", TurnRequest{}); err != nil {
		t.Fatalf("second RunTurn: %v", err)
	}
	metricsAfterSecond := ses.MetricsSnapshot()
	if len(metricsAfterSecond) < 2 || metricsAfterSecond[1].TurnIndex != 2 {
		t.Fatalf("second metric events = %+v, want TurnIndex 2", metricsAfterSecond)
	}
	if got := ses.UsageHistory; len(got) < 2 || got[1].TurnIndex != 2 {
		t.Fatalf("second usage history = %+v, want TurnIndex 2", got)
	}
	if second := backend.TurnMetricsDigest("en"); !strings.Contains(second, "Turn #2") {
		t.Fatalf("second digest = %q", second)
	}
}

func TestAgentBackendRunChangeSummaryAndAccumulation(t *testing.T) {
	work := t.TempDir()
	sp := &scriptedProvider{streams: [][]provider.StreamEvent{{{
		Type: provider.StreamEventText, Text: "done",
	}}}}
	ag := agent.NewAgent(sp, tool.NewRegistry(), "", 5)
	ag.SetWorkingDir(work)
	pol := permission.NewConfigPolicyWithMode(nil, []string{"."}, permission.ParsePermissionMode("bypass"))
	ag.SetPermissionPolicy(pol)
	backend := NewAgentBackend(ag, pol)
	if err := backend.RunTurn(context.Background(), "edit", TurnRequest{}); err != nil {
		t.Fatalf("RunTurn: %v", err)
	}
	stats := ag.LastRunStats()
	if stats == nil {
		t.Fatal("agent run stats missing")
	}
	modFile := work + "/main.go"
	newFile := work + "/new.go"
	stats.FilesEdited = []string{modFile, newFile}

	cpMgr := checkpoint.NewManager(20)
	cpMgr.StartRun(stats.RunID())
	cpMgr.Save(modFile, "a\nb\nc\n", "a\nx\nc\n", "edit_file")
	cpMgr.SaveWithExistence(newFile, "", "new\n", "write_file", false)
	ag.SetCheckpointManager(cpMgr)

	summary := backend.RunChangeSummary()
	for _, want := range []string{
		"Files changed in this run (2 files, +2 -1):",
		"  M  main.go  (+1 -1)",
		"  A  new.go  (new file)",
	} {
		if !strings.Contains(summary, want) {
			t.Fatalf("change summary missing %q:\n%s", want, summary)
		}
	}

	// Repeated edits collapse to the first old content and last new content.
	cps := []checkpoint.Checkpoint{
		{RunID: "r1", FilePath: "a.go", OldContent: "l1\nl2\nl3\n", NewContent: "l1\nX\nl3\n"},
		{RunID: "r1", FilePath: "a.go", OldContent: "l1\nX\nl3\n", NewContent: "l1\nX\nl3\nl4\n"},
	}
	changes := accumulateRunChanges(cps, "r1", map[string]bool{"a.go": true})
	fc := changes["a.go"]
	if fc == nil || fc.edits != 2 || fc.added != 2 || fc.deleted != 1 {
		t.Fatalf("accumulated changes = %+v, want edits=2 +2 -1", fc)
	}
}
