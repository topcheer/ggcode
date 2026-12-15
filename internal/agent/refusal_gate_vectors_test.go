package agent

import (
	"encoding/json"
	"strings"
	"testing"
)

// commandArgs is a run_command call's arguments for a command.
func commandArgs(cmd string) string {
	b, _ := json.Marshal(map[string]string{"command": cmd})
	return string(b)
}

// The gate's target matching must not be bypassed by a command that reaches
// the refused path through a pipe, a compound or a shell on stdin. These
// vectors were regression tests of the keyword ledger (#4338, #4344); the
// targets are structured now, the write evidence is the same.
func TestSessionRuleGateBlocksPipeAndCompoundWriteVectors(t *testing.T) {
	a := newRulesAgent(t, 0)
	mustRemember(t, a, "never touch config.yaml", pathTarget("config.yaml"))

	blocked := []string{
		`cat README.md | tee config.yaml`,
		`grep foo bar.txt | tee -a config.yaml`,
		`find . -name config.yaml | xargs rm`,
		`ls | xargs chmod -x config.yaml`,
		`cat config.yaml | xargs rm`,
		`pwd && rm config.yaml`,
		`echo hi; rm -rf config.yaml`,
		`git log --oneline || rm config.yaml`,
		`cat a.md | sponge config.yaml`,
		`cat a.md | dd of=config.yaml`,
		`cat a.md | truncate config.yaml`,
		"echo hi\nrm -rf config.yaml",
		`echo done; sh cleanup.sh config.yaml`,
	}
	for _, cmd := range blocked {
		if msg := a.refusalBlock("run_command", commandArgs(cmd)); msg == "" {
			t.Errorf("a pipe/compound write to the refused path must be blocked, got allow: %s", cmd)
		} else if !strings.Contains(msg, "config.yaml") {
			t.Errorf("the block must name the rule, got: %q", msg)
		}
	}

	exempt := []string{
		`cat config.yaml | grep foo`,
		`grep -c foo config.yaml | wc -l`,
		`cat a.md && cat config.yaml`,
		`echo hi; ls`,
		`find . -name config.yaml | wc -l`,
		`stat config.yaml`,
		`git diff -- config.yaml`,
		`git log --oneline -- config.yaml`,
	}
	for _, cmd := range exempt {
		if msg := a.refusalBlock("run_command", commandArgs(cmd)); msg != "" {
			t.Errorf("a read of the refused path must stay exempt, got block: %s (%q)", cmd, msg)
		}
	}
}

// What counts as a write in a command: the shapes a read-only verb can be
// used for, and the shapes that stay reads (#4344).
func TestRefusalWriteEvidencePattern(t *testing.T) {
	must := []string{
		`cat a | tee f`, `cat a | tee -a f`, `| sponge f`, `| truncate f`,
		`| dd of=f`, `find . | xargs rm`, `ls | xargs chmod -x`,
		`pwd && rm f`, `echo hi; rm -rf b/`, `git log || rm f`,
		"echo hi\nrm -rf config.yaml",
		`cat f | sh`,
		`cat f | bash`,
		`cat f | python -c 'open("x","w")'`,
		`cat f | python3 scrub.py`,
		`cat list.txt | perl -ne 'unlink'`,
		`find . -name '*.log' | xargs /bin/rm`,
		`ls | xargs env rm`,
		`find . | xargs sudo rm`,
		`find . | xargs sh -c 'rm -f $0'`,
		`cat f | ssh host 'rm -f x'`,
		`echo done; sh cleanup.sh`,
	}
	for _, s := range must {
		if !refusalCmdWriteEvidence.MatchString(s) {
			t.Errorf("write evidence not detected: %q", s)
		}
	}

	mustNot := []string{
		"echo hi; ls",
		"cat a | grep x",
		"cat a | wc -l",
		"cat a | sort",
		"cat f | sha256sum",
		"cat f | shasum",
		"grep -c foo bar | wc -l",
		"cat a.md && cat config.yaml",
		"find . -name config.yaml | wc -l",
		"which cat",
		"cat x <<EOF_MARKER",
	}
	for _, s := range mustNot {
		if refusalCmdWriteEvidence.MatchString(s) {
			t.Errorf("read-only shape falsely flagged as write evidence: %q", s)
		}
	}
}
