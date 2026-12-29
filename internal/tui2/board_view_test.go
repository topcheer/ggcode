package tui2

import (
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/ggcode/internal/peers"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
)

// boardTestSnapshot has two plans: the first with an active, an unassigned
// (blocked) and a delivered task, the second with one accepted task.
func boardTestSnapshot() BoardSnapshot {
	now := time.Now()
	return BoardSnapshot{
		Plans: []peers.Plan{
			{ID: "plan-1", Rev: 3, Subject: "完成登录页重构", Coordinator: "reviewer", Acceptance: "human", State: "active", UpdatedAt: now,
				Tasks: []peers.Task{
					{ID: "T1", Title: "写登录表单", Owner: "reviewer", State: "active", Progress: "60%", UpdatedAt: now.Add(-2 * time.Hour)},
					{ID: "T2", Title: "接口联调", State: "unassigned", DependsOn: []string{"T1"}, UpdatedAt: now.Add(-30 * time.Minute)},
					{ID: "T3", Title: "补测试", Owner: "alpha", State: "delivered", Evidence: "改了 login_test.go", UpdatedAt: now.Add(-25 * time.Hour)},
				}},
			{ID: "plan-2", Rev: 1, Subject: "清理依赖", Coordinator: "alpha", Acceptance: "coordinator", State: "active", UpdatedAt: now,
				Tasks: []peers.Task{{ID: "T4", Title: "升级 go.mod", Owner: "alpha", State: "accepted", UpdatedAt: now}}},
		},
		Agents: []string{"reviewer", "alpha"},
	}
}

type boardCallbacks struct {
	mu    sync.Mutex
	calls []string
}

func (c *boardCallbacks) record(s string) { c.mu.Lock(); c.calls = append(c.calls, s); c.mu.Unlock() }
func (c *boardCallbacks) last() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.calls) == 0 {
		return ""
	}
	return c.calls[len(c.calls)-1]
}

func (c *boardCallbacks) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.calls)
}

// selectedOnUI reads the Board's selection on the UI thread: the key handler
// moves it there, so a read from the test goroutine would race.
func selectedOnUI(t *testing.T, app *opentui.App, v *BoardView) (string, string) {
	t.Helper()
	type pair struct{ plan, task string }
	got := uiEval(t, app, func() pair {
		p, task := v.Selected()
		return pair{p, task}
	})
	return got.plan, got.task
}

// squash removes the spacing the simulation screen puts between wide glyphs
// so CJK text can be matched.
func squash(s string) string { return strings.ReplaceAll(s, " ", "") }

// waitBoardText waits until the squashed screen contains the squashed want.
func waitBoardText(t *testing.T, app *opentui.App, sim tcell.SimulationScreen, want string) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		text := uiText(t, app, sim)
		if strings.Contains(squash(text), squash(want)) {
			return text
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("board never showed %q; screen:\n%s", want, uiText(t, app, sim))
	return ""
}

func newBoardView(t *testing.T, snap BoardSnapshot) (*BoardView, *opentui.App, tcell.SimulationScreen, *boardCallbacks) {
	t.Helper()
	cb := &boardCallbacks{}
	sim := newSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	v := NewBoardView(BoardViewOptions{
		App:        app,
		OnAccept:   func(p, task string) { cb.record("accept " + p + "/" + task) },
		OnReopen:   func(p, task, note string) { cb.record("reopen " + task + ":" + note) },
		OnReassign: func(p, task, owner string) { cb.record("reassign " + task + ":" + owner) },
		OnDropPlan: func(p string) { cb.record("drop " + p) },
		OnDelegate: func(p string) { cb.record("delegate " + p) },
		OnBack:     func() { cb.record("back") },
	})
	screens := NewScreens(app)
	screens.Show(v.Frame())
	v.Update(snap)
	roomRunAtSize(t, app, sim, v.Frame())
	// Focus on the UI thread: App.Focus marks nodes dirty while the render
	// loop reads them.
	uiEval(t, app, func() bool { v.Focus(); return true })
	return v, app, sim, cb
}

