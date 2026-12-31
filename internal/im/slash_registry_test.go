package im

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

type stubDeps struct {
	cost      string
	usage     string
	mode      string
	tools     string
	files     string
	diff      string
	switched  string
	switchErr error
	refusals  string
	forgot    []int
	cleared   int
}

func (s *stubDeps) SessionCostSummary() (string, error)  { return s.cost, nil }
func (s *stubDeps) SessionUsageSummary() (string, error) { return s.usage, nil }
func (s *stubDeps) CurrentMode() string                  { return s.mode }
func (s *stubDeps) SwitchMode(name string) error {
	if s.switchErr != nil {
		return s.switchErr
	}
	s.switched = name
	return nil
}
func (s *stubDeps) ToolList() (string, error)             { return s.tools, nil }
func (s *stubDeps) ModifiedFiles() (string, error)        { return s.files, nil }
func (s *stubDeps) GitDiff(args []string) (string, error) { return s.diff, nil }
func (s *stubDeps) RefusalSummary() (string, error)       { return s.refusals, nil }
func (s *stubDeps) ForgetRefusal(n int) (string, error) {
	s.forgot = append(s.forgot, n)
	return fmt.Sprintf("forgot %d", n), nil
}
func (s *stubDeps) ClearRefusals() (string, error) {
	s.cleared++
	return "cleared", nil
}

var _ SlashDeps = (*stubDeps)(nil)

func TestExecuteRegistrySlashCommand_Dispatch(t *testing.T) {
	d := &stubDeps{cost: "cost-text", usage: "usage-text", tools: "tools-text", files: "files-text", diff: "diff-text"}
	cases := map[string]string{
		"/cost":  "cost-text",
		"/usage": "usage-text",
		"/tools": "tools-text",
		"/files": "files-text",
		"/diff":  "diff-text",
	}
	for cmd, want := range cases {
		resp, handled := ExecuteRegistrySlashCommand(d, cmd)
		if !handled || resp != want {
			t.Fatalf("%s: handled=%v resp=%q want=%q", cmd, handled, resp, want)
		}
	}

	if resp, handled := ExecuteRegistrySlashCommand(d, "/COST"); !handled || resp != "cost-text" {
		t.Fatalf("case-insensitive: handled=%v resp=%q", handled, resp)
	}
}

func TestExecuteRegistrySlashCommand_Mode(t *testing.T) {
	d := &stubDeps{mode: "supervised"}

	resp, handled := ExecuteRegistrySlashCommand(d, "/mode")
	if !handled || resp != "Current permission mode: supervised" {
		t.Fatalf("show: handled=%v resp=%q", handled, resp)
	}

	resp, handled = ExecuteRegistrySlashCommand(d, "/mode bypass")
	if !handled || d.switched != "bypass" || !strings.Contains(resp, "bypass") {
		t.Fatalf("switch: handled=%v switched=%q resp=%q", handled, d.switched, resp)
	}

	resp, handled = ExecuteRegistrySlashCommand(d, "/mode autoo")
	if !handled || !strings.Contains(resp, "unknown mode") || d.switched != "bypass" {
		t.Fatalf("invalid: handled=%v resp=%q switched=%q", handled, resp, d.switched)
	}
}

func TestExecuteRegistrySlashCommand_InteractiveHint(t *testing.T) {
	for _, name := range []string{"/stats", "/status", "/edit", "/copy", "/context"} {
		resp, handled := ExecuteRegistrySlashCommand(&stubDeps{}, name)
		if !handled || !strings.Contains(resp, "TUI") {
			t.Fatalf("%s: handled=%v resp=%q", name, handled, resp)
		}
	}
}

// /quit and /exit close the terminal UI: over IM they are refused with the
// interactive wording (and listed in the TUI-only help summary) instead of
// answering "Unknown command" (audit follow-up 16).
func TestExecuteRegistrySlashCommand_QuitIsInteractive(t *testing.T) {
	for _, name := range []string{"/quit", "/exit", "/QUIT"} {
		resp, handled := ExecuteRegistrySlashCommand(&stubDeps{}, name)
		if !handled || !strings.Contains(resp, "interactive TUI command") || strings.Contains(resp, "Unknown command") {
			t.Fatalf("%s: handled=%v resp=%q", name, handled, resp)
		}
	}
	if help := strings.Join(IMSlashHelpLines(), "\n"); !strings.Contains(help, "TUI-only (not available over IM): /stats /status /edit /copy /context /quit /exit") {
		t.Fatalf("the TUI-only help summary must name /quit and /exit: %q", help)
	}
}

func TestExecuteRegistrySlashCommand_FallThrough(t *testing.T) {
	for _, text := range []string{"/restart", "/provider glm", "/help", "hello", "", "$ ls"} {
		if _, handled := ExecuteRegistrySlashCommand(&stubDeps{}, text); handled {
			t.Fatalf("%q must fall through", text)
		}
	}
}

func TestExecuteRegistrySlashCommand_HandlerError(t *testing.T) {
	d := &stubDeps{switchErr: errors.New("no agent")}
	resp, handled := ExecuteRegistrySlashCommand(d, "/mode auto")
	if !handled || !strings.Contains(resp, "failed") {
		t.Fatalf("error surface: handled=%v resp=%q", handled, resp)
	}
}

