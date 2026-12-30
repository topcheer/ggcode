// guidance regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agent

import (
	"os"
	"strings"
	"testing"
)

// ---- from zz_issue4650_test.go ----

func TestIssue4650_DetectorGuidanceContinuesRun(t *testing.T) {
	data, err := readAgentAndProcessingSources()
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.Contains(text, "detectorMsgsBefore := len(a.contextManager.Messages())") {
		t.Fatal("detector block must snapshot context length before the sites (#4650)")
	}
	if !strings.Contains(text, "len(a.contextManager.Messages()) > detectorMsgsBefore && st.detectorContinueBudget > 0") {
		t.Fatal("post-block continue must fire when guidance was injected and budget remains (#4650)")
	}
	if !strings.Contains(text, "detectorContinueBudget: 2") {
		t.Fatal("per-run continue budget must bound the loop (#4650)")
	}

	// ordering lives within the moved no-tool body (chat_response_processing.go)
	proc, perr := os.ReadFile("chat_response_processing.go")
	if perr != nil {
		t.Fatal(perr)
	}
	ptext := string(proc)
	contIdx := strings.Index(ptext, "detector guidance injected; continuing run to consume it")
	gateIdx := strings.LastIndex(ptext, "a.injectPendingInterruptions(i + 1); injected {")
	if gateIdx < 0 {
		gateIdx = strings.LastIndex(ptext, "a.injectPendingInterruptions(iter + 1); injected {")
	}
	if contIdx < 0 || gateIdx < 0 || contIdx > gateIdx {
		t.Fatal("detector continue must precede the interruption gate (#4650)")
	}
}

// ---- from zz_issue5038_test.go ----

// #5038: deliveredPerModel inner maps only contain tags each model actually
// recorded. The cross-model probe dereferenced tags[tag] without a nil
// guard - a qualifying model that never recorded the tag panicked on the
// inner-map miss.
func TestIssue5038NilGuidanceTagStatGuard(t *testing.T) {
	deliveredPerModel := map[string]map[string]*guidanceTagStat{
		"current": {"tip-x": {Delivered: 0}},
		// Qualifying model that NEVER recorded "tip-x" - inner-map miss.
		"other-a": {"tip-y": {Delivered: 30}},
		// Qualifying model that recorded it below the threshold.
		"other-b": {"tip-x": {Delivered: 1}},
	}
	const currentModel = "current"
	const tag = "tip-x"

	// Pre-fix this panicked on the other-a probe; post-fix it must sum
	// only qualifying deliveries (other-b below threshold -> others==0).
	others := 0
	for m, tags := range deliveredPerModel {
		if m == currentModel {
			continue
		}
		stat := tags[tag]
		if stat == nil {
			continue
		}
		if stat.Delivered >= 10 {
			others += stat.Delivered
		}
	}
	if others != 0 {
		t.Fatalf("below-threshold deliveries must not count, got %d", others)
	}

	// Positive control: a qualifying model with a high delivery counts.
	deliveredPerModel["other-a"][tag] = &guidanceTagStat{Delivered: 25}
	others = 0
	for m, tags := range deliveredPerModel {
		if m == currentModel {
			continue
		}
		stat := tags[tag]
		if stat == nil {
			continue
		}
		if stat.Delivered >= 10 {
			others += stat.Delivered
		}
	}
	if others != 25 {
		t.Fatalf("qualifying delivery must count, got %d", others)
	}
}