// TestBoardViewRendersPlansAndTasks pins the layout: a header row per plan
// with coordinator and acceptance, task rows with owner, state, progress, age
// and the blocked-by note, evidence folded into the delivered row's title.
func TestBoardViewRendersPlansAndTasks(t *testing.T) {
	_, app, sim, _ := newBoardView(t, boardTestSnapshot())
	text := waitBoardText(t, app, sim, "Board")
	flat := squash(text)
	for _, want := range []string{"2plans", "4tasks", "完成登录页重构", "coordinatorreviewer", "acceptancehuman", "写登录表单", "reviewer", "active", "60%", "接口联调", "(unassigned)", "blockedbyT1", "补测试", "delivered", "1d", "清理依赖", "acceptancecoordinator", "T4"} {
		if !strings.Contains(flat, want) {
			t.Errorf("board must show %q:\n%s", want, text)
		}
	}
}

// TestBoardViewSelectionAndActions pins the keys: the selection skips plan
// headers, Enter/a accept, r opens the note prompt, o the owner prompt (with
// roster validation), p drops the plan, d delegates acceptance, Alt+B goes
// back.
func TestBoardViewSelectionAndActions(t *testing.T) {
	v, app, sim, cb := newBoardView(t, boardTestSnapshot())
	waitBoardText(t, app, sim, "Board")
	if p, task := selectedOnUI(t, app, v); p != "plan-1" || task != "T1" {
		t.Fatalf("initial selection = %s/%s, want plan-1/T1", p, task)
	}
	// Down twice reaches T3 (the delivered one); the plan header is skipped.
	sim.InjectKey(tcell.KeyDown, 0, 0)
	sim.InjectKey(tcell.KeyDown, 0, 0)
	waitForPick(t, 3*time.Second, func() bool { _, task := selectedOnUI(t, app, v); return task == "T3" })
	// Enter accepts the delivered task.
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForPick(t, 3*time.Second, func() bool { return cb.last() == "accept plan-1/T3" })
	// 'a' too.
	sim.InjectKey(tcell.KeyRune, 'a', 0)
	waitForPick(t, 3*time.Second, func() bool { return cb.last() == "accept plan-1/T3" && cb.count() == 2 })
	// 'r' opens the note prompt; typing and Enter reopen with the note.
	sim.InjectKey(tcell.KeyRune, 'r', 0)
	waitBoardText(t, app, sim, "esccancel")
	sim.InjectKeyBytes([]byte("needs the error path"))
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForPick(t, 3*time.Second, func() bool { return cb.last() == "reopen T3:needs the error path" })
	// 'o' opens the owner prompt; an unknown agent is refused with a message.
	sim.InjectKey(tcell.KeyRune, 'o', 0)
	waitBoardText(t, app, sim, "esccancel")
	sim.InjectKeyBytes([]byte("ghost"))
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForPick(t, 3*time.Second, func() bool {
		done := make(chan string, 1)
		app.Post(func() { done <- v.message })
		return strings.Contains(<-done, "unknown agent ghost")
	})
	// A roster member is reassigned.
	sim.InjectKey(tcell.KeyRune, 'o', 0)
	waitBoardText(t, app, sim, "esccancel")
	sim.InjectKeyBytes([]byte("alpha"))
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitForPick(t, 3*time.Second, func() bool { return cb.last() == "reassign T3:alpha" })
	// 'p' drops the selected task's plan, 'd' delegates its acceptance.
	sim.InjectKey(tcell.KeyRune, 'p', 0)
	waitForPick(t, 3*time.Second, func() bool { return cb.last() == "drop plan-1" })
	sim.InjectKey(tcell.KeyRune, 'd', 0)
	waitForPick(t, 3*time.Second, func() bool { return cb.last() == "delegate plan-1" })
	// Alt+B leaves the Board.
	sim.InjectKey(tcell.KeyRune, 'b', tcell.ModAlt)
	waitForPick(t, 3*time.Second, func() bool { return cb.last() == "back" })
}

