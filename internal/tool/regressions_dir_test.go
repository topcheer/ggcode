// dir regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// ---- from zz_browser_system_profile_test.go ----

func TestSystemProfile_IsolatedDataDir(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())

	b := NewBrowser()
	p, err := b.getProfile("system", nil)
	if err != nil {
		t.Fatalf("getProfile(system) failed: %v", err)
	}
	if p == nil {
		t.Fatal("getProfile(system) returned nil profile")
	}

	wantDir := filepath.Join(homeDir(), ".ggcode", "browser-profiles", "system")
	if info, err := os.Stat(wantDir); err != nil || !info.IsDir() {
		t.Fatalf("system profile must use dedicated dir %s (got err=%v)", wantDir, err)
	}

	p2, err := b.getProfile("system", nil)
	if err != nil || p2 != p {
		t.Fatalf("getProfile(system) must be stable across calls: err=%v same=%v", err, p2 == p)
	}
}

func TestNamedProfile_StillIsolated(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("USERPROFILE", t.TempDir())

	b := NewBrowser()
	if _, err := b.getProfile("default", nil); err != nil {
		t.Fatalf("getProfile(default) failed: %v", err)
	}
	namedRoot := filepath.Join(homeDir(), ".ggcode", "browser-profiles")
	if _, err := os.Stat(filepath.Join(namedRoot, "default")); err == nil {
		t.Error("default profile must not create a persistent directory")
	}
}

// ---- from zz_issue2131_test.go ----

func TestGitAddArgsDirLike(t *testing.T) {
	repo := t.TempDir()
	if err := os.MkdirAll(filepath.Join(repo, "config"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name  string
		dir   string
		files []string
		want  bool
	}{
		{"dot", repo, []string{"."}, true},
		{"dotdot", repo, []string{".."}, true},
		{"trailing slash", repo, []string{"config/"}, true},
		{"glob", repo, []string{"*.go"}, true},

		{"bare dir via repo dir", repo, []string{"config"}, true},
		{"plain file not dir-like", repo, []string{"main.go"}, false},
		{"missing path not dir-like", repo, []string{"no-such-thing"}, false},
		{"empty list", repo, nil, false},
	}
	for _, c := range cases {
		if got := gitAddArgsDirLike(c.dir, c.files); got != c.want {
			t.Errorf("%s: gitAddArgsDirLike(%q, %v) = %v, want %v", c.name, c.dir, c.files, got, c.want)
		}
	}
}

// ---- from zz_issue2595_2596_test.go ----

func TestIssue2595_LinkDefaultsValidFromToNow(t *testing.T) {
	tool := kgSetup(t)
	kgMustOK(t, tool, `{"action":"link","id":"a","to":"b","type":"depends-on"}`)

	early := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC).Format(time.RFC3339)
	r := kgMustOK(t, tool, `{"action":"trace","id":"a","as_of":"`+early+`"}`)
	if strings.Contains(r.Content, "depends-on") {
		t.Fatalf("edge linked now must not be visible at as_of=%s, got: %s", early, r.Content)
	}

	r = kgMustOK(t, tool, `{"action":"trace","id":"a"}`)
	if !strings.Contains(r.Content, "depends-on") {
		t.Fatalf("edge must be visible in the current view, got: %s", r.Content)
	}

	bd := kgSetup(t)
	past := time.Now().Add(-24 * time.Hour).UTC().Format(time.RFC3339)
	kgMustOK(t, bd, `{"action":"link","id":"a","to":"b","type":"depends-on","valid_from":"`+past+`"}`)
	r = kgMustOK(t, bd, `{"action":"trace","id":"a","as_of":"`+past+`"}`)
	if !strings.Contains(r.Content, "depends-on") {
		t.Fatalf("explicitly backdated edge must be visible from its valid_from, got: %s", r.Content)
	}
}

func TestIssue2596_CloneResetsDirPinnedCache(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()

	orig := &KnowledgeGraphTool{WorkingDir: dirA}

	kgMustOK(t, orig, `{"action":"add","id":"a","type":"decision","title":"A"}`)
	if orig.filePath == "" || !orig.loaded {
		t.Fatal("precondition: original instance must have pinned filePath/cache")
	}
	if _, err := os.Stat(filepath.Join(dirA, ".ggcode", kgFileName)); err != nil {
		t.Fatalf("graph file must exist in dirA: %v", err)
	}

	c, ok := orig.Clone().(*KnowledgeGraphTool)
	if !ok {
		t.Fatal("Clone must return a *KnowledgeGraphTool")
	}
	if c.filePath != "" || c.loaded || c.cache != nil {
		t.Fatalf("clone must start with a clean cache (filePath=%q loaded=%v cache=%v)", c.filePath, c.loaded, c.cache)
	}

	c.WorkingDir = dirB
	kgMustOK(t, c, `{"action":"add","id":"b","type":"entity","title":"B"}`)
	if _, err := os.Stat(filepath.Join(dirB, ".ggcode", kgFileName)); err != nil {
		t.Fatalf("clone must write to dirB after WorkingDir override: %v", err)
	}

	r := kgMustOK(t, c, `{"action":"stats"}`)
	if strings.Contains(r.Content, `"nodes": 2`) || strings.Contains(r.Content, `"nodes":2`) {
		t.Fatalf("dirB graph must not contain dirA's nodes (cross-workspace leak), stats: %s", r.Content)
	}
	_ = json.RawMessage{}
}

