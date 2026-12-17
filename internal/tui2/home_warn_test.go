package tui2

import (
	"strings"
	"testing"
	"time"

	"github.com/gdamore/tcell/v2"
)

func waitHomeWarnDone(t *testing.T, result *homeWarnResult) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !result.done.Load() && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !result.done.Load() {
		t.Fatal("home warning dialog did not finish")
	}
}

func TestHomeWarnDialogContinueAndExit(t *testing.T) {
	for _, tc := range []struct {
		name string
		key  rune
		want bool
	}{
		{"continue", 'c', true},
		{"exit", 'e', false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sim := newSim(t, 90, 28)
			app, result := buildHomeWarnApp("en", sim)
			startRun(t, app)
			waitText(t, app, sim, "You are in your HOME directory")
			sim.InjectKey(tcell.KeyRune, tc.key, 0)
			waitHomeWarnDone(t, result)
			if got := result.confirmed.Load(); got != tc.want {
				t.Fatalf("key %q confirmed = %v, want %v", tc.key, got, tc.want)
			}
		})
	}
}

func TestHomeWarnDialogChineseCopy(t *testing.T) {
	sim := newSim(t, 90, 28)
	app, _ := buildHomeWarnApp("zh-CN", sim)
	startRun(t, app)
	waitText(t, app, sim, "HOME")
	text := strings.ReplaceAll(screenText(sim), " ", "")
	for _, want := range []string{"你正在HOME目录下启动", "仍然继续", "退出"} {
		if !strings.Contains(text, want) {
			t.Fatalf("chinese dialog missing %q:\n%s", want, text)
		}
	}
}

func TestHomeWarnDialogEnterContinues(t *testing.T) {
	sim := newSim(t, 90, 28)
	app, result := buildHomeWarnApp("en", sim)
	startRun(t, app)
	waitText(t, app, sim, "Continue anyway")
	sim.InjectKey(tcell.KeyEnter, 0, 0)
	waitHomeWarnDone(t, result)
	if !result.confirmed.Load() {
		t.Fatal("Enter on default option should continue")
	}
}
