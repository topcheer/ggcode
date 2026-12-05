package tool

import (
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/lsp"
)

func TestDiffAgainstBaseline_BaselineConsumed(t *testing.T) {
	path := "/test/consumed.go"
	baseline := []lsp.Diagnostic{
		{Severity: 1, Message: "error A", Range: lsp.Range{Start: lsp.Position{Line: 5}}},
	}

	diagBaselineMu.Lock()
	diagBaselines[path] = baselineSnapshot{
		counts: newDiagCounts(baseline),
		total:  1,
	}
	diagBaselineMu.Unlock()

	diffAgainstBaseline(path, baseline)

	_, _, hasBaseline := diffAgainstBaseline(path, baseline)
	if hasBaseline {
		t.Error("expected baseline to be consumed after first diff")
	}
}

func TestFormatNewDiagnostics_WithNewErrors(t *testing.T) {
	diags := []lsp.Diagnostic{
		{Severity: 1, Message: "undefined: foo", Range: lsp.Range{Start: lsp.Position{Line: 9}}},
		{Severity: 2, Message: "unused: bar", Range: lsp.Range{Start: lsp.Position{Line: 14}}},
	}
	result := formatNewDiagnostics(diags, 0)
	if !strings.Contains(result, "[New Diagnostics") {
		t.Error("expected 'New Diagnostics' header")
	}
	if !strings.Contains(result, "undefined: foo") {
		t.Error("expected new error message")
	}
	if !strings.Contains(result, "unused: bar") {
		t.Error("expected new warning message")
	}
}

func TestFormatNewDiagnostics_OnlyResolved(t *testing.T) {
	result := formatNewDiagnostics(nil, 3)
	if !strings.Contains(result, "resolved") {
		t.Errorf("expected 'resolved' message, got: %s", result)
	}
	if strings.Contains(result, "New Diagnostics") {
		t.Error("should not show New Diagnostics header when no new issues")
	}
}

func TestFormatNewDiagnostics_Empty(t *testing.T) {
	result := formatNewDiagnostics(nil, 0)
	if result != "" {
		t.Errorf("expected empty string for no diags, got: %s", result)
	}
}

func TestClearDiagnosticBaseline(t *testing.T) {
	path := "/test/clear.go"
	diagBaselineMu.Lock()
	diagBaselines[path] = baselineSnapshot{counts: diagCounts{}, total: 1}
	diagBaselineMu.Unlock()

	ClearDiagnosticBaseline(path)

	diagBaselineMu.Lock()
	_, exists := diagBaselines[path]
	diagBaselineMu.Unlock()
	if exists {
		t.Error("expected baseline to be cleared")
	}
}

func TestNewDiagCounts(t *testing.T) {
	diags := []lsp.Diagnostic{
		{Severity: 1, Message: "error A"},
		{Severity: 1, Message: "error A"},
		{Severity: 2, Message: "warning B"},
	}
	dc := newDiagCounts(diags)
	if dc[diagEntry{severity: 1, message: "error A"}] != 2 {
		t.Error("expected count 2 for duplicate error A")
	}
	if dc[diagEntry{severity: 2, message: "warning B"}] != 1 {
		t.Error("expected count 1 for warning B")
	}
}

func TestDiffAgainstBaseline_NoBaseline(t *testing.T) {
	diags := []lsp.Diagnostic{
		{Severity: 1, Message: "undefined: foo", Range: lsp.Range{Start: lsp.Position{Line: 10}}},
	}
	newDiags, resolved, hasBaseline := diffAgainstBaseline("/nonexistent/file.go", diags)
	if hasBaseline {
		t.Error("expected hasBaseline=false when no baseline stored")
	}

	if len(newDiags) != 1 {
		t.Errorf("expected 1 new diag, got %d", len(newDiags))
	}
	if resolved != 0 {
		t.Errorf("expected 0 resolved, got %d", resolved)
	}
}
