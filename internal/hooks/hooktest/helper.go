// Package hooktest is the helper process behind the hooks test suites.
//
// Hook tests used to be POSIX one-liners through the real runner
// (util.NewShellCommandContext): `echo fired >> file`, `echo locked >&2; exit 2`,
// `env`, `touch ended`, `printf '%s' $RAW_INPUT | wc -c`. On Windows the runner
// is PowerShell, where `echo $GGCODE_TOOL_SUCCESS:$GGCODE_TOOL_NAME` is
// variable syntax that prints ":", `env`/`touch`/`printf`/`test`/`wc`/`tr` are
// not cmdlets (CommandNotFoundException, non-zero exit), and a redirected echo
// goes through Out-File, which Windows PowerShell 5.1 writes with a UTF-8 BOM.
//
// So the test binary itself is re-run as the hook command (the os.Args[0]
// helper-process pattern). Each test package registers
//
//	func TestHelperHookProcess(t *testing.T) { hooktest.Serve() }
//
// and builds hook commands with hooktest.Command(os.Args[0], ...). Serve acts
// only when Env=1 is in the environment - the test sets it with t.Setenv; the
// name passes hooks' env allowlist (GGCODE_ prefix, no secret marker), so
// buildHookEnv forwards it to the hook subprocess - and `--` args follow; a
// plain `go test` run leaves the helper test a no-op. Product code is
// untouched: the runner still spawns the real shell with the real env, and
// the exit-code-2 verdict travels the real path.
package hooktest

import (
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/util"
)

// Env arms the helper inside a test (t.Setenv(hooktest.Env, "1")).
const Env = "GGCODE_TEST_HOOK_HELPER"

// TestName is the test each package registers as its helper entry point.
const TestName = "TestHelperHookProcess"

// Raw marks an argument that must reach the shell unquoted: a hooks template
// placeholder ($RAW_INPUT, $PAYLOAD, $FILE_PATH, $TOOL_SUCCESS, ...) that
// expandHookTemplate turns into a shell word itself. Every other argument is
// single-quoted for the target shell.
type Raw string

// And chains statements the way the one-liners used `&&`: the helper runs the
// statements in order and exits non-zero at the first check that fails.
const And = "&&"

// Command returns the hook command that re-runs bin (the calling test binary)
// as the helper with the given statements. The form follows the shell the hook
// runner will use (util.DetectShell): POSIX quoting for sh / Git Bash, and for
// PowerShell the call operator before the quoted path plus
// `; exit $LASTEXITCODE`, because a native command's exit code is not the
// shell's exit code there - without it an exit-2 verdict would reach the
// runner as 1 and never block. (That is the same gap a real .bat / .exe hook
// has on Windows; it is a product question for NewShellCommandContext, not
// something the test helper can fix.)
//
// Sub-commands (Serve):
//
//	echo TEXT...              print the text to stdout
//	stderr-exit CODE MSG...   print MSG to stderr, exit CODE (the block verdict)
//	exit CODE                 exit CODE
//	touch FILE                create FILE
//	write TEXT FILE           write TEXT and a newline to FILE (no BOM)
//	append TEXT FILE          append TEXT and a newline to FILE
//	append-env NAME FILE      append the value of env NAME and a newline to FILE
//	printenv NAME...          print NAME=value for each name
//	printenv-all              print the whole environment, sorted
//	getenv NAME               print the value of env NAME
//	sleep DURATION            sleep (a cancelled context kills it)
//	sleep-append DURATION TEXT FILE   sleep, then append
//	arg-length VALUE          print len(VALUE) (the argv-size probes)
//	arg-eq A B                check: A == B
//	read-file FILE            check: FILE is readable
//	env-eq NAME VALUE         check: env NAME == VALUE
//	env-ne NAME VALUE         check: env NAME != VALUE
//	env-max NAME LIMIT        check: len(env NAME) <= LIMIT
//	noop                      exit 0 silently
func Command(bin string, args ...any) string {
	shell := "sh"
	if spec, err := util.DetectShell(); err == nil && spec.Name != "" {
		shell = spec.Name
	}
	return CommandFor(shell, bin, args...)
}

// CommandFor is Command with the target shell name exposed ("sh", "git-bash",
// "powershell" - util.ShellSpec.Name) so both forms are testable anywhere.
func CommandFor(shell, bin string, args ...any) string {
	powershell := shell == "powershell"
	quote := func(s string) string {
		if powershell {
			return "'" + strings.ReplaceAll(s, "'", "''") + "'"
		}
		return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
	}
	parts := []string{quote(bin), quote("-test.run=^" + TestName + "$"), "--"}
	for _, a := range args {
		switch v := a.(type) {
		case Raw:
			parts = append(parts, string(v))
		case string:
			// The chain token is a literal argument for the helper (Serve splits
			// on it): quoted, or the shell itself would split the command there.
			parts = append(parts, quote(v))
		default:
			parts = append(parts, quote(fmt.Sprint(v)))
		}
	}
	cmd := strings.Join(parts, " ")
	if powershell {
		cmd = "& " + cmd + "; exit $LASTEXITCODE"
	}
	return cmd
}

