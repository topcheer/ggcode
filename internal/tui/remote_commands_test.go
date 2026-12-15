package tui

import (
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/agent"
	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/lanchat"
	"github.com/topcheer/ggcode/internal/session"
	"github.com/topcheer/ggcode/internal/tool"
)

func TestSetLanIdentityDefaultsTeamFromWorkspace(t *testing.T) {
	hub := lanchat.NewHub("node-t", "tui", "http://localhost:0", "", lanchat.NewStore(t.TempDir()), lanchat.WorkspaceMeta{Workspace: "/ws/alpha"})
	m := NewModel(nil, nil)
	m.lanChatHub = hub
	d := tuiSlashDeps{m: &m}

	// No team argument: team falls back to the workspace-derived default.
	msg, err := d.SetLanIdentity("carol", "devops", "")
	if err != nil {
		t.Fatalf("SetLanIdentity: %v", err)
	}
	if !strings.Contains(msg, "team: alpha") {
		t.Errorf("response %q should mention workspace default team 'alpha'", msg)
	}
	if got := hub.Team(); got != "alpha" {
		t.Errorf("hub team = %q, want 'alpha'", got)
	}

	// Explicit team is respected.
	if _, err := d.SetLanIdentity("carol", "devops", "sre"); err != nil {
		t.Fatalf("SetLanIdentity: %v", err)
	}
	if got := hub.Team(); got != "sre" {
		t.Errorf("hub team = %q, want 'sre'", got)
	}
}

func TestExecuteRemoteSlashCommandProviderSummary(t *testing.T) {
	m := NewModel(nil, nil)
	m.SetConfig(config.DefaultConfig())

	resp, handled := m.ExecuteRemoteSlashCommand("/provider")
	if !handled {
		t.Fatal("expected /provider to be handled")
	}
	if !strings.Contains(resp, "Available vendors") && !strings.Contains(resp, "可用供应商") {
		t.Fatalf("expected provider summary in response, got %q", resp)
	}
}

func TestExecuteRemoteSlashCommandModelSummary(t *testing.T) {
	m := NewModel(nil, nil)
	m.SetConfig(config.DefaultConfig())

	resp, handled := m.ExecuteRemoteSlashCommand("/model")
	if !handled {
		t.Fatal("expected /model to be handled")
	}
	if !strings.Contains(resp, "Available models") && !strings.Contains(resp, "可用模型") {
		t.Fatalf("expected model summary in response, got %q", resp)
	}
}

func TestExecuteRemoteSlashCommand_Unknown(t *testing.T) {
	m := NewModel(nil, nil)
	m.SetConfig(config.DefaultConfig())

	resp, handled := m.ExecuteRemoteSlashCommand("/foobar")
	if !handled {
		t.Fatal("expected unknown command to be handled (return error message)")
	}
	if !strings.Contains(resp, "Unknown command") && !strings.Contains(resp, "未知") {
		t.Fatalf("expected unknown command error, got %q", resp)
	}
	if !strings.Contains(resp, "/help") {
		t.Fatalf("expected /help hint, got %q", resp)
	}
}

func TestExecuteRemoteSlashCommand_NickWithoutHub(t *testing.T) {
	m := NewModel(nil, nil)
	m.SetConfig(config.DefaultConfig())

	resp, handled := m.ExecuteRemoteSlashCommand("/nick alice@dev@ggcode")
	if !handled {
		t.Fatal("expected /nick to be handled by the registry")
	}
	if strings.Contains(resp, "Unknown command") {
		t.Fatalf("/nick fell through to unknown: %q", resp)
	}
	if !strings.Contains(resp, "not available") {
		t.Fatalf("expected not-available hint without hub, got %q", resp)
	}
}

// The remote command path (mobile tunnel / webui) reuses the IM slash registry,
// so /refusals must drive the live agent's ledger there too.
func TestExecuteRemoteSlashCommand_Refusals(t *testing.T) {
	t.Run("without agent", func(t *testing.T) {
		m := NewModel(nil, nil)
		m.SetConfig(config.DefaultConfig())
		if resp, handled := m.ExecuteRemoteSlashCommand("/refusals"); !handled || resp != "Agent not initialized." {
			t.Fatalf("list: handled=%v resp=%q", handled, resp)
		}
		for _, cmd := range []string{"/refusals forget 1", "/refusals clear"} {
			if resp, handled := m.ExecuteRemoteSlashCommand(cmd); !handled || !strings.Contains(resp, "refusals failed") {
				t.Fatalf("%s: handled=%v resp=%q", cmd, handled, resp)
			}
		}
	})
	t.Run("forget ends the entry and stores that", func(t *testing.T) {
		store, err := session.NewJSONLStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		ses := session.NewSession("v", "e", "m")
		if err := store.Save(ses); err != nil {
			t.Fatal(err)
		}

		m := NewModel(nil, nil)
		m.SetConfig(config.DefaultConfig())
		m.agent = agent.NewAgent(nil, tool.NewRegistry(), "", 1)
		m.agent.SetWorkingDir(t.TempDir())
		for _, ev := range []session.RefusalEvent{
			{ID: 1, Rule: "don't touch internal/auth/core.go"},
			{ID: 2, Rule: "never run rm -rf"},
		} {
			if err := store.AppendRefusalEvent(ses.ID, ev); err != nil {
				t.Fatal(err)
			}
		}
		loaded, err := store.Load(ses.ID)
		if err != nil {
			t.Fatal(err)
		}
		m.agent.AttachSessionRefusals(ses.ID, loaded.Refusals, store)

		resp, handled := m.ExecuteRemoteSlashCommand("/refusals forget 1")
		if !handled || !strings.Contains(resp, "Forgot refusal #1") || !strings.Contains(resp, "core.go") {
			t.Fatalf("forget: handled=%v resp=%q", handled, resp)
		}
		if s := m.agent.RefusalSummary(); strings.Contains(s, "core.go") || !strings.Contains(s, "rm -rf") {
			t.Fatalf("entry #1 not dropped: %q", s)
		}
		after, err := store.Load(ses.ID)
		if err != nil || len(after.Refusals) != 1 || after.Refusals[0].Rule != "never run rm -rf" {
			t.Fatalf("forget not stored with the session: %v %+v", err, after)
		}

		if resp, handled := m.ExecuteRemoteSlashCommand("/refusals clear"); !handled || !strings.Contains(resp, "cleared") {
			t.Fatalf("clear: handled=%v resp=%q", handled, resp)
		}
		if s := m.agent.RefusalSummary(); !strings.Contains(s, "No refusal rules in this session") {
			t.Fatalf("clear left entries behind: %q", s)
		}
	})
}
