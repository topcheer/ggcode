// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package agentruntime

import (
	"os"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
)

// ---- from zz_sa65_fault_wiring_test.go ----

func TestSA65FaultWrapAnchor(t *testing.T) {
	raw, err := os.ReadFile("model_switch.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	tapeIdx := strings.Index(src, "WrapLLMTapeFromEnv(prov)")
	faultIdx := strings.Index(src, "WrapLLMFaultFromEnv(prov)")
	if tapeIdx < 0 || faultIdx < 0 {
		t.Fatal("both tape and fault wrap calls must exist in ApplyProviderToAgent")
	}
	if faultIdx < tapeIdx {
		t.Fatal("fault wrap must come AFTER the tape wrap (fault outermost: agent receives perturbed stream, tape pristine)")
	}
	window := src[maxSA65(0, faultIdx-500) : faultIdx+40]
	if !strings.Contains(window, "alreadyFaulted := prov.(*provider.FaultProvider)") {
		t.Fatal("fault wrap must be gated on *FaultProvider identity (hot-switch idempotency)")
	}
}

func maxSA65(a, b int) int {
	if a > b {
		return a
	}
	return b
}

var _ = provider.WrapLLMFaultFromEnv

// ---- from zz_shared_ws_probe_test.go ----

func TestSharedWorkspaceProbeInjectedIntoPrompts(t *testing.T) {
	SetSharedWorkspaceProbe(func() string {
		return "## SHARED WORKSPACE — CONCURRENT AGENTS ACTIVE\npeer-x is here"
	})
	t.Cleanup(func() { SetSharedWorkspaceProbe(nil) })

	t.Run("sub agent prompt", func(t *testing.T) {
		got := BuildSubAgentSystemPrompt(SubAgentPromptContext{WorkingDir: "/tmp/x"}, "", "")
		if !strings.Contains(got, "SHARED WORKSPACE — CONCURRENT AGENTS ACTIVE") || !strings.Contains(got, "peer-x") {
			t.Fatalf("sub-agent prompt missing shared-workspace alert, tail:\n%s", lastLines(got, 5))
		}
	})
	t.Run("no probe = unchanged", func(t *testing.T) {
		SetSharedWorkspaceProbe(nil)
		got := BuildSubAgentSystemPrompt(SubAgentPromptContext{WorkingDir: "/tmp/x"}, "", "")
		if strings.Contains(got, "SHARED WORKSPACE") {
			t.Fatal("prompt must not mention shared workspace without a probe")
		}
	})
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
