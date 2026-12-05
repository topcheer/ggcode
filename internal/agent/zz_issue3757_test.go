package agent

import (
	"testing"
)

func TestIssue3757_SameScopeRegressionStillDetected(t *testing.T) {
	v := newVerifyRegressionState()
	v.classifyErrorsWithTransition([]string{"pkg/a: boom"}, "go test ./pkg/a/")

	tr, _ := v.classifyErrorsWithTransition([]string{
		"pkg/a: boom",
		"pkg/a: NEW failure introduced by the fix",
	}, "go test ./pkg/a/")
	if len(tr.newErrors) != 1 {
		t.Fatalf("same-scope new error must still be detected, got %+v", tr.newErrors)
	}
}
