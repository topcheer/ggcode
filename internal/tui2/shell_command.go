package tui2

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/safego"
	toolpkg "github.com/topcheer/ggcode/internal/tool"
)

// shellRunState tracks one active legacy shell command. Output is applied on
// the UI thread; cancel is safe from any goroutine.
type shellRunState struct {
	command string
	ctx     context.Context
	cancel  context.CancelFunc
	jobID   string
	entry   *Entry
	running bool
}

func (s *Shell) submitShellCommand(command string) {
	if s == nil || s.composer == nil {
		return
	}
	command = strings.TrimSpace(command)
	if strings.HasPrefix(command, "$ ") || strings.HasPrefix(command, "!\t") {
		command = strings.TrimSpace(command[2:])
	}
	if strings.HasPrefix(command, "! ") {
		command = strings.TrimSpace(command[2:])
	}
	if command == "" {
		return
	}
	if s.shellRun != nil && s.shellRun.running {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "A shell command is already running. Press Esc to cancel it first."}, true)
		return
	}
	s.composer.Clear()
	s.recordHistory("$ " + command)
	e := &Entry{Kind: EntryShell, ShellCommand: command, ShellStatus: "running"}
	s.appendEntry(e, true)

	ctx, cancel := context.WithCancel(context.Background())
	run := &shellRunState{
		command: command,
		ctx:     ctx,
		cancel:  cancel,
		entry:   e,
		running: true,
	}
	s.shellRun = run

	mgr := toolpkg.NewCommandJobManager(toolpkg.NearestLiveDir(s.info().WorkingDir))
	snap, err := mgr.Start(ctx, command, false, 0)
	if err != nil {
		s.finishShellRun(run, "failed", "", err.Error())
		return
	}
	if snap == nil {
		s.finishShellRun(run, "failed", "", "shell command did not start")
		return
	}
	run.jobID = snap.ID
	s.applyShellSnapshot(run, *snap)
	if snap.Status != toolpkg.CommandJobRunning {
		s.finishShellSnapshot(run, *snap)
		return
	}
	s.SetStatus("Shell command running · Esc cancels")
	// run and mgr are not reassigned after this point, so capturing them in
	// the closure is equivalent to the former `go s.pollShellRun(run, mgr)`
	// argument evaluation; safego.Go only adds panic recovery.
	safego.Go("tui2-shell-run-poll", func() { s.pollShellRun(run, mgr) })
}

func (s *Shell) pollShellRun(run *shellRunState, mgr *toolpkg.CommandJobManager) {
	for {
		snap, err := mgr.Wait(run.ctx, run.jobID, 150*time.Millisecond, 0, 0)
		if err == nil {
			s.ui(func() { s.applyShellSnapshot(run, snap) })
			if snap.Status != toolpkg.CommandJobRunning {
				s.ui(func() { s.finishShellSnapshot(run, snap) })
				return
			}
		} else if errors.Is(err, context.Canceled) {
			s.ui(func() { s.finishShellRun(run, "cancelled", "", "") })
			return
		} else {
			s.ui(func() { s.finishShellRun(run, "failed", "", err.Error()) })
			return
		}
		select {
		case <-run.ctx.Done():
			s.ui(func() { s.finishShellRun(run, "cancelled", "", "") })
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (s *Shell) applyShellSnapshot(run *shellRunState, snap toolpkg.CommandJobSnapshot) {
	if run == nil || run.entry == nil {
		return
	}
	e := run.entry
	e.ShellOutput = strings.Join(snap.Lines, "\n")
	if strings.TrimSpace(e.ShellOutput) == "" && strings.TrimSpace(snap.ErrText) != "" {
		e.ShellOutput = snap.ErrText
	}
	e.ShellStatus = shellStatusWord(snap.Status)
	if idx := s.entryIndex(e); idx >= 0 {
		s.list.Refresh(idx)
		s.list.ScrollToBottom()
	}
}

func (s *Shell) finishShellSnapshot(run *shellRunState, snap toolpkg.CommandJobSnapshot) {
	output := strings.Join(snap.Lines, "\n")
	if strings.TrimSpace(output) == "" && strings.TrimSpace(snap.ErrText) != "" {
		output = snap.ErrText
	}
	s.finishShellRun(run, shellStatusWord(snap.Status), output, snap.ErrText)
}

func (s *Shell) finishShellRun(run *shellRunState, status, output, errText string) {
	if run == nil {
		return
	}
	run.running = false
	if run.cancel != nil {
		run.cancel()
	}
	if run.entry != nil {
		run.entry.ShellStatus = status
		if output != "" {
			run.entry.ShellOutput = output
		} else if errText != "" && run.entry.ShellOutput == "" {
			run.entry.ShellOutput = errText
		}
		if idx := s.entryIndex(run.entry); idx >= 0 {
			s.list.Refresh(idx)
			s.list.ScrollToBottom()
		}
	}
	if s.shellRun == run {
		s.shellRun = nil
	}
	switch status {
	case "success":
		s.SetStatus("Shell command finished")
	case "cancelled":
		s.SetStatus("Shell command cancelled")
	default:
		s.SetStatus("Shell command failed")
	}
}

func (s *Shell) cancelShellRun() {
	if s == nil || s.shellRun == nil {
		return
	}
	run := s.shellRun
	if run.cancel != nil {
		run.cancel()
	}
	s.finishShellRun(run, "cancelled", run.entry.ShellOutput, "")
}

func shellStatusWord(status toolpkg.CommandJobStatus) string {
	switch status {
	case toolpkg.CommandJobCompleted:
		return "success"
	case toolpkg.CommandJobFailed:
		return "failed"
	case toolpkg.CommandJobCancelled:
		return "cancelled"
	case toolpkg.CommandJobTimedOut:
		return "timed_out"
	default:
		return "running"
	}
}
