package agentruntime

import (
	"testing"
)

func TestPushTunnelSubagentTextUsesSharedIDs(t *testing.T) {
	if got := TunnelSubagentTextID("1"); got != "sa-1" {
		t.Fatalf("text id = %q", got)
	}
	if got := TunnelSubagentReasoningID("1"); got != "sa-1-reasoning" {
		t.Fatalf("reasoning id = %q", got)
	}
}
