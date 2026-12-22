package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/session"
)

// pickResumeSessionPlain is the line-oriented --resume-picker for terminals
// without a screen frontend (TERM=dumb, --plain): the same grouped list the
// Bubble Tea picker shows, printed once, chosen by number (tui2-retirement
// Phase 0 B3, S6#87). Enter or q starts a new session.
func pickResumeSessionPlain(store session.Store, currentWorkspace string, in *bufio.Reader, out io.Writer) (string, error) {
	sessions, err := store.List()
	if err != nil {
		return "", fmt.Errorf("listing sessions: %w", err)
	}
	storeDir, _ := session.DefaultDir()
	sessions = filterLockedSessions(sessions, storeDir)
	current, others := groupResumePickerSessions(sessions, currentWorkspace)
	if len(current) == 0 && len(others) == 0 {
		return "", nil
	}

	var entries []plainResumeEntry
	add := func(title string, group []*session.Session) {
		if len(group) == 0 {
			return
		}
		fmt.Fprintf(out, "\n%s (%d):\n", title, len(group))
		for _, ses := range group {
			e := plainResumeEntry{label: plainResumePickerLine(ses, currentWorkspace), session: ses}
			entries = append(entries, e)
			fmt.Fprintf(out, "%3d. %s\n", len(entries), e.label)
		}
	}
	add("Current workspace", current)
	add("Other workspaces", others)

	fmt.Fprintln(out, "")
	return plainResumePickerAsk(entries, in, out)
}

// plainResumePickerAsk reads the choice until it is a listed number or the
// empty line / q that means "start a new session".
func plainResumePickerAsk(entries []plainResumeEntry, in *bufio.Reader, out io.Writer) (string, error) {
	for {
		line, err := plainOnboardRead(in, out, "Resume which session? [number] (Enter starts a new session)", "")
		if err != nil {
			// q and a closed stdin both mean "start a new session": the
			// prompt promises that Enter does, and EOF is Enter without a
			// terminal (review note).
			if err == plainOnboardCancelled || errors.Is(err, io.EOF) {
				return "", nil
			}
			return "", err
		}
		if line == "" {
			return "", nil
		}
		n, err := strconv.Atoi(line)
		if err != nil || n < 1 || n > len(entries) {
			fmt.Fprintf(out, "Enter a number between 1 and %d.\n", len(entries))
			continue
		}
		return strings.TrimSpace(entries[n-1].session.ID), nil
	}
}

// plainResumeEntry is one listed session.
type plainResumeEntry struct {
	label   string
	session *session.Session
}

// plainResumePickerLine is one session on one line: title, id, time and,
// when it differs, the workspace.
func plainResumePickerLine(ses *session.Session, currentWorkspace string) string {
	title := strings.TrimSpace(ses.Title)
	if title == "" {
		title = "Untitled session"
	}
	meta := []string{ses.ID}
	if !ses.UpdatedAt.IsZero() {
		meta = append(meta, ses.UpdatedAt.Local().Format(time.DateTime))
	}
	currentLabel := compactWorkspaceLabel(currentWorkspace)
	if workspace := compactWorkspaceLabel(ses.Workspace); workspace != "" && workspace != currentLabel {
		meta = append(meta, workspace)
	}
	return title + "  " + strings.Join(meta, " | ")
}
