package agent

import (
	"encoding/json"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/topcheer/ggcode/internal/audit"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/tool"
	"github.com/topcheer/ggcode/internal/toolreplay"
)

const auditLedgerEnv = "GGCODE_AUDIT_LEDGER"

const auditErrMax = 300

type auditLedgerState struct {
	mu     sync.Mutex
	ledger *audit.Ledger
	path   string
}

func newAuditLedgerState() *auditLedgerState {
	path := strings.TrimSpace(os.Getenv(auditLedgerEnv))
	if path == "" {
		return &auditLedgerState{}
	}
	lg, err := audit.Open(path, "")
	if err != nil {
		debug.Log("agent", "[audit-ledger] disabled, open failed: %v", err)
		return &auditLedgerState{}
	}
	debug.Log("agent", "[audit-ledger] enabled, ledger file: %s", path)
	return &auditLedgerState{ledger: lg, path: path}
}

func (a *Agent) auditToolResult(name string, args json.RawMessage, status, errMsg string, dur time.Duration, invariantID ...string) {
	st := a.auditLedger
	if st == nil || st.ledger == nil {
		return
	}
	if errMsg != "" && len(errMsg) > auditErrMax {
		errMsg = errMsg[:auditErrMax]
	}
	ev := audit.Event{
		Tool:       name,
		Status:     status,
		InputHash:  toolreplay.HashInput(args),
		DurationMS: dur.Milliseconds(),
		Err:        errMsg,
	}
	if len(invariantID) > 0 {
		ev.InvariantID = invariantID[0]
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	// The pending rationale is read under the ledger lock: concurrent batch
	// calls set it from their own goroutines (setPendingAuditRationale).
	if a != nil && a.pendingAuditRationale != "" {
		ev.Rationale = a.pendingAuditRationale
		a.pendingAuditRationale = ""
	}
	if a != nil {
		ev.Session = a.SessionID()
	}
	if _, err := st.ledger.Append(ev); err != nil {
		debug.Log("agent", "[audit-ledger] append failed for %s: %v", name, err)
	}
}

// setPendingAuditRationale records the rationale the model attached to a call
// for its next audit event, under the ledger lock: the calls of one batch
// execute on their own goroutines (batch_concurrency.go).
func (a *Agent) setPendingAuditRationale(rationale string) {
	if st := a.auditLedger; st != nil {
		st.mu.Lock()
		defer st.mu.Unlock()
	}
	a.pendingAuditRationale = rationale
}

func (a *Agent) auditToolExecution(name string, args json.RawMessage, result tool.Result, err error, dur time.Duration) {
	switch {
	case err != nil:
		a.auditToolResult(name, args, audit.StatusError, err.Error(), dur)
	case result.IsError:
		a.auditToolResult(name, args, audit.StatusError, result.Content, dur)
	default:
		a.auditToolResult(name, args, audit.StatusOK, "", dur)
	}
}