// Serve is the body of each package's TestHelperHookProcess. It is a no-op
// unless Env=1 is set and `--` statements follow; otherwise it runs them and
// exits the process, so the testing framework never appends its own "PASS"
// line to the hook's stdout.
func Serve() {
	if os.Getenv(Env) != "1" {
		return
	}
	var stmts []string
	for i, a := range os.Args {
		if a == "--" {
			stmts = os.Args[i+1:]
			break
		}
	}
	if len(stmts) == 0 {
		return
	}
	run(stmts)
}

func run(args []string) {
	for len(args) > 0 {
		i := indexOf(args, And)
		if i < 0 {
			i = len(args)
		}
		if !exec(args[:i]) {
			os.Exit(1)
		}
		if i == len(args) {
			break
		}
		args = args[i+1:]
	}
	os.Exit(0)
}

func indexOf(args []string, want string) int {
	for i, a := range args {
		if a == want {
			return i
		}
	}
	return -1
}

// operand returns stmt[i] or "" - Windows PowerShell 5.1 drops empty-string
// arguments to native commands, so an explicit "" value can arrive missing.
func operand(stmt []string, i int) string {
	if i < len(stmt) {
		return stmt[i]
	}
	return ""
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "hooktest: "+err.Error())
	os.Exit(1)
}

// exec runs one statement. Checks return false on failure; the rest return
// true or exit the process.
func exec(stmt []string) bool {
	if len(stmt) == 0 {
		return true
	}
	switch stmt[0] {
	case "noop":
		return true
	case "echo":
		fmt.Fprintln(os.Stdout, strings.Join(stmt[1:], " "))
		return true
	case "exit":
		code, err := strconv.Atoi(operand(stmt, 1))
		if err != nil {
			fatal(err)
		}
		os.Exit(code)
	case "stderr-exit":
		code, err := strconv.Atoi(operand(stmt, 1))
		if err != nil {
			fatal(err)
		}
		fmt.Fprintln(os.Stderr, strings.Join(stmt[2:], " "))
		os.Exit(code)
	case "touch":
		if err := os.WriteFile(operand(stmt, 1), nil, 0o644); err != nil {
			fatal(err)
		}
		return true
	case "write":
		if err := os.WriteFile(operand(stmt, 2), []byte(operand(stmt, 1)+"\n"), 0o644); err != nil {
			fatal(err)
		}
		return true
	case "append":
		appendLine(operand(stmt, 2), operand(stmt, 1))
		return true
	case "append-env":
		appendLine(operand(stmt, 2), os.Getenv(operand(stmt, 1)))
		return true
	case "printenv":
		for _, name := range stmt[1:] {
			fmt.Printf("%s=%s\n", name, os.Getenv(name))
		}
		return true
	case "printenv-all":
		env := append([]string(nil), os.Environ()...)
		sort.Strings(env)
		for _, kv := range env {
			fmt.Println(kv)
		}
		return true
	case "getenv":
		fmt.Fprintln(os.Stdout, os.Getenv(operand(stmt, 1)))
		return true
	case "sleep":
		d, err := time.ParseDuration(operand(stmt, 1))
		if err != nil {
			fatal(err)
		}
		time.Sleep(d)
		return true
	case "sleep-append":
		d, err := time.ParseDuration(operand(stmt, 1))
		if err != nil {
			fatal(err)
		}
		time.Sleep(d)
		appendLine(operand(stmt, 3), operand(stmt, 2))
		return true
	case "arg-length":
		fmt.Fprintln(os.Stdout, len(operand(stmt, 1)))
		return true
	case "arg-eq":
		return operand(stmt, 1) == operand(stmt, 2)
	case "read-file":
		_, err := os.ReadFile(operand(stmt, 1))
		return err == nil
	case "env-eq":
		return os.Getenv(operand(stmt, 1)) == operand(stmt, 2)
	case "env-ne":
		return os.Getenv(operand(stmt, 1)) != operand(stmt, 2)
	case "env-max":
		limit, err := strconv.Atoi(operand(stmt, 2))
		if err != nil {
			fatal(err)
		}
		return len(os.Getenv(operand(stmt, 1))) <= limit
	default:
		fmt.Fprintf(os.Stderr, "hooktest: unknown sub-command %q\n", stmt[0])
		os.Exit(64)
	}
	return true
}

// appendLine appends text and a newline with a plain os.OpenFile - never a
// shell redirect, which on Windows PowerShell 5.1 means Out-File -Encoding
// utf8 and a UTF-8 BOM in front of the text.
func appendLine(path, text string) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(text + "\n"); err != nil {
		fatal(err)
	}
}
