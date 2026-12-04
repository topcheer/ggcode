package agent

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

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
