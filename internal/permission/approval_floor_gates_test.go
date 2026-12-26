package permission

import (
	"encoding/json"
	"path/filepath"
	"testing"
)

// The floor a grant obeys (BlocksAutoApprove) must be as wide as the dialog
// Check opens: a write into a sensitive path (~/.ssh/authorized_keys,
// ~/.aws/credentials) and a command redirecting into one are gated there in
// supervised mode, so a learned or session-wide "always allow" must not answer
// them silently either. Ordinary writes and redirects stay off the floor.
func TestBlocksAutoApproveCoversSensitiveWriteAndRedirectGates(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	p := newTestConfigPolicy(t)
	gated := []struct {
		tool, input, what string
	}{
		{"write_file", `{"path":"~/.ssh/authorized_keys","content":"k"}`, "write_file into ~/.ssh/authorized_keys"},
		{"edit_file", `{"file_path":"~/.ssh/authorized_keys","old_string":"a","new_string":"b"}`, "edit_file of ~/.ssh/authorized_keys"},
		{"multi_file_write", `{"files":[{"path":"~/.aws/credentials","content":"x"}]}`, "multi_file_write into ~/.aws/credentials"},
		{"write_file", `{"path":"` + filepath.Join(home, ".aws", "credentials") + `","content":"x"}`, "an absolute sensitive path"},
		{"run_command", `{"command":"echo x >> ~/.ssh/authorized_keys"}`, "redirect into ~/.ssh/authorized_keys"},
		// Caught by the redirect gate alone (the dangerous detector lets these
		// through), so the pin depends on that gate.
		{"run_command", `{"command":"echo hi > ~/.aws/config"}`, "redirect into ~/.aws/config"},
		{"run_command", `{"command":"date >> ~/.docker/config.json"}`, "redirect into ~/.docker/config.json"},
		{"run_command", `{"command":"echo x >> ~/.npmrc"}`, "redirect into ~/.npmrc"},
	}
	for _, g := range gated {
		if !p.BlocksAutoApprove(g.tool, json.RawMessage(g.input)) {
			t.Errorf("%s: must block auto-approval (Check asks for it)", g.what)
		}
	}
	ordinary := []struct{ tool, input string }{
		{"write_file", `{"path":"src/main.go","content":"x"}`},
		{"edit_file", `{"file_path":"README.md","old_string":"a","new_string":"b"}`},
		{"multi_file_write", `{"files":[{"path":"docs/a.md","content":"x"}]}`},
		{"run_command", `{"command":"echo x >> out.log"}`},
		{"read_file", `{"path":"~/.ssh/authorized_keys"}`},
	}
	for _, o := range ordinary {
		if p.BlocksAutoApprove(o.tool, json.RawMessage(o.input)) {
			t.Errorf("%s %s: not on the floor, want auto-approvable", o.tool, o.input)
		}
	}
}

// Check and the floor agree on the gated calls: everything Check asks about
// for these tools is on the floor, so no grant can skip the dialog.
func TestBlocksAutoApproveMatchesCheckGates(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	p := newTestConfigPolicy(t)
	cases := []struct{ tool, input string }{
		{"write_file", `{"path":"~/.ssh/authorized_keys","content":"k"}`},
		{"edit_file", `{"file_path":"~/.bashrc","old_string":"a","new_string":"b"}`},
		{"multi_file_write", `{"files":[{"path":"~/.aws/credentials","content":"x"}]}`},
		{"run_command", `{"command":"echo hi > ~/.aws/config"}`},
	}
	for _, c := range cases {
		d, err := p.Check(c.tool, json.RawMessage(c.input))
		if err != nil || d != Ask {
			t.Fatalf("precondition: Check(%s %s) = %v (%v), want ask", c.tool, c.input, d, err)
		}
		if !p.BlocksAutoApprove(c.tool, json.RawMessage(c.input)) {
			t.Errorf("Check asks for %s %s but the floor lets a grant approve it", c.tool, c.input)
		}
	}
}
