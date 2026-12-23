package main

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/agentruntime"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tui2"
	"github.com/topcheer/ggcode/internal/tunnel"
	"github.com/topcheer/go-opentui/opentui"
)

// D4 (S4#43): a phone joining a tui2 share whose relay buffer is empty is
// seeded with the terminal transcript (Shell.TranscriptTail) through the
// snapshot provider's History instead of an empty screen.

func historyTestTail() []tui2.TranscriptTailItem {
	return []tui2.TranscriptTailItem{
		{Role: "user", Text: "what is up?"},
		{Role: "assistant", Text: "the sky"},
		{Role: "reasoning", Text: "thinking about it"},
		{Role: "system", Text: "Share URL: https://relay.example/x?<redacted>"},
		{Role: "error", Text: "boom"},
	}
}

func TestTui2SnapshotProviderSeedsTranscriptHistory(t *testing.T) {
	calls := 0
	provider := tui2SnapshotProvider(
		func() tunnel.SessionInfoData {
			return tunnel.SessionInfoData{Workspace: "/tmp/project", Version: "dev"}
		},
		func() tunnel.StatusData { return tunnel.StatusData{Status: tunnel.StatusBusy} },
		func() []tui2.TranscriptTailItem { calls++; return historyTestTail() },
	)

	snapshot := provider()
	want := []tunnel.HistoryEntry{
		{Role: "user", Content: "what is up?"},
		{Role: "assistant", Content: "the sky"},
		{Role: "reasoning", Content: "thinking about it"},
		{Role: "system", Content: "Share URL: https://relay.example/x?<redacted>"},
		{Role: "error", Content: "boom"},
	}
	if !reflect.DeepEqual(snapshot.History, want) {
		t.Fatalf("snapshot history = %+v, want %+v", snapshot.History, want)
	}
	if snapshot.SessionInfo.Workspace != "/tmp/project" || snapshot.Status.Status != tunnel.StatusBusy {
		t.Fatalf("snapshot lost its session info / status: %+v", snapshot)
	}
	if calls != 1 {
		t.Fatalf("transcript tail read %d times per snapshot, want once", calls)
	}
}

func TestTui2SnapshotProviderWithoutShellHasNoHistory(t *testing.T) {
	sessionInfo := func() tunnel.SessionInfoData { return tunnel.SessionInfoData{Workspace: "/tmp/project"} }
	status := func() tunnel.StatusData { return tunnel.StatusData{Status: tunnel.StatusIdle} }

	if snapshot := tui2SnapshotProvider(sessionInfo, status, nil)(); len(snapshot.History) != 0 {
		t.Fatalf("snapshot without a shell carries history: %+v", snapshot.History)
	}
	if snapshot := tui2SnapshotProvider(sessionInfo, status, func() []tui2.TranscriptTailItem { return nil })(); snapshot.History != nil {
		t.Fatalf("an empty transcript tail must yield a nil history, got %+v", snapshot.History)
	}
}

// TestTui2SnapshotHistoryReachesAPhoneJoiningAnEmptyRoom drives the real
// wire: with an empty replay journal the broker seeds the join from the
// snapshot provider, so the transcript rows must arrive as frames.
func TestTui2SnapshotHistoryReachesAPhoneJoiningAnEmptyRoom(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	online := tunnel.NewBroker(nil)
	t.Cleanup(online.Stop)
	phone := &recordingPhoneTransport{}
	online.SetP2PTransport(phone)
	online.SetSnapshotProvider(tui2SnapshotProvider(
		func() tunnel.SessionInfoData {
			return tunnel.SessionInfoData{Workspace: "/tmp/project", Version: "dev"}
		},
		func() tunnel.StatusData { return tunnel.StatusData{Status: tunnel.StatusIdle} },
		historyTestTail,
	))

	online.SendSnapshotFromProvider()

	// The error row is the last seeded one: once it is on the wire every
	// earlier transcript row has been sent too.
	waitPhoneFrameType(t, phone, tunnel.EventError)
	msgs := phone.frames()
	if got := phoneFramesOfType(msgs, tunnel.EventUserMessage); len(got) != 1 || !strings.Contains(string(got[0].Data), "what is up?") {
		t.Fatalf("phone received no transcript user row: %+v", msgs)
	}
	// json.Marshal escapes < and >, so the row is decoded before matching.
	var systemRow tunnel.MessageData
	if got := phoneFramesOfType(msgs, tunnel.EventSystemMessage); len(got) != 1 || json.Unmarshal(got[0].Data, &systemRow) != nil || !strings.Contains(systemRow.Text, "<redacted>") {
		t.Fatalf("phone received no redacted system row: %+v", msgs)
	}
	if got := phoneFramesOfType(msgs, tunnel.EventError); len(got) != 1 || !strings.Contains(string(got[0].Data), "boom") {
		t.Fatalf("phone received no transcript error row: %+v", msgs)
	}
	if got := phoneFramesOfType(msgs, tunnel.EventReasoning); len(got) != 1 || !strings.Contains(string(got[0].Data), "thinking about it") {
		t.Fatalf("phone received no transcript reasoning row: %+v", msgs)
	}
	text := waitPhoneFrameType(t, phone, tunnel.EventText)
	if len(text) == 0 || !strings.Contains(string(text[0].Data), "the sky") {
		t.Fatalf("phone received no transcript assistant row: %+v", text)
	}
	for _, m := range msgs {
		if tunnelDenylist.MatchString(string(m.Data)) {
			t.Fatalf("%s frame carries a credential key: %s", m.Type, m.Data)
		}
	}
}