// TestBoardViewUpdateKeepsSelection pins that a new snapshot keeps the
// selection on the same task and falls back to the first task when it is gone.
func TestBoardViewUpdateKeepsSelection(t *testing.T) {
	v, app, sim, _ := newBoardView(t, boardTestSnapshot())
	waitBoardText(t, app, sim, "Board")
	sim.InjectKey(tcell.KeyDown, 0, 0)
	waitForPick(t, 3*time.Second, func() bool { _, task := selectedOnUI(t, app, v); return task == "T2" })
	snap := boardTestSnapshot()
	snap.Plans[0].Tasks[1].State = "assigned"
	app.Post(func() { v.Update(snap) })
	waitForPick(t, 3*time.Second, func() bool { _, task := selectedOnUI(t, app, v); return task == "T2" })
	// Remove the selected task: the selection falls back to the first one.
	snap.Plans[0].Tasks = []peers.Task{snap.Plans[0].Tasks[0], snap.Plans[0].Tasks[2]}
	app.Post(func() { v.Update(snap) })
	waitForPick(t, 3*time.Second, func() bool { _, task := selectedOnUI(t, app, v); return task == "T1" })
	// No tasks at all: nothing selected, keys are harmless.
	app.Post(func() { v.Update(BoardSnapshot{Agents: []string{}}) })
	waitForPick(t, 3*time.Second, func() bool {
		done := make(chan bool, 1)
		app.Post(func() { p, task := v.Selected(); done <- p == "" && task == "" })
		return <-done
	})
	sim.InjectKey(tcell.KeyDown, 0, 0)
	done := make(chan string, 1)
	app.Post(func() { p, task := v.Selected(); done <- p + "/" + task })
	if got := <-done; got != "/" {
		t.Fatalf("selection with no tasks = %s", got)
	}
	_ = core.NewNode
}

// A plan whose only task was just accepted still lists the task row, so the
// header must not say "no tasks" above it (UX journey 2026-12-29).
func TestBoardHeaderSummaryAllClosed(t *testing.T) {
	v := &BoardView{snap: BoardSnapshot{Plans: []peers.Plan{{ID: "p", Tasks: []peers.Task{{ID: "t", State: "accepted"}}}}}}
	if got := v.headerSummary(); got != " · 1 plans · 1 tasks · all closed" {
		t.Fatalf("all closed: %q", got)
	}
	v = &BoardView{snap: BoardSnapshot{Plans: []peers.Plan{{ID: "p"}}}}
	if got := v.headerSummary(); got != " · 1 plans · no tasks" {
		t.Fatalf("no tasks: %q", got)
	}
}

// TestBoardViewTrLocalizesHints pins BoardViewOptions.Tr: the hints, the
// prompts and the plan header fragments go through it (the Board was
// hardcoded Chinese before the i18n work, owner question 2026-12-29).
func TestBoardViewTrLocalizesHints(t *testing.T) {
	cb := &boardCallbacks{}
	sim := newSim(t, 120, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	v := NewBoardView(BoardViewOptions{
		App:      app,
		Tr:       func(text string) string { return trUILang("zh", text) },
		OnAccept: func(p, task string) { cb.record("accept " + p + "/" + task) },
		OnReopen: func(p, task, note string) { cb.record("reopen " + task + ":" + note) },
	})
	v.Update(boardTestSnapshot())
	NewScreens(app).Show(v.Frame())
	roomRunAtSize(t, app, sim, v.Frame())
	text := roomStripped(t, app, sim)
	roomWantAll(t, text, "↑↓任务·enter接受", "·验收human", "·协调者reviewer", "·2计划·4任务·1active·1delivered·1unassigned")
	// The English catalog renders without Chinese (a fresh screen: the
	// Board is a separate frame from the Room-sized one above).
	sim2 := newSim(t, 120, 30)
	app2 := opentui.New(opentui.Options{Screen: sim2, Mouse: true})
	en := NewBoardView(BoardViewOptions{
		App:      app2,
		Tr:       func(text string) string { return trUILang("en", text) },
		OnAccept: func(string, string) {},
	})
	// ASCII data: the plan subjects and task titles are the agents' own
	// words (zh in the fixture), not UI strings.
	asciiSnap := boardTestSnapshot()
	asciiSnap.Plans[0].Subject, asciiSnap.Plans[1].Subject = "login page refactor", "dependency cleanup"
	for i := range asciiSnap.Plans[0].Tasks {
		asciiSnap.Plans[0].Tasks[i].Title = "task " + asciiSnap.Plans[0].Tasks[i].ID
		asciiSnap.Plans[0].Tasks[i].Evidence = ""
	}
	asciiSnap.Plans[1].Tasks[0].Title = "upgrade go.mod"
	en.Update(asciiSnap)
	NewScreens(app2).Show(en.Frame())
	roomRunAtSize(t, app2, sim2, en.Frame())
	if i := strings.IndexFunc(roomStripped(t, app2, sim2), func(r rune) bool { return unicode.Is(unicode.Han, r) }); i >= 0 {
		t.Fatalf("Chinese on the English Board screen at %d", i)
	}
}
