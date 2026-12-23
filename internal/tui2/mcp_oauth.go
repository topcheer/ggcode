package tui2

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
)

// MCP OAuth login flow states (Shell.mcpOAuth[name].state).
const (
	mcpOAuthWaiting    = "waiting"    // the host is waiting for the user (its prompt may still be on the way)
	mcpOAuthAuthorized = "authorized" // token stored; the host is reconnecting
	mcpOAuthExpired    = "expired"    // the device code / poll window expired
	mcpOAuthFailed     = "failed"     // denied, or any other host-mapped failure
)

// mcpOAuthFlow is one login the /mcp panel started. The login goroutine's
// callbacks (prompt, result) hop through s.ui; every other access happens on
// the UI goroutine, so the busy guard is a plain map lookup.
type mcpOAuthFlow struct {
	cancel    context.CancelFunc
	state     string
	prompt    MCPOAuthPrompt
	errText   string // host-mapped failure text, redacted for display
	startedAt time.Time
	promptAt  time.Time // when the current prompt arrived; ExpiresIn counts from here
	copied    string    // user code already auto-copied (a repeated prompt must not copy again)
}

// mcpOAuthDur renders a duration for the waiting line: "12s", "4m48s", "1h02m".
func mcpOAuthDur(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	default:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	}
}

// mcpOAuthWaitingLine is the "waiting for authorization..." line with the
// elapsed time and, when the host said how long the code stays valid, the
// time left. It is part of the Poll signature so the countdown stays live.
func (s *Shell) mcpOAuthWaitingLine(fl *mcpOAuthFlow) string {
	if fl == nil {
		return ""
	}
	elapsed := mcpOAuthDur(time.Since(fl.startedAt))
	if fl.prompt.ExpiresIn > 0 && !fl.promptAt.IsZero() {
		left := fl.prompt.ExpiresIn - time.Since(fl.promptAt)
		if left < 0 {
			left = 0
		}
		return fmt.Sprintf(s.trUI("waiting for authorization... (%s elapsed, %s left)"), elapsed, mcpOAuthDur(left))
	}
	return fmt.Sprintf(s.trUI("waiting for authorization... (%s elapsed)"), elapsed)
}

// mcpOAuthSignature is what the Poll ticker compares to decide that a flow's
// displayed state changed: state, prompt, failure text and the live waiting
// line, over the servers in a stable order.
func (s *Shell) mcpOAuthSignature() string {
	if len(s.mcpOAuth) == 0 {
		return ""
	}
	names := make([]string, 0, len(s.mcpOAuth))
	for name := range s.mcpOAuth {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, name := range names {
		fl := s.mcpOAuth[name]
		openErr := ""
		if fl.prompt.OpenErr != nil {
			openErr = fl.prompt.OpenErr.Error()
		}
		fmt.Fprintf(&b, "%s\x1f%s\x1f%s\x1f%s\x1f%s\x1f%s\x1f%s\x1e", name, fl.state, fl.prompt.VerifyURL, fl.prompt.UserCode, fl.prompt.Note, openErr, fl.errText)
		if fl.state == mcpOAuthWaiting {
			b.WriteString(s.mcpOAuthWaitingLine(fl))
		}
		b.WriteString("\n")
	}
	return b.String()
}

// mcpOAuthPoll reports whether a flow's displayed state changed since the
// last call; the /mcp Poll ticker refreshes the panel then.
func (s *Shell) mcpOAuthPoll() bool {
	sig := s.mcpOAuthSignature()
	if sig == s.mcpOAuthSig {
		return false
	}
	s.mcpOAuthSig = sig
	return true
}
