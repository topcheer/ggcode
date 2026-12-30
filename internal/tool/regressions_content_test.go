// content regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/cron"
)

// ---- from zz_issue3145_test.go ----

func TestIssue3145_SortRgContentLinesDeterministic(t *testing.T) {
	in := []string{
		"b.go:7:bee",
		"a.go:12:zeta",
		"a.go:3:alpha",
		"b.go:2:boo",
		"a.go:12:dup-line-same-num-stable",
	}
	sortRgContentLines(in)
	want := []string{
		"a.go:3:alpha",
		"a.go:12:zeta",
		"a.go:12:dup-line-same-num-stable",
		"b.go:2:boo",
		"b.go:7:bee",
	}
	for i := range want {
		if in[i] != want[i] {
			t.Fatalf("line %d = %q, want %q (full: %v)", i, in[i], want[i], in)
		}
	}
}

func TestIssue3145_UnparseableLinesKeepRelativeOrder(t *testing.T) {
	in := []string{
		"z.go:1:top",
		"    continuation of z",
		"a.go:1:aaa",
		"    continuation of a",
	}
	sortRgContentLines(in)
	if in[0] != "a.go:1:aaa" || in[2] != "z.go:1:top" {
		t.Fatalf("parseable lines not ordered: %v", in)
	}
	if in[1] != "    continuation of a" || in[3] != "    continuation of z" {
		t.Fatalf("continuation lines detached from anchors: %v", in)
	}
}

func TestIssue3145_ContextDashLinesParse(t *testing.T) {
	in := []string{
		"m.go:5-middle",
		"m.go:2-top",
	}
	sortRgContentLines(in)
	if in[0] != "m.go:2-top" || in[1] != "m.go:5-middle" {
		t.Fatalf("dash-context ordering wrong: %v", in)
	}
}

func TestIssue3145_WindowIsomorphism(t *testing.T) {

	call1 := []string{"a.go:1:x", "a.go:2:y", "b.go:1:z"}
	call2 := []string{"b.go:1:z", "a.go:2:y", "a.go:1:x"}
	sortRgContentLines(call1)
	sortRgContentLines(call2)

	w1 := call1[1:3]
	w2 := call2[1:3]
	for i := range w1 {
		if w1[i] != w2[i] {
			t.Fatalf("window diverged: %v vs %v", w1, w2)
		}
	}
}

// ---- from zz_issue3163_test.go ----

func issue3163Create(t *testing.T, dir, name string) Result {
	t.Helper()
	tool := &CreateSkillTool{WorkingDir: dir}
	input, err := json.Marshal(map[string]string{
		"name":        name,
		"description": "probe skill",
		"content":     "body text",
		"scope":       "project",
	})
	if err != nil {
		t.Fatalf("marshal input: %v", err)
	}
	res, err := tool.Execute(context.Background(), json.RawMessage(input))
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	return res
}

func TestIssue3163_ZeroBytePlaceholderBlocksCreate(t *testing.T) {
	dir := t.TempDir()
	skillDir := filepath.Join(dir, ".ggcode", "skills", "dup")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	res := issue3163Create(t, dir, "dup")
	if !res.IsError {
		t.Fatalf("expected rejection against 0-byte placeholder, got: %v", res.Content)
	}
	if !strings.Contains(res.Content, "already exists") {
		t.Fatalf("error should say already exists, got: %v", res.Content)
	}
}

func TestIssue3163_SecondEXCLFails(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "gate")
	f1, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatalf("first EXCL should succeed: %v", err)
	}
	f1.Close()
	_, err = os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if !os.IsExist(err) {
		t.Fatalf("second EXCL must fail with EEXIST, got: %v", err)
	}
}

func TestIssue3163_CreateStillSucceedsWithContent(t *testing.T) {
	dir := t.TempDir()
	res := issue3163Create(t, dir, "fresh")
	if res.IsError {
		t.Fatalf("fresh create should succeed, got: %v", res.Content)
	}
	data, err := os.ReadFile(filepath.Join(dir, ".ggcode", "skills", "fresh", "SKILL.md"))
	if err != nil {
		t.Fatalf("skill file missing: %v", err)
	}
	if len(data) == 0 {
		t.Fatal("final file must not be the empty placeholder")
	}
	if !strings.Contains(string(data), "body text") {
		t.Fatal("final file must carry the requested content")
	}
}

// ---- from zz_issue3170_71_test.go ----