func TestIMSlashHelpLines_TUISummary(t *testing.T) {
	help := strings.Join(IMSlashHelpLines(), "\n")
	if !strings.Contains(help, "TUI-only") {
		t.Fatalf("interactive commands must collapse into a TUI-only summary line: %q", help)
	}
}

type lanIdentityDeps struct {
	stubDeps
	setNick, setRole, setTeam string
}

func (d *lanIdentityDeps) SetLanIdentity(nick, role, team string) (string, error) {
	if nick == "" {
		return "Current: existing (role: dev, team: ggcode)", nil
	}
	d.setNick, d.setRole, d.setTeam = nick, role, team
	return "Set: " + nick, nil
}

func TestExecuteRegistrySlashCommand_Nick(t *testing.T) {
	t.Run("capability absent falls to precise error", func(t *testing.T) {
		d := &stubDeps{}
		resp, handled := ExecuteRegistrySlashCommand(d, "/nick bob")
		if !handled {
			t.Fatal("/nick must be handled (registered)")
		}
		if !strings.Contains(resp, "not available") {
			t.Fatalf("expected unavailable hint, got %q", resp)
		}
	})
	t.Run("no args shows current identity", func(t *testing.T) {
		d := &lanIdentityDeps{}
		resp, handled := ExecuteRegistrySlashCommand(d, "/nick")
		if !handled || !strings.Contains(resp, "Current:") {
			t.Fatalf("handled=%v resp=%q", handled, resp)
		}
	})
	t.Run("sets parsed nick role team", func(t *testing.T) {
		d := &lanIdentityDeps{}
		resp, handled := ExecuteRegistrySlashCommand(d, "/nick alice@reviewer@ggcode")
		if !handled || !strings.Contains(resp, "alice") {
			t.Fatalf("handled=%v resp=%q", handled, resp)
		}
		if d.setNick != "alice" || d.setRole != "reviewer" || d.setTeam != "ggcode" {
			t.Fatalf("identity not applied: %+v", d)
		}
	})
}

func (d *stubDeps) EtunnelControl(args []string) (string, error) {
	return "et:" + strings.Join(args, " "), nil
}

// #5376-im-et: /et must be registered for IM inbound and forward args.
func TestRegistryEtCommand(t *testing.T) {
	out, ok := ExecuteRegistrySlashCommand((*stubDeps)(nil), "/et show")
	if !ok || out != "et:show" {
		t.Fatalf("et dispatch: %q ok=%v", out, ok)
	}
	if out, err := (*stubDeps)(nil).EtunnelControl(nil); err != nil || out != "et:" {
		t.Fatalf("bare /et should forward empty args: %q %v", out, err)
	}
}

// IM inbound /refusals: same subcommands as the TUI command.
func TestExecuteRegistrySlashCommand_Refusals(t *testing.T) {
	t.Run("bare lists, case-insensitive", func(t *testing.T) {
		d := &stubDeps{refusals: "summary-text"}
		for _, cmd := range []string{"/refusals", "/REFUSALS"} {
			resp, handled := ExecuteRegistrySlashCommand(d, cmd)
			if !handled || resp != "summary-text" {
				t.Fatalf("%s: handled=%v resp=%q", cmd, handled, resp)
			}
		}
	})
	t.Run("forget and aliases pass the parsed index", func(t *testing.T) {
		d := &stubDeps{}
		for _, cmd := range []string{"/refusals forget 2", "/REFUSALS FORGET 3", "/refusals remove 1", "/refusals delete 4", "/refusals rm 5"} {
			resp, handled := ExecuteRegistrySlashCommand(d, cmd)
			if !handled || !strings.HasPrefix(resp, "forgot ") {
				t.Fatalf("%s: handled=%v resp=%q", cmd, handled, resp)
			}
		}
		if fmt.Sprint(d.forgot) != "[2 3 1 4 5]" || d.cleared != 0 {
			t.Fatalf("forget indices not applied as parsed: forgot=%v cleared=%d", d.forgot, d.cleared)
		}
	})
	t.Run("clear wipes once", func(t *testing.T) {
		d := &stubDeps{}
		resp, handled := ExecuteRegistrySlashCommand(d, "/refusals CLEAR")
		if !handled || resp != "cleared" || d.cleared != 1 {
			t.Fatalf("handled=%v resp=%q cleared=%d", handled, resp, d.cleared)
		}
	})
	t.Run("usage errors never reach the ledger", func(t *testing.T) {
		d := &stubDeps{}
		cases := map[string]string{
			"/refusals forget":     "usage: /refusals forget <n>",
			"/refusals forget abc": "must be a number",
			"/refusals bogus":      "unknown subcommand \"bogus\"",
		}
		for cmd, want := range cases {
			resp, handled := ExecuteRegistrySlashCommand(d, cmd)
			if !handled || !strings.Contains(resp, want) || !strings.Contains(resp, "refusals failed") {
				t.Fatalf("%s: handled=%v resp=%q want %q", cmd, handled, resp, want)
			}
		}
		if len(d.forgot) != 0 || d.cleared != 0 {
			t.Fatalf("invalid input must not mutate the ledger: forgot=%v cleared=%d", d.forgot, d.cleared)
		}
	})
	t.Run("listed in IM help", func(t *testing.T) {
		if help := strings.Join(IMSlashHelpLines(), "\n"); !strings.Contains(help, "/refusals [forget <n> | clear]") {
			t.Fatalf("/help must advertise /refusals: %q", help)
		}
	})
}