// ---- from zz_issue2596_sibling_test.go ----

func TestIssue2596SiblingClonesAreSettable(t *testing.T) {
	names := []string{"review_changes", "dep_graph", "desktop_control", "open_editor"}

	reg := NewRegistry()

	if err := reg.Register(ReviewChanges{WorkingDir: "/orig-ws"}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(DepGraphTool{WorkingDir: "/orig-ws"}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(DesktopControlTool{WorkingDir: "/orig-ws"}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(OpenEditorTool{WorkingDir: "/orig-ws"}); err != nil {
		t.Fatal(err)
	}

	clone := reg.Clone()

	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			orig, ok := reg.Get(name)
			if !ok {
				t.Fatalf("%s missing from registry", name)
			}
			got, ok := clone.Get(name)
			if !ok {
				t.Fatalf("%s missing from clone", name)
			}

			if got == orig {
				t.Fatalf("%s: clone shares the original instance (%#v)", name, orig)
			}

			v := reflect.ValueOf(got)
			if v.Kind() != reflect.Ptr {
				t.Fatalf("%s: clone is not a pointer (%T) - syncToolWorkingDir reflection cannot Set it", name, got)
			}
			f := v.Elem().FieldByName("WorkingDir")
			if !f.IsValid() || !f.CanSet() || f.Kind() != reflect.String {
				t.Fatalf("%s: clone WorkingDir not settable (valid=%v canSet=%v kind=%v)", name, f.IsValid(), f.CanSet(), f.Kind())
			}

			f.SetString("/wt/agent-a")

			ov := reflect.ValueOf(orig)
			var origDir string
			if ov.Kind() == reflect.Ptr {
				origDir = ov.Elem().FieldByName("WorkingDir").String()
			} else {
				origDir = ov.FieldByName("WorkingDir").String()
			}
			if origDir != "/orig-ws" {
				t.Fatalf("%s: original instance mutated to %q", name, origDir)
			}
		})
	}
}

