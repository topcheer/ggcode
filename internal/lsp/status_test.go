package lsp

import (
	"os/exec"
	"testing"
)

// TestLiveServersReportsManagerStates pins the read-only snapshot the TUI's
// /lsp panel reads (S5#12): a session whose client is not up yet is
// "connecting", one whose project-ready signal fired is "ready" with the
// process id, one whose transport broke is "failed", and sessions of another
// workspace or already closed are left out. The result is sorted by language.
func TestLiveServersReportsManagerStates(t *testing.T) {
	ws := t.TempDir()
	other := t.TempDir()
	ready := make(chan struct{})
	close(ready)
	m := &sessionManager{sessions: map[string]*sessionClient{
		other + "\x00gopls": {workspace: other, resolved: ResolvedServer{LanguageID: "go", Binary: "gopls"}},
		ws + "\x00closed":   {workspace: ws, resolved: ResolvedServer{LanguageID: "lua", Binary: "lua-language-server"}, closed: true},
		ws + "\x00connecting": {
			workspace: ws, resolved: ResolvedServer{LanguageID: "typescript", Binary: "typescript-language-server"},
			readySignal: make(chan struct{}),
		},
		ws + "\x00ready": {
			workspace: ws, resolved: ResolvedServer{LanguageID: "go", Binary: "/usr/local/bin/gopls"},
			readySignal: ready,
			client:      &stdioClient{cmd: exec.Command("gopls")},
		},
		ws + "\x00failed": {
			workspace: ws, resolved: ResolvedServer{LanguageID: "rust", Binary: "rust-analyzer"},
			readySignal: ready,
			client:      &stdioClient{failed: true},
		},
	}}
	got := m.liveServers(ws)
	want := []LiveServer{
		{LanguageID: "go", Binary: "/usr/local/bin/gopls", State: LiveReady},
		{LanguageID: "rust", Binary: "rust-analyzer", State: LiveFailed},
		{LanguageID: "typescript", Binary: "typescript-language-server", State: LiveConnecting},
	}
	if len(got) != len(want) {
		t.Fatalf("liveServers = %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("liveServers[%d] = %+v, want %+v", i, got[i], want[i])
		}
	}
	if live := m.liveServers(""); live != nil {
		t.Errorf("liveServers(\"\") = %+v, want nil", live)
	}
	if live := m.liveServers(t.TempDir()); len(live) != 0 {
		t.Errorf("liveServers of an idle workspace = %+v, want none", live)
	}
}