func TestIssue3170_RGContentDefaultCapE2E(t *testing.T) {

	rgBin, err := exec.LookPath("rg")
	if err != nil {
		t.Skip("ripgrep not available; rg-side cap exercised via --max-count construction shared with the trim logic")
	}
	prev := rgPath.Load()
	rgBinCopy := rgBin
	rgPath.Store(&rgBinCopy)
	t.Cleanup(func() {
		if p, ok := prev.(*string); ok {
			rgPath.Store(p)
		}
	})
	dir := t.TempDir()
	for i := 1; i <= 260; i++ {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%03d.go", i)), []byte("package p\nTODO probe\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	tool := Grep{}
	res, err := tool.Execute(context.Background(), json.RawMessage(
		fmt.Sprintf(`{"pattern":"TODO probe","path":%q,"output_mode":"content"}`, dir)))
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Count(res.Content, "TODO probe")

	if got != 250 {
		t.Errorf("rg content mode with omitted head_limit: %d entries, want default cap %d", got, 250)
	}
}

func TestIssue3171_DepthThenLexTotalOrder(t *testing.T) {
	paths := []string{"a/b.go", "z.go", "b.go", "a/b/c.go", "m/x.go"}
	sortPathsDepthThenLex(paths)
	want := []string{"b.go", "z.go", "a/b.go", "m/x.go", "a/b/c.go"}
	for i := range want {
		if paths[i] != want[i] {
			t.Fatalf("order[%d] = %s, want %s (full: %v)", i, paths[i], want[i], paths)
		}
	}
}

func TestIssue3171_FallbackFilesOrderMatchesRG(t *testing.T) {
	files := map[string]bool{
		"a/b.go": true, "b.go": true, "z.go": true, "a/b/c.go": true,
	}
	res := formatFilesWithMatches(files, grepArgs{OutputMode: "files_with_matches"})
	var got []string
	for _, ln := range strings.Split(res.Content, "\n") {
		ln = strings.TrimSpace(ln)
		if ln == "" || strings.HasPrefix(ln, "(") || strings.Contains(ln, "file(s) matched") {
			continue
		}
		got = append(got, ln)
	}
	want := []string{"b.go", "z.go", "a/b.go", "a/b/c.go"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if !strings.HasSuffix(got[i], want[i]) {
			t.Fatalf("entry[%d] = %q does not end with %q (full: %v)", i, got[i], want[i], got)
		}
	}
}

// ---- from zz_issue3956_test.go ----

func TestParseDiffStatsStillSkipsRealHeaders(t *testing.T) {
	diff := "diff --git a/new.go b/new.go\n" +
		"new file mode 100644\n" +
		"index 000..111 100644\n" +
		"--- /dev/null\n" +
		"+++ b/new.go\n" +
		"@@ -0,0 +1,2 @@\n" +
		"+hello\n" +
		"+world\n" +
		"diff --git a/gone.go b/gone.go\n" +
		"deleted file mode 100644\n" +
		"index 111..000 100644\n" +
		"--- a/gone.go\n" +
		"+++ /dev/null\n" +
		"@@ -1,2 +0,0 @@\n" +
		"-bye\n" +
		"-now\n"

	stats := parseDiffStats(diff)
	if stats.additions != 2 {
		t.Errorf("additions = %d, want 2 (headers must not inflate counts)", stats.additions)
	}
	if stats.deletions != 2 {
		t.Errorf("deletions = %d, want 2 (headers must not inflate counts)", stats.deletions)
	}
	want := map[string]bool{"new.go": false, "gone.go": false}
	for _, f := range stats.files {
		if _, ok := want[f]; !ok {
			t.Errorf("unexpected file %q", f)
			continue
		}
		want[f] = true
	}
	for f, seen := range want {
		if !seen {
			t.Errorf("file %q missing from stats.files", f)
		}
	}
}

func TestParseDiffStatsNestedPatchTailContent(t *testing.T) {
	diff := "diff --git a/patch.txt b/patch.txt\n" +
		"index 111..222 100644\n" +
		"--- a/patch.txt\n" +
		"+++ b/patch.txt\n" +
		"@@ -1,2 +1,3 @@\n" +
		" outer context\n" +
		"++@@ -1,1 +1,1 @@\n" +
		"+++tail\n" +
		"+-meta\n"

	stats := parseDiffStats(diff)
	if stats.additions != 3 {
		t.Errorf("additions = %d, want 3 (++@@, +++tail, --meta all content)", stats.additions)
	}
	if stats.deletions != 0 {
		t.Errorf("deletions = %d, want 0", stats.deletions)
	}
}

func TestParseDiffStatsCountsHeaderShapedContent(t *testing.T) {
	diff := "diff --git a/count.go b/count.go\n" +
		"index 111..222 100644\n" +
		"--- a/count.go\n" +
		"+++ b/count.go\n" +
		"@@ -1,3 +1,4 @@\n" +
		" context\n" +
		"+++count;\n" +
		"+plain\n" +
		"---count;\n" +
		"-----\n"

	stats := parseDiffStats(diff)
	if stats.additions != 2 {
		t.Errorf("additions = %d, want 2 (+++count; and +plain are content; old code skipped +++count;)", stats.additions)
	}
	if stats.deletions != 2 {
		t.Errorf("deletions = %d, want 2 (---count; and ----- are content; old code skipped both)", stats.deletions)
	}
	if len(stats.files) != 1 || stats.files[0] != "count.go" {
		t.Errorf("files = %v, want [count.go]", stats.files)
	}
}

// ---- from zz_issue4442_test.go ----

func TestIssue4442_GuardedStripKeepsTSVContent(t *testing.T) {
	tsv := "101	hello world\n1337\tsecond row\n42\tthird row\n"
	if got := guardedStripAllLineNumberPrefixes(tsv); got != tsv {
		t.Fatalf("non-sequential TSV must pass through unchanged:\n got: %q\nwant: %q", got, tsv)
	}

	reader := "  1\treal code line\n  2\tmore code\n  3\ttail\n"
	stripped := guardedStripAllLineNumberPrefixes(reader)
	if strings.Contains(stripped, "\treal code") {
		t.Fatalf("majority-vote reader output must still strip: %q", stripped)
	}
}

func TestIssue4442_LineAlignedCount(t *testing.T) {
	file := "ab\ncd\n"
	if got := countLineAligned(file, "b\nc"); got != 0 {
		t.Fatalf("mid-line cross-line probe must not count, got %d", got)
	}
	if got := countLineAligned(file, "ab\ncd"); got != 1 {
		t.Fatalf("whole-line match must count, got %d", got)
	}
	if got := countLineAligned("x\nx\nx\n", "x"); got != 3 {
		t.Fatalf("single-line probe keeps plain count semantics, got %d", got)
	}
}

func TestIssue4442_LenientRecountTSVUnique(t *testing.T) {
	content := "101\thello world\n1337\tsecond row\n42\tthird row\n7\thello world\n"

	n, lines := lenientRecountRaw(content, "  2\t1337\tsecond row\n  3\t42\tthird row", "line-numbers-stripped")
	if n != 1 || len(lines) != 0 {
		t.Fatalf("unique block must recount as 1 occurrence (count-only branch returns no line list), got n=%d lines=%v", n, lines)
	}
}

// ---- from zz_issue4801b_test.go ----

func TestIssue4801B_CombinedSinglePlusConflictMarkerDetected(t *testing.T) {
	diff := "diff --cc file.txt\nindex 111..222 100644\n--- a/file.txt\n+++ b/file.txt\n" +
		"@@@ -1,3 -1,3 +1,3 @@@\n" +
		"  base line\n" +
		"+ <<<<<<< HEAD\n" +
		"+ >>>>>>> branch\n"
	issues := ScanStagedDiffForIssues(diff)
	found := false
	for _, iss := range issues {
		if strings.Contains(iss.Message, "conflict") || strings.Contains(iss.Message, "<<") {
			found = true
		}
	}
	if !found {
		t.Fatalf("single-plus combined conflict markers must be flagged; issues=%+v", issues)
	}
}

func TestIssue4801B_PlainHunkConflictMarkerStillDetected(t *testing.T) {
	diff := "diff --git a/f.txt b/f.txt\n--- a/f.txt\n+++ b/f.txt\n" +
		"@@ -1,2 +1,2 @@\n" +
		" ctx\n" +
		"+<<<<<<< HEAD\n"
	issues := ScanStagedDiffForIssues(diff)
	found := false
	for _, iss := range issues {
		if strings.Contains(iss.Message, "conflict") || strings.Contains(iss.Message, "<<") {
			found = true
		}
	}
	if !found {
		t.Fatalf("plain-hunk conflict marker must still be flagged; issues=%+v", issues)
	}
}

func TestIssue4801B_CombinedDoublePlusContentScanned(t *testing.T) {
	diff := "diff --cc file.txt\n--- a/file.txt\n+++ b/file.txt\n" +
		"@@@ -1,2 -1,2 +1,2 @@@\n" +
		"++<<<<<<< HEAD\n"
	issues := ScanStagedDiffForIssues(diff)
	found := false
	for _, iss := range issues {
		if strings.Contains(iss.Message, "conflict") || strings.Contains(iss.Message, "<<") {
			found = true
		}
	}
	if !found {
		t.Fatalf("double-plus combined conflict marker must be flagged; issues=%+v", issues)
	}
}

// ---- from zz_issue5748_test.go ----

// Regression guard for #5748: tool Result.Content that leads with a JSON
// value must stay parseable as that single value - downstream tests and
// tools Unmarshal either the whole Content (after TrimSpace) or its first
// line. The raw-text suffix append shape (json + "\nNote: ...") broke 4
// whole-content callers during the #5745 cycle before the #5746 rework;
// these tests pin the contract detector, the note-field envelope, and the
// two remediated producers (cron_create one-shot, swarm_task_create).

func TestIssue5748LeadingJSONViolationDetector(t *testing.T) {
	cases := []struct {
		name    string
		content string
		want    bool // want a violation reported
	}{
		{"pure object", "{\"ID\":\"j1\"}", false},
		{"pure array", "[1,2,3]", false},
		{"object trailing newline", "{\"ID\":\"j1\"}\n", false},
		{"object trailing mixed whitespace", "{\"ID\":\"j1\"} \n\t ", false},
		{"leading whitespace then object", "\n\t {\"ID\":\"j1\"}", false},
		{"plain text content", "Job j1 deleted\n", false},
		{"plain text starting with parens", "(one-shot: fires once)\n", false},
		{"empty content", "", false},
		{"whitespace only", "\n \t", false},
		// The #5745 regression shape: JSON payload with a raw text suffix.
		{"raw text suffix on new line", "{\"ID\":\"j1\"}\n(one-shot: fires once and is removed automatically)", true},
		{"raw text suffix same line", "{\"ID\":\"j1\"} created ok", true},
		{"raw text suffix after array", "[1,2]\nNote: blocked by uncompleted dependencies", true},
		{"leading whitespace object plus suffix", "\n {\"ID\":\"j1\"}\nnext fire: soon", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := LeadingJSONViolation(tc.content)
			if tc.want && got == "" {
				t.Errorf("LeadingJSONViolation(%q) = \"\", want a violation", tc.content)
			}
			if !tc.want && got != "" {
				t.Errorf("LeadingJSONViolation(%q) = %q, want none", tc.content, got)
			}
		})
	}
	// Malformed JSON-leading content reports a (different) violation so the
	// guard does not silently wave through unparseable payloads.
	if v := LeadingJSONViolation("{\"ID\":"); v == "" {
		t.Error("LeadingJSONViolation on malformed leading object should report a parse failure")
	}
}