func TestIssue2596DepGraphCloneResolvesRetargetedDir(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Register(DepGraphTool{WorkingDir: "/orig-ws"}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(ReviewChanges{WorkingDir: "/orig-ws"}); err != nil {
		t.Fatal(err)
	}

	cloneA := reg.Clone()
	cloneB := reg.Clone()

	for _, reg2 := range []*Registry{cloneA, cloneB} {
		got, _ := reg2.Get("dep_graph")
		reflect.ValueOf(got).Elem().FieldByName("WorkingDir").SetString("/wt/agent-a")
	}

	if got, ok := cloneB.Get("dep_graph"); ok {
		reflect.ValueOf(got).Elem().FieldByName("WorkingDir").SetString("/wt/agent-b")
	}

	a, _ := cloneA.Get("dep_graph")
	b, _ := cloneB.Get("dep_graph")
	if got := resolveDir("", reflect.ValueOf(a).Elem().FieldByName("WorkingDir").String()); got != "/wt/agent-a" {
		t.Fatalf("cloneA resolves %q, want /wt/agent-a", got)
	}
	if got := resolveDir("", reflect.ValueOf(b).Elem().FieldByName("WorkingDir").String()); got != "/wt/agent-b" {
		t.Fatalf("cloneB resolves %q, want /wt/agent-b (cross-clone bleed)", got)
	}

	if got := resolveDir("/explicit", reflect.ValueOf(a).Elem().FieldByName("WorkingDir").String()); got != "/explicit" {
		t.Fatalf("explicit path lost: %q", got)
	}

	orig, _ := reg.Get("dep_graph")
	if got := resolveDir("", reflect.ValueOf(orig).FieldByName("WorkingDir").String()); got != "/orig-ws" {
		t.Fatalf("original resolves %q, want /orig-ws", got)
	}
}

// ---- from zz_issue4060_fileguard_test.go ----

func TestIssue4060_DirPrefixCaseVariantFolds(t *testing.T) {
	if !fsCaseInsensitive() {
		t.Skip("host FS is case-sensitive - fold path not compiled in")
	}
	if !matchProtectedPattern(".GIT/config", "/ws/.GIT/config", ".git/") {
		t.Fatal("workspace-root .GIT/ prefix must fold to the protected .git/ pattern on this FS")
	}
	if !matchProtectedPattern("subdir/.GIT/config", "/ws/subdir/.GIT/config", ".git/") {
		t.Fatal("any-component .GIT segment must fold to the protected .git/ pattern on this FS")
	}

	if matchProtectedPattern("other.GIT/config", "/ws/other.GIT/config", ".git/") {
		t.Fatal("other.GIT is a distinct directory - must not be protected by .git/")
	}
}

func TestIssue4060_DoubleStarCaseVariantFolds(t *testing.T) {
	if !fsCaseInsensitive() {
		t.Skip("host FS is case-sensitive - fold path not compiled in")
	}
	if !matchProtectedPattern("SECRETS-DIR/x", "/ws/SECRETS-DIR/x", "secrets-dir/**") {
		t.Fatal("** pattern prefix segment must fold on this FS (#4060)")
	}
	if !matchProtectedPattern("secrets-dir/NESTED/key.pem", "/ws/secrets-dir/NESTED/key.pem", "secrets-dir/**/KEY.PEM") {
		t.Fatal("** multi-segment suffix tail must fold on this FS (#4060)")
	}

	if matchProtectedPattern("secrets-other/x", "/ws/secrets-other/x", "secrets-dir/**") {
		t.Fatal("secrets-other is a distinct directory - must not fold-match secrets-dir/**")
	}
}

func TestIssue4060_DefaultGitPatternCaseVariant(t *testing.T) {
	if !fsCaseInsensitive() {
		t.Skip("host FS is case-sensitive - fold path not compiled in")
	}
	ws := t.TempDir()
	g := NewFileGuard(nil)
	protected, _ := g.IsProtected(filepath.Join(ws, "subdir", ".GIT", "config"), ws)
	if !protected {
		t.Fatal("default .git/ protection missed subdir/.GIT/config on a case-insensitive FS (#4060 fail-open)")
	}
}

func TestIssue4060_CaseSensitiveFSStaysExact(t *testing.T) {
	if fsCaseInsensitive() {
		t.Skip("host FS is case-insensitive - exact-match path not compiled in")
	}
	if matchProtectedPattern(".GIT/config", "/ws/.GIT/config", ".git/") {
		t.Fatal("on case-sensitive FSes .GIT is a distinct directory - must not match .git/")
	}
}

// ---- from zz_issue4791_test.go ----

func TestIssue4791_NearestLiveDir(t *testing.T) {
	root := t.TempDir()
	deep := filepath.Join(root, "wt", "inner")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := NearestLiveDir(deep); got != deep {
		t.Fatalf("live dir must pass through, got %q", got)
	}
	if err := os.RemoveAll(deep); err != nil {
		t.Fatal(err)
	}
	if got := NearestLiveDir(deep); got != filepath.Join(root, "wt") {
		t.Fatalf("dead dir must resolve to nearest live ancestor %q, got %q", filepath.Join(root, "wt"), got)
	}
	if got := NearestLiveDir(""); got != "" {
		t.Fatalf("empty must stay empty, got %q", got)
	}
}

func TestIssue4791_StartRecoversAfterWorkdirRemoved(t *testing.T) {
	root := t.TempDir()
	dead := filepath.Join(root, "worktree-xyz")
	if err := os.MkdirAll(dead, 0o755); err != nil {
		t.Fatal(err)
	}
	m := NewCommandJobManager(dead)
	defer m.ShutdownAll(2 * time.Second)

	snap, err := m.Start(context.Background(), "pwd", false, 10*time.Second)
	if err != nil {
		t.Fatalf("healthy start: %v", err)
	}
	final, err := m.Wait(context.Background(), snap.ID, 10*time.Second, 5, 0)
	if err != nil {
		t.Fatalf("healthy wait: %v", err)
	}
	if final.Status != CommandJobCompleted {
		t.Fatalf("healthy job must succeed, got %s (%s)", final.Status, final.ErrText)
	}

	if err := os.RemoveAll(dead); err != nil {
		t.Fatal(err)
	}

	snap2, err := m.Start(context.Background(), "pwd", false, 10*time.Second)
	if err != nil {
		t.Fatalf("recovery start: %v", err)
	}
	final2, err := m.Wait(context.Background(), snap2.ID, 10*time.Second, 5, 0)
	if err != nil {
		t.Fatalf("recovery wait: %v", err)
	}
	if final2.Status != CommandJobCompleted {
		t.Fatalf("post-removal spawn must recover, got %s (%s)", final2.Status, final2.ErrText)
	}
	out := strings.Join(final2.Lines, "\n")
	if !strings.Contains(out, filepath.Base(root)) {
		t.Fatalf("recovered spawn should run at the live ancestor %q, output: %q", root, out)
	}
}

// ---- from zz_issue4852_test.go ----

// #4852 (S-16 reopen): spawn-ENOENT failures must name their root cause.
// Go's os/exec reports a forked child's failed chdir using the BINARY path
// ("fork/exec /bin/sh: no such file or directory"), so a deleted cwd between
// the NearestLiveDir check and Start is indistinguishable from a genuine
// shell outage by surface form alone. The diagnosis lstats cmd.Dir at
// failure time and reports which of the two root causes it is.

func TestSpawnEnoentDiagnosisDeadCwd(t *testing.T) {
	dir := t.TempDir()
	if err := os.RemoveAll(dir); err != nil {
		t.Fatalf("setup: %v", err)
	}
	got := spawnEnoentDiagnosis(dir)
	if !strings.Contains(got, "no longer exists") {
		t.Fatalf("dead cwd: expected \"no longer exists\" diagnosis, got: %s", got)
	}
	if !strings.Contains(got, "NearestLiveDir") {
		t.Fatalf("dead cwd: expected self-heal mechanism (NearestLiveDir) named, got: %s", got)
	}
}

func TestSpawnEnoentDiagnosisLiveCwd(t *testing.T) {
	got := spawnEnoentDiagnosis(t.TempDir())
	if !strings.Contains(got, "still exists") {
		t.Fatalf("live cwd: expected \"still exists\" diagnosis, got: %s", got)
	}
	if strings.Contains(got, "no longer exists") {
		t.Fatalf("live cwd: must not be misdiagnosed as deleted, got: %s", got)
	}
}

func TestSpawnEnoentDiagnosisEmptyDir(t *testing.T) {
	got := spawnEnoentDiagnosis("")
	if !strings.Contains(got, "inherited process cwd") {
		t.Fatalf("empty dir: expected inherited-cwd note, got: %s", got)
	}
}

// Ask 1 of the issue: when the diagnosis lands on the genuine-outage
// branch, it must embed the zero-spawn saturation capture (fd usage, proc
// count, vm pressure) so the next occurrence pins the saturated resource
// from the failure report alone.
func TestSpawnPressureCapture(t *testing.T) {
	p := spawnPressure()
	if p == "" {
		t.Skip("no pressure metrics readable on this platform")
	}
	if !strings.HasPrefix(p, "[S-16 pressure] ") {
		t.Fatalf("pressure capture must carry the marker prefix, got: %s", p)
	}
	for _, want := range []string{"fds=", "procs="} {
		if !strings.Contains(p, want) {
			t.Fatalf("pressure capture must include %s, got: %s", want, p)
		}
	}
}

func TestSpawnEnoentDiagnosisLiveCwdCarriesPressure(t *testing.T) {
	got := spawnEnoentDiagnosis(t.TempDir())
	if !strings.Contains(got, "still exists") {
		t.Fatalf("live cwd: expected still-exists diagnosis, got: %s", got)
	}
	if spawnPressure() != "" && !strings.Contains(got, "[S-16 pressure]") {
		t.Fatal("genuine-outage branch must embed the pressure capture when metrics are readable")
	}
}

// ---- from zz_sa247_todo_sweep_test.go ----

func TestSweepStaleTodoFiles(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := todosDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	write := func(name string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(`[{"id":"1","content":"x","status":"done"}]`), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	stale1 := write("old-session-a.json")
	stale2 := write("old-session-b.json")
	fresh := write("recent-session.json")
	old := time.Now().Add(-31 * 24 * time.Hour)
	for _, p := range []string{stale1, stale2} {
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}

	if removed := SweepStaleTodoFiles(30 * 24 * time.Hour); removed != 2 {
		t.Fatalf("removed = %d, want 2", removed)
	}
	for _, p := range []string{stale1, stale2} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Errorf("stale todo %s must be removed", filepath.Base(p))
		}
	}
	if _, err := os.Stat(fresh); err != nil {
		t.Errorf("fresh todo must survive: %v", err)
	}
}

func TestSweepStaleTodoFilesNoDir(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if n := SweepStaleTodoFiles(30 * 24 * time.Hour); n != 0 {
		t.Fatalf("missing dir: removed = %d, want 0", n)
	}
}

func TestSweepStaleTodoFilesSkipsDirs(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	dir := todosDir()
	if err := os.MkdirAll(filepath.Join(dir, "subdir"), 0o700); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour * 24 * 400)
	if err := os.Chtimes(filepath.Join(dir, "subdir"), old, old); err != nil {
		t.Fatal(err)
	}
	if n := SweepStaleTodoFiles(30 * 24 * time.Hour); n != 0 {
		t.Fatalf("subdir must be skipped: removed = %d, want 0", n)
	}
	if _, err := os.Stat(filepath.Join(dir, "subdir")); err != nil {
		t.Errorf("subdir must not be removed: %v", err)
	}
}
