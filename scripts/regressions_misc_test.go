// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// ---- from zz_issue5241_test.go ----

// #5241: pre-commit/pre-push/verify-ci gofmt gates used the default
// toolchain's gofmt (e.g. 1.27.3) while go.mod pins 1.26.10 for CI, so the
// hooks silently re-formatted CI-clean files and the gates false-red'd on
// files the branch never touched. The gates now route through
// scripts/dev/gofmt-pinned.sh, which pins gofmt to the go.mod toolchain.
// These tests pin that contract: the wrapper exists and is executable, it
// runs the pinned path (no fallback WARNING on stderr) on a fixture whose
// formatting is identical across gofmt versions, and it agrees with the
// toolchain that go.mod declares.
func TestIssue5241PinnedGofmtWrapperRunsPinnedToolchain(t *testing.T) {
	root, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		t.Skipf("not in a git repo: %v", err)
	}
	repo := strings.TrimSpace(string(root))
	wrapper := filepath.Join(repo, "scripts", "dev", "gofmt-pinned.sh")

	st, err := os.Stat(wrapper)
	if err != nil {
		t.Fatalf("gofmt-pinned.sh missing: %v", err)
	}
	if st.Mode()&0111 == 0 {
		t.Fatalf("gofmt-pinned.sh not executable: mode %v", st.Mode())
	}

	// Fixture formatted identically by every gofmt version.
	dir := t.TempDir()
	fixture := filepath.Join(dir, "fixture.go")
	if err := os.WriteFile(fixture, []byte("package p\n\nfunc f() {}\n"), 0644); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(wrapper, "-l", fixture)
	var out, errb strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		t.Fatalf("wrapper run failed: %v; stderr: %s", err, errb.String())
	}
	if got := out.String(); got != "" {
		t.Errorf("wrapper -l on a clean fixture must be empty, got %q", got)
	}
	// A fallback to the default gofmt emits a WARNING on stderr (#5241's
	// failure mode). Empty stderr proves the pinned path actually ran.
	if warn := errb.String(); warn != "" {
		t.Errorf("wrapper emitted stderr (fallback or toolchain problem): %q", warn)
	}
}

func TestIssue5241GoModPinnedVersionResolvable(t *testing.T) {
	root, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		t.Skipf("not in a git repo: %v", err)
	}
	repo := strings.TrimSpace(string(root))

	mod, err := os.ReadFile(filepath.Join(repo, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	pinned := ""
	for _, line := range strings.Split(string(mod), "\n") {
		if strings.HasPrefix(line, "go ") {
			pinned = strings.TrimSpace(strings.TrimPrefix(line, "go "))
			break
		}
	}
	if pinned == "" || !strings.Contains(pinned, ".") {
		t.Fatalf("go.mod has no parseable pinned go version: %q", pinned)
	}

	// The toolchain the wrapper pins to must actually resolve here
	// (module cache or download); this is what keeps the wrapper off its
	// fallback path in CI-matching environments.
	cmd := exec.Command("go", "env", "GOVERSION")
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN=go"+pinned)
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("GOTOOLCHAIN=go%s go env GOVERSION failed: %v", pinned, err)
	}
	if got := strings.TrimSpace(string(out)); got != "go"+pinned {
		t.Errorf("pinned toolchain resolved to %q, want go%s", got, pinned)
	}
}

// #5241 class guard: no repo gate may invoke a bare `gofmt` command anymore.
// A bare gofmt resolves from PATH to the machine's default toolchain (e.g.
// 1.27.3) while go.mod pins 1.26.10 for CI, reintroducing exactly the
// format/verify skew this issue fixed (pre-commit silently reformatting
// CI-clean files, pre-push false-reds, regen scripts stamping 1.27 style).
// The pinned wrapper is the only sanctioned gofmt path. Detected shapes:
// command-substitution invocations and command-position invocations;
// messages and comments merely mentioning gofmt stay allowed.
func TestIssue5241NoBareGofmtInRepoGates(t *testing.T) {
	root, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		t.Skipf("not in a git repo: %v", err)
	}
	repo := strings.TrimSpace(string(root))

	gates := []string{
		".githooks/pre-commit",
		".githooks/pre-push",
		"scripts/dev/verify-ci.sh",
		"Makefile",
	}
	for _, gate := range gates {
		body, err := os.ReadFile(filepath.Join(repo, filepath.FromSlash(gate)))
		if err != nil {
			t.Errorf("gate %s missing: %v", gate, err)
			continue
		}
		for i, line := range strings.Split(string(body), "\n") {
			if strings.Contains(line, "gofmt-pinned.sh") {
				continue
			}
			bare := strings.Contains(line, "$(gofmt ") ||
				strings.HasPrefix(strings.TrimLeft(line, " \t"), "gofmt ")
			if bare {
				t.Errorf("%s:%d uses bare gofmt: %q", gate, i+1, strings.TrimSpace(line))
			}
		}
	}
}

