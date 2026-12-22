package tui

import (
	"testing"

	"github.com/topcheer/ggcode/internal/cron"
)

// TestIssue5530CronSchedulerLiveHolder pins the late-binding holder: a bare
// Model literal resolves no scheduler, SetCronScheduler publishes, and the
// reflection-time getter observes the assignment.
func TestIssue5530CronSchedulerLiveHolder(t *testing.T) {
	m := &Model{}
	if got := m.cronSchedulerLive(); got != nil {
		t.Fatalf("bare model must resolve no scheduler, got %v", got)
	}
	s := cron.NewScheduler(func(string, bool) {}, "")
	m.SetCronScheduler(s)
	if m.cronScheduler != s {
		t.Fatal("SetCronScheduler must keep the direct field for existing readers")
	}
	if got := m.cronSchedulerLive(); got != s {
		t.Fatal("holder must publish the scheduler to run-completion readers")
	}
}
