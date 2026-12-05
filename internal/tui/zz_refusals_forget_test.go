package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/tool"
)

// /refusals forget <n> is the user-only surgical removal the 2026-12-01
// poisoning needed: one wrong entry out of 25 without clearing the rest.

func jsonString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// /refusals forget <n> is the user-only surgical removal the 2026-12-01
// poisoning needed: one wrong entry out of 25 without clearing the rest.
func TestRefusalsCommand_ForgetByIndex(t *testing.T) {
	m := newTestModelWithRefusalLedger(t,
		"do not delete v1.3.299's submission",
		"don't touch internal/auth/core.go",
	)
	defer m.agent.Close()

	m.handleRefusalsCommand([]string{"/refusals", "forget", "1"})
	if got := lastSystemText(t, &m); !strings.Contains(got, `Forgot refusal #1: "do not delete v1.3.299's submission"`) {
		t.Fatalf("expected forget confirmation, got: %q", got)
	}

	m.handleRefusalsCommand([]string{"/refusals", "forget", "7"})
	if got := lastSystemText(t, &m); !strings.Contains(got, "No refusal #7") {
		t.Fatalf("out-of-range index must be reported, got: %q", got)
	}

	m.handleRefusalsCommand([]string{"/refusals", "forget", "abc"})
	if got := lastSystemText(t, &m); !strings.Contains(got, "Usage: /refusals forget <n>") {
		t.Fatalf("non-numeric index must print usage, got: %q", got)
	}

	m.handleRefusalsCommand([]string{"/refusals"})
	if got := lastSystemText(t, &m); !strings.Contains(got, "internal/auth/core.go") || strings.Contains(got, "v1.3.299") {
		t.Fatalf("listing after forget is wrong, got: %q", got)
	}
	if !strings.Contains(lastSystemText(t, &m), "/refusals forget <n>") {
		t.Fatalf("listing must advertise forget, got: %q", lastSystemText(t, &m))
	}
}

func TestRefusalsCommand_ForgetWithoutAgent(t *testing.T) {
	m := newTestModel()
	m.agent = nil
	m.handleRefusalsCommand([]string{"/refusals", "forget", "1"})
	if got := lastSystemText(t, &m); !strings.Contains(got, "No agent session yet") {
		t.Fatalf("expected no-session notice, got: %q", got)
	}
}

// newTestModelWithRefusalLedger builds a Model whose agent loaded the given
// persisted refusals from disk (the ledger is read at construction).

// NewAgent's third parameter is the system prompt; the ledger is
// per working directory and is (re)loaded by SetWorkingDir.

// newTestModelWithRefusalLedger builds a Model whose agent loaded the given
// persisted refusals from disk (the ledger is read at construction).

// NewAgent's third parameter is the system prompt; the ledger is
// per working directory and is (re)loaded by SetWorkingDir.

// newTestModelWithRefusalLedger builds a Model whose agent loaded the given
// persisted refusals from disk (the ledger is read at construction).
func newTestModelWithRefusalLedger(t *testing.T, excerpts ...string) Model {
	t.Helper()
	dir := t.TempDir()
	if len(excerpts) > 0 {
		var b strings.Builder
		b.WriteString(`{"entries":[`)
		now := time.Now().Unix()
		for i, ex := range excerpts {
			if i > 0 {
				b.WriteString(",")
			}
			b.WriteString(`{"excerpt":` + jsonString(ex) + `,"source":"nl","kind":"user-direct","ts":` + itoa(now) + `}`)
		}
		b.WriteString(`]}`)
		if err := os.MkdirAll(filepath.Join(dir, ".ggcode"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".ggcode", "refusals.json"), []byte(b.String()), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m := newTestModel()
	m.agent = agent.NewAgent(nil, tool.NewRegistry(), "", 1)
	// NewAgent's third parameter is the system prompt; the ledger is
	// per working directory and is (re)loaded by SetWorkingDir.
	m.agent.SetWorkingDir(dir)
	return m
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}
