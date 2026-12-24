package hooktest

import (
	"runtime"
	"strings"
	"testing"
)

// The command form follows the shell the hook runner uses: POSIX single
// quotes for sh / Git Bash; for PowerShell the call operator before the
// quoted path and `; exit $LASTEXITCODE` after it, so the helper's exit 2
// (a native command's exit code) becomes the shell's exit code the runner
// reads.
func TestCommandForFollowsTheTargetShell(t *testing.T) {
	posix := CommandFor("sh", "/tmp/hooks.test", "write", "fired", "/tmp/it's.txt")
	if want := `'/tmp/hooks.test' '-test.run=^TestHelperHookProcess$' -- 'write' 'fired' '/tmp/it'\''s.txt'`; posix != want {
		t.Fatalf("sh form:\n got %s\nwant %s", posix, want)
	}
	if strings.Contains(posix, "& ") || strings.Contains(posix, "$LASTEXITCODE") {
		t.Fatalf("sh form must not carry PowerShell syntax: %s", posix)
	}
	bash := CommandFor("git-bash", `C:\tmp\hooks.test.exe`, "noop")
	if bash != `'C:\tmp\hooks.test.exe' '-test.run=^TestHelperHookProcess$' -- 'noop'` {
		t.Fatalf("git-bash form: %s", bash)
	}
	ps := CommandFor("powershell", `C:\tmp\hooks.test.exe`, "stderr-exit", 2, "it's locked")
	if want := `& 'C:\tmp\hooks.test.exe' '-test.run=^TestHelperHookProcess$' -- 'stderr-exit' '2' 'it''s locked'; exit $LASTEXITCODE`; ps != want {
		t.Fatalf("powershell form:\n got %s\nwant %s", ps, want)
	}
}

// Raw arguments reach the shell unquoted so the runner's template expansion
// provides the quoting; And travels as a quoted literal the helper splits on
// (bare, the shell would split the command there); empty values stay
// explicit on POSIX.
func TestCommandForKeepsRawPlaceholdersAndChains(t *testing.T) {
	got := CommandFor("sh", "bin", "arg-eq", Raw("$RAW_INPUT"), `{"a":"b c"}`, And, "echo", "verbatim")
	if want := `'bin' '-test.run=^TestHelperHookProcess$' -- 'arg-eq' $RAW_INPUT '{"a":"b c"}' '&&' 'echo' 'verbatim'`; got != want {
		t.Fatalf("\n got %s\nwant %s", got, want)
	}
	if got := CommandFor("sh", "bin", "env-eq", "GGCODE_RAW_INPUT_TRUNCATED", ""); got != `'bin' '-test.run=^TestHelperHookProcess$' -- 'env-eq' 'GGCODE_RAW_INPUT_TRUNCATED' ''` {
		t.Fatalf("empty operand: %s", got)
	}
}

// Command picks the form from util.DetectShell, which on this host is the
// platform default (sh outside Windows; PowerShell or Git Bash on Windows).
func TestCommandUsesTheDetectedShell(t *testing.T) {
	got := Command("bin", "noop")
	posix := `'bin' '-test.run=^TestHelperHookProcess$' -- 'noop'`
	switch runtime.GOOS {
	case "windows":
		if !strings.HasPrefix(got, "& 'bin'") || !strings.HasSuffix(got, "; exit $LASTEXITCODE") {
			t.Fatalf("windows (PowerShell) form: %s", got)
		}
		if !strings.Contains(got, posix) {
			t.Fatalf("windows form must wrap the POSIX core: %s", got)
		}
	default:
		if got != posix {
			t.Fatalf("posix form: %s", got)
		}
	}
}

// Serve is a no-op without the env guard and without `--` statements - the
// two conditions a plain `go test` run never meets.
func TestServeIsNoOpUnarmed(t *testing.T) {
	t.Setenv(Env, "")
	Serve()
	t.Setenv(Env, "1")
	Serve() // no "--" in os.Args under go test
}

func TestIndexOfAnd(t *testing.T) {
	if got := indexOf([]string{"a", "&&", "b"}, And); got != 1 {
		t.Fatalf("indexOf = %d, want 1", got)
	}
	if got := indexOf([]string{"a", "b"}, And); got != -1 {
		t.Fatalf("indexOf = %d, want -1", got)
	}
	if operand([]string{"only"}, 3) != "" || operand([]string{"x", "y"}, 1) != "y" {
		t.Fatal("operand must default to the empty string past the end")
	}
}
