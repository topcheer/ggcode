// system regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agent

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/context"
	"github.com/topcheer/ggcode/internal/provider"
)

// ---- from zz_issue5767_test.go ----

var issue5767Bash4OnlyConstructs = []struct {
	name string
	re   *regexp.Regexp
}{
	{"mapfile builtin", regexp.MustCompile(`(^|[[:space:];])mapfile[[:space:]]`)},
	{"readarray builtin", regexp.MustCompile(`(^|[[:space:];])readarray[[:space:]]`)},
	{"associative array declare -A", regexp.MustCompile(`(^|[[:space:];])declare[[:space:]]+-[A-Za-z]*A`)},
	{"coproc keyword", regexp.MustCompile(`(^|[[:space:];])coproc[[:space:]]`)},
	{"case-modifier expansion ${var,,}/${var^^}", regexp.MustCompile(`\$\{[a-zA-Z_][a-zA-Z0-9_]*(,,|\^\^)`)},
	{"append-both redirect &>>", regexp.MustCompile(`&>>`)},
}

// issue5767StripComments removes full-line comments so explanatory prose
// mentioning a construct name (e.g. "has no mapfile") does not trip the scan.
func issue5767StripComments(script string) string {
	var kept []string
	for _, line := range strings.Split(script, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

func issue5767FindRepoRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	for i := 0; i < 8; i++ {
		if fi, err := os.Stat(filepath.Join(dir, ".githooks")); err == nil && fi.IsDir() {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	t.Skip(".githooks not found above test cwd - hook contract does not apply outside the repo checkout")
	return ""
}

func TestIssue5767GitHooksAvoidBash4OnlyConstructs(t *testing.T) {
	root := issue5767FindRepoRoot(t)
	entries, err := os.ReadDir(filepath.Join(root, ".githooks"))
	if err != nil {
		t.Fatalf("read .githooks: %v", err)
	}
	checked := 0
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(root, ".githooks", e.Name()))
		if err != nil {
			t.Fatalf("read hook %s: %v", e.Name(), err)
		}
		code := issue5767StripComments(string(raw))
		checked++
		for _, c := range issue5767Bash4OnlyConstructs {
			if loc := c.re.FindStringIndex(code); loc != nil {
				lineNo := 1 + strings.Count(code[:loc[0]], "\n")
				t.Errorf(".githooks/%s:%d uses bash>=4-only construct [%s] - stock macOS /bin/bash is 3.2 and fails here (#5767)",
					e.Name(), lineNo, c.name)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no hook scripts found under .githooks")
	}
}

func TestIssue5767HooksParseAndPatternRunsUnderSystemBash(t *testing.T) {
	if _, err := os.Stat("/bin/bash"); err != nil {
		t.Skip("/bin/bash not present")
	}
	root := issue5767FindRepoRoot(t)

	verOut, err := exec.Command("/bin/bash", "-c", "echo ${BASH_VERSION%%.*}").Output()
	if err != nil {
		t.Fatalf("probe system bash version: %v", err)
	}
	major, err := strconv.Atoi(strings.TrimSpace(string(verOut)))
	if err != nil {
		t.Fatalf("parse system bash version %q: %v", verOut, err)
	}

	entries, _ := os.ReadDir(filepath.Join(root, ".githooks"))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		hookPath := filepath.Join(root, ".githooks", e.Name())
		if out, err := exec.Command("/bin/bash", "-n", hookPath).CombinedOutput(); err != nil {
			t.Errorf(".githooks/%s fails syntax check under system bash %d: %v\n%s", e.Name(), major, err, out)
		}
	}

	// The portable replacement for `mapfile -t arr < <(cmd)`: prove the exact
	// pattern used by the fixed hook collects every line under the system bash
	// (darwin = 3.2, the version that lacked mapfile and caused #5767).
	script := `set -euo pipefail
staged_go_files=()
while IFS= read -r f; do
  [[ -n "${f}" ]] && staged_go_files+=("${f}")
done < <(printf 'a.go\nb.go\n')
echo "${#staged_go_files[@]}"`
	out, err := exec.Command("/bin/bash", "-c", script).CombinedOutput()
	if err != nil {
		t.Fatalf("portable staged-file loop under /bin/bash %d: %v\n%s", major, err, out)
	}
	if got := strings.TrimSpace(string(out)); got != "2" {
		t.Errorf("portable staged-file loop under /bin/bash %d collected %s lines, want 2", major, got)
	}
}

// ---- from zz_issue5892_round2_test.go ----

// TestAppendStableSystemSectionRidesAssembly: #5892 round-2 - stable
// content (project-memory hints) must ride the assembled head via
// AppendStableSystemSection, never land as a bare system-role message at
// the head position. Bare landing forced a full-rewrite on first assembly
// for every agent (main + sub-agents + teammates).
func TestAppendStableSystemSectionRidesAssembly(t *testing.T) {
	cm := context.NewManager(128000)
	a := &Agent{
		contextManager:       cm,
		baseSystemPrompt:     "base",
		stableSystemSections: []string{},
	}

	// Stable section before any assembly: no head written at all.
	a.AppendStableSystemSection("PROJECT MEMORY HINT")
	msgs := cm.Messages()
	if len(msgs) != 0 {
		t.Fatalf("stable section must not write the head directly, got %d msgs", len(msgs))
	}

	// First assembly carries base + temporal + stable section in ONE write.
	a.maybeInjectStableSystemHead()
	msgs = cm.Messages()
	if len(msgs) == 0 || msgs[0].Role != "system" {
		t.Fatalf("expected system head after assembly, got %d msgs", len(msgs))
	}
	head := systemTextOf(msgs[0])
	for _, want := range []string{"base", "Current date/time", "PROJECT MEMORY HINT"} {
		if !strings.Contains(head, want) {
			t.Fatalf("assembled head missing %q", want)
		}
	}
	_ = provider.Message{}
}

// ---- from zz_issue5892_test.go ----

func systemTextOf(m provider.Message) string {
	var b strings.Builder
	for _, blk := range m.Content {
		if blk.Type == "text" {
			b.WriteString(blk.Text)
		}
	}
	return b.String()
}

// TestUpdateSystemPromptNoDirectHeadWrite: #5892 drift finding - the
// UpdateSystemPrompt path must NOT write the head directly; it only
// invalidates the injection cache so the next run's
// maybeInjectStableSystemHead reassembles through the single canonical
// path (with temporal anchor + headParts). Direct writes made the head
// oscillate between bare-base and assembled forms, invalidating the
// cached prefix twice per base change.
func TestUpdateSystemPromptNoDirectHeadWrite(t *testing.T) {
	cm := context.NewManager(128000)
	a := &Agent{
		contextManager:   cm,
		baseSystemPrompt: "base-v1",
	}

	// Prime the head via the canonical assembly path.
	a.maybeInjectStableSystemHead()
	msgs := cm.Messages()
	if len(msgs) == 0 || msgs[0].Role != "system" {
		t.Fatalf("expected a system head after assembly, got %d msgs", len(msgs))
	}
	before := systemTextOf(msgs[0])

	// UpdateSystemPrompt must not change the head in place.
	a.UpdateSystemPrompt("base-v2")
	msgs = cm.Messages()
	if len(msgs) == 0 {
		t.Fatal("head vanished")
	}
	after := systemTextOf(msgs[0])
	if after != before {
		t.Fatalf("UpdateSystemPrompt must not rewrite the head directly:\nbefore=%q\nafter=%q", before, after)
	}
	if strings.Contains(after, "base-v2") {
		t.Fatal("new base must not appear in the head before re-assembly")
	}

	// The cache invalidation must let the next assembly pick up base-v2.
	a.maybeInjectStableSystemHead()
	msgs = cm.Messages()
	final := systemTextOf(msgs[0])
	if !strings.Contains(final, "base-v2") {
		t.Fatal("next assembly must carry the updated base")
	}
	if !strings.Contains(final, "Current date/time") {
		t.Fatal("canonical assembly must keep the temporal anchor prefix")
	}
	if final == after {
		t.Fatal("assembly after invalidation should differ from stale head")
	}
}

// ---- from zz_system_message_guard_test.go ----

// systemMessageAllowlist names every place in this package allowed to construct
// a `provider.Message{Role: "system"}`. Anything not listed here ships a system
// turn into a conversation the provider will reorder.
//
// Why this is enforced mechanically: openai-compatible adapters call
// provider.MergeSystemMessages, which folds EVERY system message's blocks into
// messages[0]. A system message appended mid-conversation therefore lands at the
// HEAD, rewriting the cached prefix and invalidating the entire conversation
// behind it. Two real regressions came from exactly this:
//
//   - deferred path-scoped project memory injected as a system message before
//     every model call (measured: 93 injections in one turn, 17% cache hit rate)
//   - the per-turn turn-impact report and env-drift warning, rewriting the head
//     at every turn boundary
//
// Per-prompt/per-turn content belongs in the user turn's volatile tail via
// Agent.queueTurnContext + Agent.renderVolatileTurnContext, or in the stable head
// via Agent.AppendStableSystemSection when it is genuinely session-stable.
var systemMessageAllowlist = map[string]string{
	"agent.go:NewAgent": "construction-time system prompt (written once per agent)",
	"agent_prompt_inject.go:maybeInjectStableSystemHead": "the single stable head writer (#5807/#5892)",
	"autopilot_strategist.go:runAutopilotStrategist":     "isolated one-shot strategist call, own message slice",
	"evaluator.go:runAdversarialEvaluator":               "isolated one-shot evaluator call, own message slice",
	"ratchet.go:ProcessErrorsWithLLM":                    "isolated one-shot ratchet call, own message slice",
	"verify.go:llmDecideVerifyCommand":                   "isolated one-shot verify call, own message slice",
}

// TestNoStraySystemMessages is a source-level guard: it parses this package and
// fails when a system-role message literal appears outside the allowlist.
func TestNoStraySystemMessages(t *testing.T) {
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate source dir")
	}
	dir := filepath.Dir(thisFile)

	files, err := filepath.Glob(filepath.Join(dir, "*.go"))
	if err != nil {
		t.Fatalf("glob: %v", err)
	}

	fset := token.NewFileSet()
	var offenders []string
	seen := map[string]bool{}

	for _, path := range files {
		base := filepath.Base(path)
		if strings.HasSuffix(base, "_test.go") {
			continue
		}
		af, parseErr := parser.ParseFile(fset, path, nil, 0)
		if parseErr != nil {
			t.Fatalf("parse %s: %v", base, parseErr)
		}
		enclosing := ""
		ast.Inspect(af, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.FuncDecl:
				enclosing = x.Name.Name
			case *ast.CompositeLit:
				if !literalSetsSystemRole(x) {
					return true
				}
				key := base + ":" + enclosing
				seen[key] = true
				if _, allowed := systemMessageAllowlist[key]; !allowed {
					pos := fset.Position(x.Pos())
					offenders = append(offenders, pos.String())
				}
			}
			return true
		})
	}

	if len(offenders) > 0 {
		t.Fatalf("system-role message outside the allowlist (it will be folded into messages[0] "+
			"by MergeSystemMessages and invalidate the provider prefix cache):\n  %s\n\n"+
			"Use Agent.queueTurnContext for per-turn content, or "+
			"Agent.AppendStableSystemSection for session-stable content. If this really is an "+
			"isolated one-shot call, add it to systemMessageAllowlist with a reason.",
			strings.Join(offenders, "\n  "))
	}

	// Stale allowlist entries hide the next regression: an allowed site that
	// disappeared should not silently stay "approved".
	var stale []string
	for key := range systemMessageAllowlist {
		if !seen[key] {
			stale = append(stale, key)
		}
	}
	if len(stale) > 0 {
		t.Fatalf("stale systemMessageAllowlist entries (site moved or removed): %s", strings.Join(stale, ", "))
	}
}

func literalSetsSystemRole(lit *ast.CompositeLit) bool {
	for _, el := range lit.Elts {
		kv, ok := el.(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		key, ok := kv.Key.(*ast.Ident)
		if !ok || key.Name != "Role" {
			continue
		}
		val, ok := kv.Value.(*ast.BasicLit)
		if !ok || val.Kind != token.STRING {
			continue
		}
		if s, unqErr := strconv.Unquote(val.Value); unqErr == nil && s == "system" {
			return true
		}
	}
	return false
}
