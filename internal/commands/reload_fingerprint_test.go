package commands

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// newReloadFixture builds a project with one skill and one command and
// returns a manager over it plus the two files' paths.
func newReloadFixture(t *testing.T) (*Manager, string, string) {
	t.Helper()
	dir := t.TempDir()
	// Hermetic: the loader also scans $HOME/.agents/skills and
	// $HOME/.ggcode/skills, which on a developer machine hold ~130 skills.
	t.Setenv("HOME", filepath.Join(dir, "home"))
	if err := os.MkdirAll(filepath.Join(dir, "home"), 0o755); err != nil {
		t.Fatal(err)
	}
	skillDir := filepath.Join(dir, ".ggcode", "skills", "deploy-app")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cmdDir := filepath.Join(dir, ".ggcode", "commands")
	if err := os.MkdirAll(cmdDir, 0o755); err != nil {
		t.Fatal(err)
	}
	skillPath := filepath.Join(skillDir, "SKILL.md")
	skill := "---\nname: deploy-app\ndescription: Deploy the app\nwhen_to_use: When deploying\n---\n\nDeploy steps v1"
	if err := os.WriteFile(skillPath, []byte(skill), 0o644); err != nil {
		t.Fatal(err)
	}
	cmdPath := filepath.Join(cmdDir, "ship.md")
	if err := os.WriteFile(cmdPath, []byte("---\ndescription: Ship it\n---\nShip $ARGS"), 0o644); err != nil {
		t.Fatal(err)
	}
	return NewManager(dir), skillPath, cmdPath
}