// ---- from zz_issue5332_test.go ----

// #5332: local correction layer for models.dev known-bad rows.
//
// The weekly sync (run 42602486566) failed the drift-guard because upstream
// re-tagged openai/o3-mini and o3-mini-high as SupportsVision=true while the
// fact pin (internal/config context_window_test.go, from calibration batch
// #5320) correctly asserts text-only. The fix is an override table applied
// in collectProviders AFTER the upstream read and BEFORE code generation -
// never weakening the pin.
//
// The generator is //go:build ignore (not part of the package build), so
// per the #2857/#5050 precedents these tests pin the SOURCE TEXT of the
// generator: table present, applied at the collection point, fact pin
// untouched. Behavioral proof is the post-merge workflow rerun (#5332
// acceptance step 4).

func read5332(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

// The override table exists with both known-bad IDs pinned to
// SupportsVision=false, and carries the provenance comment.
func TestIssue5332_OverrideTablePresent(t *testing.T) {
	src := read5332(t, "sync-model-caps.go")
	for _, needle := range []string{
		`"openai/o3-mini":      false`,
		`"openai/o3-mini-high": false`,
		"upstreamVisionOverrides",
		"#5320",
	} {
		if !strings.Contains(src, needle) {
			t.Errorf("override table missing %q in sync-model-caps.go", needle)
		}
	}
}

// The correction is applied at BOTH defense points: (a) inside
// collectProviders after the upstream assignment, and (b) AFTER
// dedupEntries in generateGoCode — the final pin, because dedup ranks
// vision=true reseller rows above corrected ones (v && !bestVision) and
// would otherwise reintroduce the mislabel.
func TestIssue5332_OverrideAppliedOnCollectPath(t *testing.T) {
	src := read5332(t, "sync-model-caps.go")
	assign := strings.Index(src, "SupportsVision:  m.SupportsAttachments")
	apply := strings.Index(src, "if fixed, ok := visionOverrideFor(e.SourceProvider, e.ID); ok {")
	if assign < 0 || apply < 0 {
		t.Fatal("collect-path assignment or override application not found")
	}
	if apply <= assign {
		t.Errorf("override application (idx %d) must come after the upstream assignment (idx %d)", apply, assign)
	}
	fn := strings.LastIndex(src[:assign], "func collectProviders")
	if fn < 0 || fn > assign {
		t.Error("override application is not inside collectProviders")
	}
}

// Final enforcement: the dedup-survivor loop must run after dedupEntries
// and pin the table values regardless of which source won the dedup pick.
func TestIssue5332_OverrideFinalEnforcementAfterDedup(t *testing.T) {
	src := read5332(t, "sync-model-caps.go")
	dedup := strings.Index(src, "entries = dedupEntries(entries)")
	final := strings.Index(src, "if fixed, ok := visionOverrideFor(entries[i].SourceProvider, entries[i].ID); ok && entries[i].SupportsVision != fixed {")
	if dedup < 0 || final < 0 {
		t.Fatal("dedup call or final-enforcement loop not found")
	}
	if final <= dedup {
		t.Errorf("final enforcement (idx %d) must come after dedupEntries (idx %d)", final, dedup)
	}
}

// The resolver must tolerate both upstream ID shapes: bare ("o3-mini" from
// the openai source) and provider-prefixed ("openai/o3-mini" from reseller
// sources like poe - concatenating the provider again would produce
// "poe/openai/o3-mini" and miss the table). The generator is
// //go:build ignore, so this pins the resolver SOURCE (per #2857/#5050
// precedent) rather than calling it.
func TestIssue5332_OverrideResolverBothIDShapes(t *testing.T) {
	src := read5332(t, "sync-model-caps.go")
	fnIdx := strings.Index(src, "func visionOverrideFor(sourceProvider, id string) (bool, bool) {")
	if fnIdx < 0 {
		t.Fatal("visionOverrideFor resolver not found")
	}
	body := src[fnIdx:]
	for _, needle := range []string{
		// lookup 1: provider+"/"+id - hits the bare-form entry
		`upstreamVisionOverrides[sourceProvider+"/"+id]`,
		// lookup 2: the id itself - hits prefixed entries directly
		`upstreamVisionOverrides[id]`,
	} {
		if !strings.Contains(body, needle) {
			t.Errorf("resolver missing dual-shape lookup %q (single-shape would miss reseller-prefixed rows)", needle)
		}
	}
}

// The drift-guard fact pin is NOT touched by this fix: the o3-mini
// want=false assertion in internal/config stays exactly as #5320 wrote it.
// (Changing the pin to satisfy upstream is the fix-the-test anti-pattern
// this issue exists to prevent.)
func TestIssue5332_FactPinUntouched(t *testing.T) {
	pin := read5332(t, "../internal/config/context_window_test.go")
	for _, needle := range []string{
		// #5320 fact pin: the literal table row asserting o3-mini text-only
		`{"openai/o3-mini", "openai", false},`,
		// and the drift-guard test itself still exists by name
		"func TestInferVisionSupportCapabilityTableOnly",
	} {
		if !strings.Contains(pin, needle) {
			t.Errorf("drift-guard fact pin damaged: %q missing from context_window_test.go", needle)
		}
	}
}

// ---- from zz_issue5390_test.go ----

// #5390: review-coverage.sh mark/prune did an unlocked read-modify-write on
// the ledger through a FIXED .tmp path, so concurrent marks raced: both read
// the same base, last mv won, the loser's mark was silently lost (observed as
// "diff-empty backflow"). The fix serializes the whole RMW behind an
// mkdir-based spin lock and writes through unique mktemp temps (flock is
// Linux-only; dev seats are macOS).
//
// Behavioral pin: 10 parallel `mark` invocations of 10 distinct tracked
// files against a fresh ledger must leave all 10 entries present (the
// issue's acceptance hammer), status must count them, and no stray
// lock/tmp artifacts may remain. Pre-fix, the parallel marks lose most
// entries (verified 4-9 of 10 lost across local runs).
func TestIssue5390ParallelMarksAllSurvive(t *testing.T) {
	script := script5390(t)

	// The script cds to `git rev-parse --show-toplevel` and keeps its
	// ledger in .ggcode/ there, so drive it from a scratch git repo.
	// git ls-files reads the index, so staging is enough - no commit
	// (and thus no committer identity) is needed.
	repo := t.TempDir()
	run5390(t, repo, "git", "init", "-q")
	// The script writes its ledger under .ggcode/ at the repo root; the
	// product always has this directory (epoch file lives there), but a
	// fresh fixture repo does not - create it or every mkdir of the lock
	// dir fails and the spin loop times out.
	if err := os.MkdirAll(filepath.Join(repo, ".ggcode"), 0755); err != nil {
		t.Fatal(err)
	}
	var files []string
	for i := 0; i < 10; i++ {
		p := filepath.Join("pkg", "f"+string(rune('a'+i))+".go")
		files = append(files, p)
		full := filepath.Join(repo, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("package pkg\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	args := append([]string{"add", "."}, files...)
	run5390(t, repo, "git", args...)

	var wg sync.WaitGroup
	errs := make(chan error, len(files))
	for _, p := range files {
		wg.Add(1)
		go func(p string) {
			defer wg.Done()
			cmd := exec.Command(script, "mark", p)
			cmd.Dir = repo
			if out, err := cmd.CombinedOutput(); err != nil {
				errs <- &testErr5390{p, err, string(out)}
			}
		}(p)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Errorf("parallel mark failed: %v", e)
	}

	ledger := filepath.Join(repo, ".ggcode", "review-ledger.e1.txt")
	data, err := os.ReadFile(ledger)
	if err != nil {
		t.Fatalf("ledger missing after parallel marks: %v", err)
	}
	got := string(data)
	for _, p := range files {
		if !strings.Contains(got, "\t"+p+"\n") {
			t.Errorf("#5390 regression: mark of %s lost under parallel contention", p)
		}
	}
	if n := len(strings.Split(strings.TrimSpace(got), "\n")); n != len(files) {
		t.Errorf("ledger has %d entries, want %d (content:\n%s)", n, len(files), got)
	}

	// No stray lock dir or tmp leftovers may survive a clean run.
	entries, _ := os.ReadDir(filepath.Join(repo, ".ggcode"))
	for _, e := range entries {
		if strings.Contains(e.Name(), ".lockd") || strings.Contains(e.Name(), ".tmp") {
			t.Errorf("stray artifact left behind: %s", e.Name())
		}
	}

	// status must reflect the 10 marks (acceptance: status/next still
	// correct after the hammer).
	out := run5390(t, repo, script, "status")
	if !strings.Contains(out, "reviewed=10 (100%)") {
		t.Errorf("status after 10 parallel marks = %q, want reviewed=10 (100%%)", out)
	}
}

// Concurrent prune must not drop concurrently-earned marks either: the same
// fixed-tmp RMW race existed between mark and prune.
func TestIssue5390PruneKeepsConcurrentMarks(t *testing.T) {
	script := script5390(t)
	repo := t.TempDir()
	run5390(t, repo, "git", "init", "-q")
	// The script writes its ledger under .ggcode/ at the repo root; the
	// product always has this directory (epoch file lives there), but a
	// fresh fixture repo does not - create it or every mkdir of the lock
	// dir fails and the spin loop times out.
	if err := os.MkdirAll(filepath.Join(repo, ".ggcode"), 0755); err != nil {
		t.Fatal(err)
	}
	var files []string
	for i := 0; i < 8; i++ {
		p := filepath.Join("pkg", "g"+string(rune('a'+i))+".go")
		files = append(files, p)
		full := filepath.Join(repo, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("package pkg\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	args := append([]string{"add", "."}, files...)
	run5390(t, repo, "git", args...)

	var wg sync.WaitGroup
	errs := make(chan error, len(files)+2)
	for _, p := range files {
		wg.Add(1)
		go func(p string) {
			defer wg.Done()
			cmd := exec.Command(script, "mark", p)
			cmd.Dir = repo
			if out, err := cmd.CombinedOutput(); err != nil {
				errs <- &testErr5390{p, err, string(out)}
			}
		}(p)
	}
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cmd := exec.Command(script, "prune")
			cmd.Dir = repo
			if out, err := cmd.CombinedOutput(); err != nil {
				errs <- &testErr5390{"prune", err, string(out)}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Errorf("concurrent mark/prune failed: %v", e)
	}

	ledger := filepath.Join(repo, ".ggcode", "review-ledger.e1.txt")
	data, err := os.ReadFile(ledger)
	if err != nil {
		t.Fatalf("ledger missing: %v", err)
	}
	got := string(data)
	for _, p := range files {
		if !strings.Contains(got, "\t"+p+"\n") {
			t.Errorf("#5390 regression: mark of %s lost to concurrent prune", p)
		}
	}
}

type testErr5390 struct {
	path string
	err  error
	out  string
}

func (e *testErr5390) Error() string {
	return e.path + ": " + e.err.Error() + " (" + e.out + ")"
}

func script5390(t *testing.T) string {
	t.Helper()
	root, err := exec.Command("git", "rev-parse", "--show-toplevel").Output()
	if err != nil {
		t.Skipf("not in a git repo: %v", err)
	}
	script := filepath.Join(strings.TrimSpace(string(root)), "scripts", "dev", "review-coverage.sh")
	if _, err := os.Stat(script); err != nil {
		t.Fatalf("review-coverage.sh missing: %v", err)
	}
	return script
}

func run5390(t *testing.T, dir string, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v in %s: %v\n%s", name, args, dir, err, out)
	}
	return string(out)
}