func TestIssue5748JSONContentWithNoteEnvelope(t *testing.T) {
	payload := struct {
		ID        string
		Recurring bool
	}{"j1", false}

	out, err := jsonContentWithNote(payload, "(one-shot: fires once)\nnext fire: soon")
	if err != nil {
		t.Fatalf("jsonContentWithNote: %v", err)
	}
	if v := LeadingJSONViolation(out); v != "" {
		t.Fatalf("envelope violates its own contract: %s (content: %s)", v, out)
	}
	var got struct {
		ID        string
		Recurring bool
		Note      string
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("whole-content Unmarshal must work: %v (content: %s)", err, out)
	}
	if got.ID != "j1" || got.Recurring {
		t.Errorf("payload fields lost in envelope: %+v (content: %s)", got, out)
	}
	if got.Note != "(one-shot: fires once)\nnext fire: soon" {
		t.Errorf("note field mismatch: %q (content: %s)", got.Note, out)
	}

	// Empty note adds no field (recurring payloads keep their bare shape).
	bare, err := jsonContentWithNote(payload, "")
	if err != nil {
		t.Fatalf("jsonContentWithNote empty note: %v", err)
	}
	if strings.Contains(bare, "note") {
		t.Errorf("empty note must not add a note field: %s", bare)
	}
	if v := LeadingJSONViolation(bare); v != "" {
		t.Errorf("bare envelope violates contract: %s", v)
	}

	// Non-object payloads cannot carry the envelope field: refuse loudly.
	if _, err := jsonContentWithNote([]int{1, 2}, "note"); err == nil {
		t.Error("array payload must be rejected, got success")
	}

	// A payload that already carries a note field must not be overwritten.
	withNote := map[string]string{"note": "existing"}
	if _, err := jsonContentWithNote(withNote, "replacement"); err == nil {
		t.Error("existing note field must be rejected, got success")
	}
}

