package a2a

import (
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/audit"
)

func TestAuditSinkSealsErrSummaryCap(t *testing.T) {
	h := NewTaskHandler(stubWorkspace(), nil, newStubRegistry(),
		WithMaxTasks(5), WithTimeout(5*time.Second))
	var got audit.Event
	done := make(chan struct{})
	h.mu.Lock()
	h.auditSink = func(ev audit.Event) { got = ev; close(done) }
	fake := &Task{ID: "cap-task", Skill: "bogus"}
	h.mu.Unlock()

	long := make([]byte, auditErrMax+50)
	for i := range long {
		long[i] = 'x'
	}
	h.auditTaskEvent(fake, "a2a.task.failed", audit.StatusError, string(long))

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("auditTaskEvent must invoke the configured sink")
	}
	if len(got.Err) != auditErrMax {
		t.Errorf("err summary length = %d, want capped at %d", len(got.Err), auditErrMax)
	}
}

func TestAuditSinkNilIsInert(t *testing.T) {
	h := NewTaskHandler(stubWorkspace(), nil, newStubRegistry(),
		WithMaxTasks(5), WithTimeout(5*time.Second))
	h.mu.Lock()
	fake := &Task{ID: "t", Skill: "bogus"}
	h.auditSink = nil
	h.mu.Unlock()
	h.auditTaskEvent(fake, "a2a.task.received", audit.StatusOK, "")
}
