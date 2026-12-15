package tui2

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/gdamore/tcell/v2"
	"github.com/topcheer/go-opentui/opentui"
)

func TestCronFormCreateEditAndDelete(t *testing.T) {
	sim := newSim(t, 112, 34)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	var mu sync.Mutex
	jobs := []CronInfo{}
	var created, updated []string
	sh := New(Options{
		App: app, SessionName: "cron-form", Backend: &fakeBackend{},
		CronProvider: func() []CronInfo {
			mu.Lock()
			defer mu.Unlock()
			return append([]CronInfo(nil), jobs...)
		},
		OnCronValidate: func(schedule string) (string, error) {
			if strings.Contains(schedule, "bad") {
				return "", fmt.Errorf("invalid cron expression")
			}
			return "2026-12-16 09:00:00 CST", nil
		},
		OnCronCreate: func(schedule, prompt string, recurring, queueIfBusy bool) error {
			mu.Lock()
			defer mu.Unlock()
			created = append(created, schedule+"|"+prompt)
			jobs = append(jobs, CronInfo{ID: "cron-new", CronExpr: schedule, Prompt: prompt, Recurring: recurring, QueueIfBusy: queueIfBusy})
			return nil
		},
		OnCronUpdate: func(id, schedule, prompt string, queueIfBusy bool) error {
			mu.Lock()
			defer mu.Unlock()
			updated = append(updated, id+"|"+schedule+"|"+prompt)
			for i := range jobs {
				if jobs[i].ID == id {
					jobs[i].CronExpr = schedule
					jobs[i].Prompt = prompt
					jobs[i].QueueIfBusy = queueIfBusy
				}
			}
			return nil
		},
		OnCronAction: func(action, id string) error {
			mu.Lock()
			defer mu.Unlock()
			if action == "delete" {
				for i := range jobs {
					if jobs[i].ID == id {
						jobs = append(jobs[:i], jobs[i+1:]...)
						break
					}
				}
			}
			return nil
		},
	})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/cron")
	waitText(t, app, sim, "Scheduled jobs")
	clickText(t, sim, app, "New job")
	waitText(t, app, sim, "New cron job")
	sim.InjectKeyBytes([]byte("*/10 * * * *"))
	waitForUI(t, app, "schedule typed", func() bool { return sh.cronFormSchedule() == "*/10 * * * *" })
	waitText(t, app, sim, "next fire: 2026-12-16 09:00:00 CST")
	uiEval(t, app, func() bool { sh.app.Focus(sh.cronForm.prompt.Node); return true })
	sim.InjectKeyBytes([]byte("run the deployment check"))
	waitForUI(t, app, "prompt typed", func() bool { return sh.cronFormPrompt() == "run the deployment check" })
	clickText(t, sim, app, "Save")
	waitForUI(t, app, "cron created", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(created) == 1 && created[0] == "*/10 * * * *|run the deployment check" && sh.cronForm == nil
	})
	waitText(t, app, sim, "*/10 * * * *")
	waitText(t, app, sim, "run the deployment check")

	// Select the job and edit its schedule.
	clickText(t, sim, app, "Edit")
	waitText(t, app, sim, "Edit cron job")
	sim.InjectKey(tcell.KeyCtrlU, 0, 0)
	sim.InjectKeyBytes([]byte("*/15 * * * *"))
	waitText(t, app, sim, "next fire: 2026-12-16 09:00:00 CST")
	clickText(t, sim, app, "Save")
	waitForUI(t, app, "cron updated", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(updated) == 1 && updated[0] == "cron-new|*/15 * * * *|run the deployment check"
	})
	waitText(t, app, sim, "*/15 * * * *")

	// Inline validation keeps the form open on a bad schedule.
	clickText(t, sim, app, "Edit")
	waitText(t, app, sim, "Edit cron job")
	sim.InjectKey(tcell.KeyCtrlU, 0, 0)
	sim.InjectKeyBytes([]byte("bad schedule"))
	clickText(t, sim, app, "Save")
	waitText(t, app, sim, "Invalid schedule")
	waitForUI(t, app, "form stays open on error", func() bool { return sh.cronForm != nil })
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "form closed", func() bool { return sh.cronForm == nil })

	// Delete via the existing action.
	clickText(t, sim, app, "Delete")
	waitForUI(t, app, "cron deleted", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(jobs) == 0
	})
	sim.InjectKey(tcell.KeyEsc, 0, 0)
	waitForUI(t, app, "cron panel closed", func() bool { return sh.cronPanel == nil })
}

func (s *Shell) cronFormSchedule() string {
	if s.cronForm == nil || s.cronForm.schedule == nil {
		return ""
	}
	return s.cronForm.schedule.Value()
}

func (s *Shell) cronFormPrompt() string {
	if s.cronForm == nil || s.cronForm.prompt == nil {
		return ""
	}
	return s.cronForm.prompt.Value()
}