// TestReloadSkipsParseWhenNothingChanged pins the stat-only short cut: the
// periodic reload loops (TUI 2 s, ACP/daemon) must not re-parse every skill
// file when the on-disk fingerprint is unchanged, and must parse again the
// moment a file changes.
func TestReloadSkipsParseWhenNothingChanged(t *testing.T) {
	m, skillPath, cmdPath := newReloadFixture(t)
	if m.loader.loadCalls.Load() != 1 {
		t.Fatalf("NewManager: loadCalls = %d, want 1", m.loader.loadCalls.Load())
	}
	for i := 0; i < 5; i++ {
		if m.Reload() {
			t.Fatalf("Reload %d: changed=true with an untouched disk", i)
		}
	}
	if m.loader.loadCalls.Load() != 1 {
		t.Fatalf("unchanged reloads parsed the disk: loadCalls = %d, want 1", m.loader.loadCalls.Load())
	}

	// An mtime-only touch (same content) re-parses once, then settles again.
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(skillPath, future, future); err != nil {
		t.Fatal(err)
	}
	if m.Reload() {
		t.Fatal("mtime-only touch reported a change")
	}
	if m.loader.loadCalls.Load() != 2 {
		t.Fatalf("mtime-only touch: loadCalls = %d, want 2", m.loader.loadCalls.Load())
	}
	if m.Reload() || m.loader.loadCalls.Load() != 2 {
		t.Fatalf("settled reload after the touch: changed=true or loadCalls = %d", m.loader.loadCalls.Load())
	}

	// A real edit of the skill body is picked up and reported.
	if err := os.WriteFile(skillPath, []byte("---\nname: deploy-app\ndescription: Deploy the app\n---\n\nDeploy steps v2"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !m.Reload() {
		t.Fatal("skill body edit was not reported as a change")
	}
	if got, _ := m.Get("deploy-app"); got == nil || !strings.Contains(got.Template, "Deploy steps v2") {
		t.Fatalf("skill not reloaded after the edit: %+v", got)
	}
	// A same-size rewrite right after, with the mtime RESTORED to the
	// previous value (a tool that preserves timestamps; also what a coarse
	// filesystem would do), is still detected through the content digest
	// of fresh files.
	v2Info, err := os.Stat(skillPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skillPath, []byte("---\nname: deploy-app\ndescription: Deploy the app\n---\n\nDeploy steps v3"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(skillPath, v2Info.ModTime(), v2Info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if !m.Reload() {
		t.Fatal("a same-size, same-mtime rewrite of a fresh file was not reported as a change")
	}
	if got, _ := m.Get("deploy-app"); got == nil || !strings.Contains(got.Template, "Deploy steps v3") {
		t.Fatalf("skill not reloaded after the same-size rewrite: %+v", got)
	}
	// A size change is detected through the size alone, even with the mtime
	// preserved on an old value (outside the fresh window).
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(skillPath, old, old); err != nil {
		t.Fatal(err)
	}
	if m.Reload() {
		t.Fatal("aging the file alone reported a change")
	}
	if err := os.WriteFile(skillPath, []byte("---\nname: deploy-app\ndescription: Deploy the app\n---\n\nDeploy steps v4, longer body"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(skillPath, old, old); err != nil {
		t.Fatal(err)
	}
	if !m.Reload() {
		t.Fatal("a size change with a preserved (old) mtime was not reported as a change")
	}
	if got, _ := m.Get("deploy-app"); got == nil || !strings.Contains(got.Template, "Deploy steps v4") {
		t.Fatalf("skill not reloaded after the size-only change: %+v", got)
	}

	// A new command file appears: the fingerprint changes through the
	// discovery walk, not through a known file's stat.
	if err := os.WriteFile(filepath.Join(filepath.Dir(cmdPath), "release.md"), []byte("---\ndescription: Release\n---\nRelease $ARGS"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !m.Reload() {
		t.Fatal("a new command file was not reported as a change")
	}
	if _, ok := m.Get("release"); !ok {
		t.Fatal("new command not loaded")
	}

	// A removed skill directory changes the set too.
	if err := os.RemoveAll(filepath.Dir(skillPath)); err != nil {
		t.Fatal(err)
	}
	if !m.Reload() {
		t.Fatal("a removed skill directory was not reported as a change")
	}
	if got, _ := m.Get("deploy-app"); got != nil {
		t.Fatalf("removed skill still loaded: %+v", got)
	}
}

// TestReloadTracksLockFile pins that the project lock file is part of the
// fingerprint: Load() re-reads it on every call, so a lock change must not
// be short-circuited away.
func TestReloadTracksLockFile(t *testing.T) {
	m, _, _ := newReloadFixture(t)
	before := m.loader.Fingerprint()
	lockPath := LockPathFor(m.loader.projectDir)
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lockPath, []byte("{\"skills\":[]}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if after := m.loader.Fingerprint(); after == before {
		t.Fatal("fingerprint unchanged after the lock file appeared")
	}
	loads := m.loader.loadCalls.Load()
	m.Reload()
	if m.loader.loadCalls.Load() != loads+1 {
		t.Fatalf("lock change short-circuited: loadCalls = %d, want %d", m.loader.loadCalls.Load(), loads+1)
	}
}

// TestReloadConcurrentCallersRaceFree pins the counter the other pins
// read: the periodic reload loops of one process call Reload() concurrently
// (TUI ticker, skill hot-reload, create_skill, ACP), so Load() must not
// mutate plain fields. Run under -race.
func TestReloadConcurrentCallersRaceFree(t *testing.T) {
	m, skillPath, _ := newReloadFixture(t)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if i == 0 {
				// Change the disk while the others reload.
				_ = os.WriteFile(skillPath, []byte("---\nname: deploy-app\ndescription: Deploy the app\n---\n\nDeploy steps concurrent"), 0o644)
			}
			m.Reload()
		}(i)
	}
	wg.Wait()
	if m.loader.loadCalls.Load() < 2 {
		t.Fatalf("concurrent reloads never parsed: loadCalls = %d", m.loader.loadCalls.Load())
	}
	m.Reload()
	if got, _ := m.Get("deploy-app"); got == nil || !strings.Contains(got.Template, "Deploy steps concurrent") {
		t.Fatalf("concurrent change not applied: %+v", got)
	}
}

// TestCommandSetSignatureIsADigest pins the signature's contract: equal
// sets compare equal, any field that shapes a prompt or an expansion
// changes it, and the value is a fixed-size digest rather than a copy of
// every template.
func TestCommandSetSignatureIsADigest(t *testing.T) {
	base := map[string]*Command{
		"a": {Name: "a", Source: SourceUser, LoadedFrom: LoadedFromSkills, Path: "/p/a/SKILL.md", Description: "A", WhenToUse: "when a", Template: "body a"},
		"b": {Name: "b", Source: SourceProject, LoadedFrom: LoadedFromCommands, Path: "/p/b.md", Description: "B", Template: "body b"},
	}
	clone := func(src map[string]*Command) map[string]*Command {
		out := make(map[string]*Command, len(src))
		for k, v := range src {
			c := *v
			out[k] = &c
		}
		return out
	}
	sig := commandSetSignature(base)
	if len(sig) != 64 {
		t.Fatalf("signature length = %d, want a 64-hex sha256 digest", len(sig))
	}
	if commandSetSignature(clone(base)) != sig {
		t.Fatal("equal command sets produced different signatures")
	}
	for name, mutate := range map[string]func(*Command){
		"Source":      func(c *Command) { c.Source = SourceProject },
		"LoadedFrom":  func(c *Command) { c.LoadedFrom = LoadedFromCommands },
		"Path":        func(c *Command) { c.Path = "/other/SKILL.md" },
		"Description": func(c *Command) { c.Description = "changed" },
		"WhenToUse":   func(c *Command) { c.WhenToUse = "changed" },
		"Template":    func(c *Command) { c.Template = "changed" },
	} {
		mod := clone(base)
		mutate(mod["a"])
		if commandSetSignature(mod) == sig {
			t.Fatalf("changing %s left the signature unchanged", name)
		}
	}
	renamed := clone(base)
	renamed["z"] = renamed["a"]
	delete(renamed, "a")
	if commandSetSignature(renamed) == sig {
		t.Fatal("renaming a command left the signature unchanged")
	}
	extra := clone(base)
	extra["c"] = &Command{Name: "c", Template: "c"}
	if commandSetSignature(extra) == sig {
		t.Fatal("adding a command left the signature unchanged")
	}
}

// TestReloadUnchangedAllocationBudget pins the cost of the short cut: an
// unchanged Reload used to parse every skill file and build a megabyte-scale
// signature string (measured ~5-7 MB per call on a 160-command machine, 3+ GB
// per 30 min per seat); now it only stats the discovered files. Hermetic
// (HOME redirected): the fixture has a handful of files; a real project has
// ~160 and measured 71-86 KB per call.
func TestReloadUnchangedAllocationBudget(t *testing.T) {
	m, _, _ := newReloadFixture(t)
	m.Reload() // settle on the current fingerprint
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	for i := 0; i < 20; i++ {
		m.Reload()
	}
	runtime.ReadMemStats(&after)
	perCall := (after.TotalAlloc - before.TotalAlloc) / 20
	if perCall > 128*1024 {
		t.Fatalf("unchanged Reload allocates %d bytes per call, want <= 128 KiB (stat-only)", perCall)
	}
}
