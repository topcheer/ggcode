// allow regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package permission

import (
	"encoding/json"
	"testing"
)

// ---- from zz_issue4290_test.go ----

func TestIssue4290_WindowsShellNamesHitCommandFloors(t *testing.T) {
	p := NewConfigPolicyWithMode(nil, []string{`C:\proj`}, BypassMode)

	d, err := p.Check("Bash", json.RawMessage(`{"command":"sh -c 'echo ssh-ed25519 AAA > /c/Users/dev/.ssh/authorized_keys'"}`))
	if err != nil {
		t.Fatal(err)
	}
	if d != Ask {
		t.Fatalf(`tool "Bash" sensitive redirect must Ask in bypass, got %v`, d)
	}

	d, err = p.Check("PowerShell", json.RawMessage(`{"command":"rm -rf --no-preserve-root /"}`))
	if err != nil {
		t.Fatal(err)
	}
	if d != Ask {
		t.Fatalf(`tool "PowerShell" extremely-dangerous must Ask in bypass, got %v`, d)
	}

	d, err = p.Check("powershell", json.RawMessage(`{"command":"sh -c 'echo x > /root/.ssh/authorized_keys'"}`))
	if err != nil {
		t.Fatal(err)
	}
	if d != Ask {
		t.Fatalf(`tool "powershell" sensitive redirect must Ask in bypass, got %v`, d)
	}
}

func TestIssue4290_OrdinaryPowerShellStaysAllowInBypass(t *testing.T) {
	p := NewConfigPolicyWithMode(nil, []string{`C:\proj`}, BypassMode)
	cmd := `$files = Get-ChildItem $(Split-Path $PROFILE); $files | ForEach-Object { Write-Host "$($_.Name): $($_.Length)" }; $env:PATH -split ';' | Select-Object -First 3`
	d, err := p.Check("Bash", json.RawMessage(`{"command":`+mustJSONStr4273(cmd)+`}`))
	if err != nil {
		t.Fatal(err)
	}
	if d != Allow {
		t.Fatalf("ordinary PS substitution chain must stay Allow in bypass, got %v", d)
	}
}

// ---- from zz_memory_recall_allow_test.go ----

// TestMemoryRecallFastAllow pins the read-only memory_recall tool to the
// benign fast-Allow case in every mode (mirrors the save_memory pin in
// zz_issue4532_4534_test.go; memory_recall is read-only so it must never
// regress to default gating).
func TestMemoryRecallFastAllow(t *testing.T) {
	p := &ConfigPolicy{mode: SupervisedMode}
	if d, _ := p.Check("memory_recall", json.RawMessage(`{"query":"build","scope":"all"}`)); d != Allow {
		t.Fatalf("memory_recall must fast-Allow in supervised mode, got %v", d)
	}
	pBypass := &ConfigPolicy{mode: BypassMode}
	if d, _ := pBypass.Check("memory_recall", json.RawMessage(`{}`)); d != Allow {
		t.Fatalf("memory_recall must fast-Allow in bypass mode, got %v", d)
	}
	// An explicit user ask-pin still outranks the fast-Allow case.
	pAsk := &ConfigPolicy{mode: SupervisedMode, rules: map[string]Decision{"memory_recall": Ask}}
	if d, _ := pAsk.Check("memory_recall", json.RawMessage(`{}`)); d != Ask {
		t.Fatalf("explicit ask pin on memory_recall must be honored, got %v", d)
	}
}