// Behavioral pin: the cron_create one-shot result (the exact #5745/#5746
// surface, note + next-fire echo + acknowledged-rollover warning) must
// Unmarshal as a whole, not just by first line. This fails at the pre-#5748
// tree, where the notes were raw-concatenated after the job JSON.
func TestIssue5748CronCreateOneShotWholeContentParses(t *testing.T) {
	s := cron.NewScheduler(func(string, bool) {}, "")
	defer s.Shutdown()
	tool := CronCreateTool{Scheduler: s}

	result, err := tool.Execute(context.Background(), json.RawMessage(
		"{\"cron\": \"0 0 * * *\", \"prompt\": \"tonight follow-up\", \"one_shot\": true, \"tomorrow\": true}"))
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("acknowledged one-shot create must succeed, got: %s", result.Content)
	}
	if v := LeadingJSONViolation(result.Content); v != "" {
		t.Fatalf("cron_create violates the leading-JSON contract: %s (content: %s)", v, result.Content)
	}
	var job struct {
		ID   string
		Note string
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(result.Content)), &job); err != nil {
		t.Fatalf("whole-content Unmarshal must succeed (raw suffix appends break it): %v\ncontent: %s", err, result.Content)
	}
	if job.ID == "" {
		t.Fatalf("created job JSON missing ID: %s", result.Content)
	}
	for _, want := range []string{
		"(one-shot: fires once and is removed automatically",
		"next fire: ",
		"WARNING: same-day overshoot accepted via tomorrow=true",
	} {
		if !strings.Contains(result.Content, want) {
			t.Errorf("create result should still carry %q, got: %s", want, result.Content)
		}
	}
}

