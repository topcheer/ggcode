package tui2

import (
	"os"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/go-opentui/opentui"
)

// "/debug export <category>" writes only that category's ring entries, while
// "/debug export" keeps every category (audit follow-up 5: the argument used
// to be ignored and the viewer opened instead).
func TestDebugSlashExportFiltersByCategory(t *testing.T) {
	debug.Log("agent", "export probe agent-line marker")
	debug.Log("provider", "export probe provider-line marker")

	path, n, err := writeDebugExport(t.TempDir(), "agent")
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if n == 0 || !strings.Contains(text, "export probe agent-line marker") {
		t.Fatalf("agent export must carry the agent line:\n%s", text)
	}
	if strings.Contains(text, "export probe provider-line marker") || !strings.Contains(path, "-agent.log") {
		t.Fatalf("agent export must leave the provider line out and name the category: %s\n%s", path, text)
	}
	all, n, err := writeDebugExport(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	data, err = os.ReadFile(all)
	if err != nil {
		t.Fatal(err)
	}
	if n == 0 || !strings.Contains(string(data), "export probe agent-line marker") || !strings.Contains(string(data), "export probe provider-line marker") {
		t.Fatalf("a category-less export must carry both lines:\n%s", data)
	}
	if p, n, err := writeDebugExport(t.TempDir(), "no-such-category-xyz"); p != "" || n != 0 || err != nil {
		t.Fatalf("an empty export must return no path: %q, %d, %v", p, n, err)
	}

	// Through the composer: the result row names the file and the category.
	sim := newSim(t, 110, 32)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	sh := New(Options{App: app, SessionName: "debug-export", Backend: &fakeBackend{}})
	startRun(t, app)
	waitText(t, app, sim, "Ask a question")
	typeAndEnter(sim, "/debug export agent")
	waitForUI(t, app, "/debug export agent reports its file", func() bool {
		if len(sh.entries) == 0 {
			return false
		}
		last := sh.entries[len(sh.entries)-1]
		if last.Kind != EntrySystem || !strings.HasPrefix(last.Text, "Exported ") || !strings.Contains(last.Text, "(agent) to: ") {
			return false
		}
		p := last.Text[strings.LastIndex(last.Text, "to: ")+4:]
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read the exported file: %v", err)
		}
		return strings.Contains(string(data), "export probe agent-line marker") && !strings.Contains(string(data), "export probe provider-line marker")
	})
	// "/debug export" (no category) exports everything; "/debug" still opens
	// the viewer rather than writing a file.
	typeAndEnter(sim, "/debug export")
	waitForUI(t, app, "/debug export names every category", func() bool {
		if len(sh.entries) == 0 {
			return false
		}
		last := sh.entries[len(sh.entries)-1]
		return last.Kind == EntrySystem && strings.Contains(last.Text, "("+sh.trUI("all categories")+") to: ") && !sh.debugOpen
	})
	typeAndEnter(sim, "/debug")
	waitForUI(t, app, "bare /debug opens the viewer", func() bool { return sh.debugOpen })
}
