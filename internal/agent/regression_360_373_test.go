package agent

import (
	"testing"
	"time"
)

func TestSuccessDeclare_DoneIdentifierNotDeclaration(t *testing.T) {
	s := newSuccessDeclareState()
	s.recordAssistantText("I renamed the helper func done() to finish() and fixed wg.done() missing its defer.", 0)
	s.recordToolCall()
	s.recordToolCall()

	if s.declarationIter != -1 {
		t.Errorf("code identifier done()/wg.done() must not record a declaration, got declarationIter=%d", s.declarationIter)
	}
}

func TestSuccessDeclare_PlainDoneStillDeclares(t *testing.T) {
	s := newSuccessDeclareState()
	s.recordAssistantText("The build passes and tests are green. Done.", 1)
	s.recordToolCall()
	s.recordToolCall()

	if s.declarationIter != 1 {
		t.Errorf("plain 'done.' should record declaration at iter 1, got %d", s.declarationIter)
	}
}

func TestComputeAdaptiveTimeout_UnderMinSamplesUsesCategoryDefault(t *testing.T) {
	lt := NewLatencyTracker()

	lt.RecordAndCheck("grep", 50*time.Millisecond)
	got := lt.computeAdaptiveTimeout("grep")
	if got != categoryDefaultTimeout(classifyTool("grep")) {
		t.Errorf("single sample: expected category default, got %v", got)
	}
}

func TestComputeAdaptiveTimeout_MinSamplesThenTightens(t *testing.T) {
	lt := NewLatencyTracker()
	for i := 0; i < adaptiveMinSamples; i++ {
		lt.RecordAndCheck("grep", 50*time.Millisecond)
	}
	got := lt.computeAdaptiveTimeout("grep")

	if got != adaptiveTimeoutFloor {
		t.Errorf("after %d samples expected floor %v, got %v", adaptiveMinSamples, adaptiveTimeoutFloor, got)
	}
}

func TestCausalAttribution_SourceReadNotFailure(t *testing.T) {
	s := newCausalAttributionState()
	s.recordEdit("edit_file", "internal/x/a.go", 1)

	out := s.attributeFailure("func f() error {\n\treturn fmt.Errorf(\"failed to connect\")\n}\n")
	if out != nil {
		t.Errorf("source dump must not trigger failure attribution, got: %+v", out.step)
	}
}