// Behavioral pin: the swarm_task_create blocked-dependency result must
// Unmarshal as a whole. This fails at the pre-#5748 tree, where the blocked
// note was raw-concatenated after the task JSON.
func TestIssue5748SwarmCreateBlockedWholeContentParses(t *testing.T) {
	mgr := swarmTestManager(t)
	team := mgr.CreateTeam("5748", "leader")
	tm, err := mgr.EnsureTaskManager(team.ID)
	if err != nil {
		t.Fatal(err)
	}
	dep := tm.Create("prerequisite", "", "", nil)

	createTool := SwarmTaskCreateTool{Manager: mgr}
	ci, _ := json.Marshal(map[string]interface{}{
		"team_id":     team.ID,
		"subject":     "downstream",
		"description": "needs the prerequisite done first",
		"depends_on":  []string{dep.ID},
	})
	cr, err := createTool.Execute(context.Background(), ci)
	if err != nil {
		t.Fatal(err)
	}
	if cr.IsError {
		t.Fatalf("create with depends_on failed: %s", cr.Content)
	}
	if v := LeadingJSONViolation(cr.Content); v != "" {
		t.Fatalf("swarm_task_create violates the leading-JSON contract: %s (content: %s)", v, cr.Content)
	}
	var created struct {
		ID   string
		Note string
	}
	if err := json.Unmarshal([]byte(cr.Content), &created); err != nil {
		t.Fatalf("whole-content Unmarshal must succeed (raw suffix appends break it): %v\ncontent: %s", err, cr.Content)
	}
	if created.ID == "" {
		t.Fatalf("created task JSON missing ID: %s", cr.Content)
	}
	if !strings.Contains(created.Note, "blocked by uncompleted dependencies") {
		t.Errorf("blocked-state note must live in the JSON note field, got: %s", cr.Content)
	}
}

// Recurring cron_create keeps the bare job JSON shape (no note field).
func TestIssue5748CronCreateRecurringStaysBareJSON(t *testing.T) {
	s := cron.NewScheduler(func(string, bool) {}, "")
	defer s.Shutdown()
	tool := CronCreateTool{Scheduler: s}

	result, err := tool.Execute(context.Background(), json.RawMessage(
		"{\"cron\": \"*/5 * * * *\", \"prompt\": \"loop\", \"recurring\": true}"))
	if err != nil {
		t.Fatal(err)
	}
	if result.IsError {
		t.Fatalf("recurring create failed: %s", result.Content)
	}
	if v := LeadingJSONViolation(result.Content); v != "" {
		t.Fatalf("recurring create violates contract: %s (content: %s)", v, result.Content)
	}
	if strings.Contains(result.Content, "note") {
		t.Errorf("recurring create should not carry a note field: %s", result.Content)
	}
	var job struct {
		ID        string
		Recurring bool
	}
	if err := json.Unmarshal([]byte(strings.TrimSpace(result.Content)), &job); err != nil {
		t.Fatalf("whole-content Unmarshal must succeed: %v (content: %s)", err, result.Content)
	}
	if !job.Recurring {
		t.Errorf("recurring=true must create a recurring job: %s", result.Content)
	}
}
