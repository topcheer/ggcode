package tui

import (
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tool"
)

// newTestModelWithRefusalRules builds a Model whose agent holds the given
// rules of its session, as a resumed session does.
func newTestModelWithRefusalRules(t *testing.T, rules ...string) Model {
	t.Helper()
	m := newTestModel()
	m.agent = agent.NewAgent(nil, tool.NewRegistry(), "", 1)
	m.agent.SetWorkingDir(t.TempDir())
	held := make([]session.RefusalRule, 0, len(rules))
	for i, r := range rules {
		held = append(held, session.RefusalRule{ID: i + 1, Rule: r})
	}
	m.agent.AttachSessionRefusals("sess-test", held, nil)
	return m
}

// /refusals forget <n> is the user's surgical removal: one wrong rule out of
// many without ending the rest.
func TestRefusalsCommand_ForgetByIndex(t *testing.T) {
	m := newTestModelWithRefusalRules(t,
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
