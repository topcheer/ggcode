// matrix regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package im

import (
	"go/ast"
	"go/parser"
	"go/token"
	"math"
	"strings"
	"testing"
	"time"
)

// ---- from zz_issue2823_test.go ----

func TestIssue2823MatrixUsesSentinelComparison(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "matrix_adapter.go", nil, 0)
	if err != nil {
		t.Fatalf("parse matrix_adapter.go: %v", err)
	}

	brokenLiteral := "\"no session bound\""
	hasErrorsIsSentinel := false
	ast.Inspect(f, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.BasicLit:
			if node.Kind == token.STRING && node.Value == brokenLiteral {
				t.Errorf("broken error-text literal %s still present at %s", brokenLiteral, fset.Position(node.Pos()))
			}
		case *ast.CallExpr:
			if sel, ok := node.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Is" && len(node.Args) == 2 {
				if id, ok := node.Args[1].(*ast.Ident); ok && id.Name == "ErrNoSessionBound" {
					hasErrorsIsSentinel = true
				}
			}
		}
		return true
	})
	if !hasErrorsIsSentinel {
		t.Error("matrix_adapter.go must use errors.Is(err, ErrNoSessionBound) for the no-bound-session case")
	}
}

// ---- from zz_issue4769_test.go ----

func TestIssue4769_MatrixChunkMarkdownByteBudget(t *testing.T) {

	cjk := strings.Repeat("中", 90000)
	chunks := matrixChunkMarkdown(cjk)
	if len(chunks) < 2 {
		t.Fatalf("90K CJK runes must split, got %d chunks", len(chunks))
	}
	for i, c := range chunks {
		if n := len(c); n*2+2048 > matrixMaxEventByteBudget {
			t.Fatalf("chunk %d exceeds byte budget: %d bytes (pair %d+2048 vs %d)", i, n, n*2, matrixMaxEventByteBudget)
		}
	}
	if got := strings.Count(strings.Join(chunks, ""), "中"); got != 90000 {
		t.Fatalf("content loss: %d/90000 runes survived", got)
	}
}

func TestIssue4769_MatrixChunkMarkdownAsciiConverges(t *testing.T) {
	ascii := strings.Repeat("a", 200000)
	chunks := matrixChunkMarkdown(ascii)
	if len(chunks) == 0 {
		t.Fatal("no chunks")
	}
	for i, c := range chunks {
		if n := len(c); n*2+2048 > matrixMaxEventByteBudget {
			t.Fatalf("ascii chunk %d exceeds byte budget: %d", i, n)
		}
	}
	if got := strings.Count(strings.Join(chunks, ""), "a"); got != 200000 {
		t.Fatalf("content loss: %d/200000", got)
	}
}

func TestIssue4769_MatrixChunkMarkdownTerminates(t *testing.T) {
	out := matrixChunkMarkdown(strings.Repeat("中", 5))
	if len(out) == 0 || strings.Join(out, "") == "" {
		t.Fatal("degenerate input must still yield chunks")
	}
}

// ---- from zz_issue664_test.go ----

func TestMatrixRetryAfterClamp(t *testing.T) {
	tests := []struct {
		name string
		ms   float64
		want time.Duration
	}{
		{"normal value passes through", 250, 250 * time.Millisecond},
		{"small value", 1, time.Millisecond},
		{"exactly at cap", float64(matrixRetryAfterMaxMS), time.Duration(matrixRetryAfterMaxMS) * time.Millisecond},
		{"just above cap clamps", float64(matrixRetryAfterMaxMS) + 1, 24 * time.Hour},
		{"overflow-sized value clamps (was negative wrap)", 9.3e12, 24 * time.Hour},
		{"far overflow clamps", 1e18, 24 * time.Hour},
		{"+Inf clamps (was negative wrap)", math.Inf(1), 24 * time.Hour},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := matrixRetryAfter(tt.ms)
			if got != tt.want {
				t.Errorf("matrixRetryAfter(%v): got %v, want %v", tt.ms, got, tt.want)
			}
			if got <= 0 {
				t.Errorf("matrixRetryAfter(%v) must never be non-positive (would zero out backoff): got %v", tt.ms, got)
			}
		})
	}
}

func TestMatrixRetryAfterOverflowRegression(t *testing.T) {

	ms := float64(9.3e12)
	raw := time.Duration(ms) * time.Millisecond
	if raw > 0 {
		t.Fatalf("precondition failed: raw conversion of 9.3e12ms should wrap negative on this platform, got %v", raw)
	}
	got := matrixRetryAfter(ms)
	if got != 24*time.Hour {
		t.Errorf("clamped duration: got %v, want 24h", got)
	}
}