// #6233 review blocker: afterActivateSession runs on the UI goroutine
// (selectSession -> OnSessionSelect) and its share rebind asks the broker for
// a snapshot whose History the provider reads through Shell.TranscriptTail -
// a hop to the very loop the call is blocking. Without the seed the switch
// stalled for transcriptTailTimeout (10 s) and the phone got a nil History.
func TestAfterActivateSessionOnTheUIGoroutineWithAShareReturnsFastAndSeedsHistory(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	sim.SetSize(100, 30)
	t.Cleanup(sim.Fini)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := tui2.New(tui2.Options{App: app, SessionName: "switch-share"})
	startTUI2App(t, app)
	postBool(t, app, func() bool {
		sh.AppendMessage(tui2.Message{Role: "user", Text: "what is up?"})
		sh.AppendMessage(tui2.Message{Role: "assistant", Text: "the sky"})
		return true
	})

	// A real active share (production StartShare over a local fake relay); the
	// broker is observed through a recording P2P transport.
	relay := newFakeShareRelay(t)
	host := agentruntime.NewTunnelHost()
	t.Cleanup(host.Close)
	if _, err := host.StartShare(agentruntime.ShareConfig{
		Workspace: "/tmp/project", Model: "m", Provider: "p", Mode: "supervised", Version: "test",
		RelayURL: relay.wsURL,
		SnapshotProvider: tui2SnapshotProvider(
			func() tunnel.SessionInfoData {
				return tunnel.SessionInfoData{Workspace: "/tmp/project", Version: "dev"}
			},
			func() tunnel.StatusData { return tunnel.StatusData{Status: tunnel.StatusIdle} },
			func() []tui2.TranscriptTailItem {
				return sh.TranscriptTail(tui2ShareHistoryMaxEntries, tui2ShareHistoryMaxBytes)
			},
		),
	}); err != nil {
		t.Fatalf("StartShare: %v", err)
	}
	broker := host.ShareBroker()
	if broker == nil {
		t.Fatal("no active share after StartShare")
	}
	phone := &recordingPhoneTransport{}
	broker.SetP2PTransport(phone)
	// StartShare's own snapshot warmed the tail cache; let it age past the
	// freshness window so the rebind's read really needs the UI goroutine.
	time.Sleep(2 * tui2.TranscriptTailFreshFor)

	deps := tui2AfterActivateDeps{Shell: sh, ShareHost: host}
	ses := &session.Session{ID: "sess-switch", Title: "switched"}
	elapsed := make(chan time.Duration, 1)
	app.Post(func() {
		start := time.Now()
		afterActivateSession(deps, ses)
		elapsed <- time.Since(start)
	})
	select {
	case d := <-elapsed:
		// Before the fix the read hopped to the UI goroutine and waited for
		// it for 10 s; without the cache refresh it would wait the hop
		// timeout; with it the read is a copy of the transcript on the spot.
		if d >= tui2.TranscriptTailHopTimeout/2 {
			t.Fatalf("afterActivateSession took %v on the UI goroutine with an active share, want < %v (the transcript read waited for the UI loop)", d, tui2.TranscriptTailHopTimeout/2)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("afterActivateSession did not return on the UI goroutine")
	}

	// The snapshot reached the phone with the transcript as its History: the
	// assistant row is the last seeded one.
	text := waitPhoneFrameType(t, phone, tunnel.EventText)
	if len(text) == 0 || !strings.Contains(string(text[0].Data), "the sky") {
		t.Fatalf("phone received no transcript assistant row: %+v", text)
	}
	if got := phoneFramesOfType(phone.frames(), tunnel.EventUserMessage); len(got) == 0 || !strings.Contains(string(got[0].Data), "what is up?") {
		t.Fatalf("phone received no transcript user row: %+v", phone.frames())
	}
}

// #6233 review round 2: the switch reloads the transcript BEFORE the
// activation hooks (OnSessionSelect / OnNewSession: SetMessages, then
// afterActivate). With that ordering the frames the switch emits carry the
// new session's rows only - with the rebind first, the rebind seeded the tail
// cache from the previous session's rows and the phone got session B's header
// over session A's transcript (then recorded into B's projection journal).
func TestSessionSwitchWithAShareSeedsOnlyTheNewSessionsTranscript(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	sim := tcell.NewSimulationScreen("UTF-8")
	if err := sim.Init(); err != nil {
		t.Fatal(err)
	}
	sim.SetSize(100, 30)
	t.Cleanup(sim.Fini)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := tui2.New(tui2.Options{App: app, SessionName: "switch-share"})
	startTUI2App(t, app)
	postBool(t, app, func() bool {
		sh.AppendMessage(tui2.Message{Role: "user", Text: "OLDSESSION-A question"})
		sh.AppendMessage(tui2.Message{Role: "assistant", Text: "OLDSESSION-A answer"})
		return true
	})
	relay := newFakeShareRelay(t)
	host := agentruntime.NewTunnelHost()
	t.Cleanup(host.Close)
	if _, err := host.StartShare(agentruntime.ShareConfig{
		Workspace: "/tmp/project", Model: "m", Provider: "p", Mode: "supervised", Version: "test",
		RelayURL: relay.wsURL,
		SnapshotProvider: tui2SnapshotProvider(
			func() tunnel.SessionInfoData {
				return tunnel.SessionInfoData{Workspace: "/tmp/project", Version: "dev"}
			},
			func() tunnel.StatusData { return tunnel.StatusData{Status: tunnel.StatusIdle} },
			func() []tui2.TranscriptTailItem {
				return sh.TranscriptTail(tui2ShareHistoryMaxEntries, tui2ShareHistoryMaxBytes)
			},
		),
	}); err != nil {
		t.Fatalf("StartShare: %v", err)
	}
	broker := host.ShareBroker()
	if broker == nil {
		t.Fatal("no active share after StartShare")
	}
	phone := &recordingPhoneTransport{}
	broker.SetP2PTransport(phone)
	// Let StartShare's own snapshot (and the tail cache it warmed from the
	// OLD session) age past the freshness window.
	time.Sleep(2 * tui2.TranscriptTailFreshFor)
	pre := len(phone.frames())

	postBool(t, app, func() bool {
		// The production ordering of OnSessionSelect: reload, then activate.
		sh.SetMessages([]tui2.Message{
			{Role: "user", Text: "NEWSESSION-B question"},
			{Role: "assistant", Text: "NEWSESSION-B answer"},
		})
		afterActivateSession(tui2AfterActivateDeps{Shell: sh, ShareHost: host}, &session.Session{ID: "sess-b", Title: "B"})
		return true
	})
	// The seeded rows arrive as the user row, then the assistant row as a text
	// frame flushed on the broker's text tick: wait for the last one (it is the
	// row the previous transcript would have ended with under the old ordering).
	sawUser, sawAnswer := false, false
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && !sawAnswer {
		for _, m := range phone.frames()[pre:] {
			if m.Type == tunnel.EventUserMessage && strings.Contains(string(m.Data), "NEWSESSION-B question") {
				sawUser = true
			}
			if m.Type == tunnel.EventText && strings.Contains(string(m.Data), "NEWSESSION-B answer") {
				sawAnswer = true
			}
		}
		if !sawAnswer {
			time.Sleep(20 * time.Millisecond)
		}
	}
	// Grace: frames in flight when the last seeded row arrived (the phone
	// records them asynchronously) are part of the switch too.
	time.Sleep(300 * time.Millisecond)
	var seeded []tunnel.GatewayMessage
	for _, m := range phone.frames()[pre:] {
		switch m.Type {
		case tunnel.EventUserMessage, tunnel.EventText, tunnel.EventReasoning, tunnel.EventSystemMessage, tunnel.EventError:
			seeded = append(seeded, m)
		}
	}
	if !sawUser || !sawAnswer {
		t.Fatalf("the switch did not seed the new session's transcript (user=%v answer=%v): %v", sawUser, sawAnswer, typesOf(phone.frames()[pre:]))
	}
	for _, m := range seeded {
		if strings.Contains(string(m.Data), "OLDSESSION-A") {
			t.Fatalf("the switch projected a row of the session being left: %s %s", m.Type, m.Data)
		}
	}
}

// The production ordering itself: EVERY afterActivate( site in tui2_open.go
// (OnSessionSelect, OnNewSession, OnSessionDelete - round 3 found the fourth
// caller) must reload the transcript (sh.SetMessages) BEFORE the activation
// hooks, whose share rebind snapshots the tail; and the /branch rebind lives
// in OnSessionBranchLoaded - the hook the shell runs after it replaced the
// transcript - not in OnSessionBranch, which runs before the reload (#6233
// review rounds 2 + 3).
func TestOpenTUISessionActivationReloadsTheTranscriptBeforeTheShareRebind(t *testing.T) {
	src, err := os.ReadFile("tui2_open.go")
	if err != nil {
		t.Fatalf("read tui2_open.go: %v", err)
	}
	s := string(src)
	closure := func(start, end string) string {
		i := strings.Index(s, start)
		if i < 0 {
			t.Fatalf("tui2_open.go lost %q", start)
		}
		rest := s[i:]
		j := strings.Index(rest, end)
		if j < 0 {
			t.Fatalf("tui2_open.go: %q has no closing %q", start, end)
		}
		return rest[:j]
	}
	const call = "afterActivate("
	sites := 0
	for i := 0; ; {
		j := strings.Index(s[i:], call)
		if j < 0 {
			break
		}
		i += j
		// The closure's own definition is not a call site.
		if strings.HasPrefix(s[max(0, i-4):i], ":= f") {
			i += len(call)
			continue
		}
		sites++
		// The enclosing option callback: the nearest "On...: func(" line at
		// the two-tab option indentation before the site.
		head := s[:i]
		k := strings.LastIndex(head, "\n\t\tOn")
		if k < 0 {
			t.Fatalf("afterActivate( site %d is not inside an option callback:\n%s", sites, head[max(0, len(head)-200):])
		}
		body := head[k:]
		if r := strings.Index(body, "sh.SetMessages("); r < 0 {
			t.Fatalf("afterActivate( site %d (%s) does not reload the transcript first:\n%s", sites, firstLine(strings.TrimPrefix(body, "\n")), body)
		}
		i += len(call)
	}
	if sites != 3 {
		t.Fatalf("tui2_open.go has %d afterActivate( call sites, want the 3 known ones (OnSessionSelect, OnNewSession, OnSessionDelete) - a new site must reload the transcript before activating too", sites)
	}
	for _, c := range []struct{ name, start string }{
		{"OnSessionSelect", "OnSessionSelect: func(id string) error {"},
		{"OnNewSession", "OnNewSession: func() {"},
		{"OnSessionDelete", "OnSessionDelete: func(id string) error {"},
	} {
		body := closure(c.start, "\n\t\t},\n")
		r := strings.Index(body, "sh.SetMessages(")
		a := strings.Index(body, call)
		if r < 0 || a < 0 || r > a {
			t.Fatalf("%s must reload the transcript (sh.SetMessages) before the activation hooks (afterActivate):\n%s", c.name, body)
		}
	}
	if strings.Contains(closure("OnSessionBranch: func(", "\n\t\t},\n"), "rebindOpenTUITunnelSessionFromUI(") {
		t.Fatal("the /branch share rebind must not run in OnSessionBranch (before the transcript reload)")
	}
	if !strings.Contains(closure("OnSessionBranchLoaded: func() {", "\n\t\t},\n"), "rebindOpenTUITunnelSessionFromUI(") {
		t.Fatal("the /branch share rebind must run in OnSessionBranchLoaded (after the transcript reload)")
	}
}

func firstLine(s string) string {
	if i := strings.Index(s, "\n"); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return s
}
