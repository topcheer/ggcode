package agent

import (
	"encoding/json"
	"strings"
)

// classifyShellReadOnly reports whether a shell command line has an empty
// write surface: a re-run can never double-apply anything. It is used to
// downgrade the [non-atomic] side-effects-UNKNOWN advisory on timeouts to a
// safe-to-re-run note (#5744).
//
// Policy: fail-closed. Anything not positively classified as read-only
// (unknown binary, unknown subcommand, write redirection, command
// substitution, xargs/tee/exec-style indirection) returns false and keeps
// the existing UNKNOWN treatment.
func classifyShellReadOnly(command string) bool {
	if strings.TrimSpace(command) == "" {
		return false // nothing to classify: keep the fail-closed advisory
	}
	if strings.ContainsAny(command, "`") {
		return false
	}
	if strings.Contains(command, "$(") {
		return false
	}
	// Process substitution runs a nested command of its own: `cat <(rm -rf x)`
	// reads nothing and deletes plenty.
	if strings.Contains(command, "<(") || strings.Contains(command, ">(") {
		return false
	}
	// Reuse splitShellSegments (command_cache.go): splits on newlines, ';',
	// and &&/|| and strips leading `cd` stages. Pipes are handled per segment
	// below; every stage of a pipeline must be read-only.
	for _, seg := range splitShellSegments(command) {
		for _, stage := range strings.Split(seg, "|") {
			stage = strings.TrimSpace(stage)
			if stage == "" {
				continue
			}
			if !segmentIsReadOnly(stage) {
				return false
			}
		}
	}
	return true
}

func segmentIsReadOnly(seg string) bool {
	tokens := strings.Fields(seg)
	if len(tokens) == 0 {
		return true
	}
	// Skip leading env assignments (FOO=bar cmd ...) using the shared helper.
	i := 0
	for i < len(tokens) && isEnvAssignment(tokens[i]) {
		i++
	}
	if i >= len(tokens) {
		return true // pure assignments: writes nothing to the tree
	}
	// Write redirection veto: ">", ">>", a file-descriptor prefix ("2>err"),
	// bash's "&>out", the clobber-override ">|out" and the attached "echo hi>out".
	// Scanned on the whole stage: a redirection may sit before the binary too.
	if writeRedirect(seg) {
		return false
	}
	bin := stripPath(tokens[i])
	args := tokens[i+1:]

	// find with destructive flags is a write.
	if bin == "find" {
		for _, a := range args {
			if a == "-delete" || a == "-exec" || a == "-execdir" || a == "-ok" || a == "-okdir" ||
				a == "-fprintf" || a == "-fprint" || a == "-fls" || strings.HasPrefix(a, "-fprint") {
				return false
			}
		}
		return true
	}

	// git: allowlist of read-only subcommands, some with argument guards.
	if bin == "git" {
		return gitSubcommandReadOnly(args)
	}
	if bin == "gh" {
		return ghSubcommandReadOnly(args)
	}
	if bin == "go" {
		return goSubcommandReadOnly(args)
	}
	if !readOnlyBinaries[bin] {
		return false
	}
	return !binaryWriteFlag(bin, args)
}

// writeRedirect reports whether a pipeline stage carries an output redirection
// to a file. The former token-prefix check (">", ">>", strings.HasPrefix(t, ">"))
// only saw a ">" that began a whitespace-delimited token and missed the forms a
// shell accepts every day: a file-descriptor prefix ("2>err", "1>>log"), bash's
// combined "&>out" / "&>>out", the clobber-override ">|out" and the attached
// form with no space ("echo hi>out"). An fd duplication or close ("2>&1",
// ">&2", "2>&-") and a discard to /dev/null are not file writes.
func writeRedirect(stage string) bool {
	r := []rune(stage)
	for i := 0; i < len(r); i++ {
		switch c := r[i]; {
		case c == '\'':
			if j := indexRune(r[i+1:], '\''); j >= 0 {
				i += j + 1 // skip to the closing quote
			}
		case c == '"':
			for i++; i < len(r) && r[i] != '"'; i++ {
				if r[i] == '\\' {
					i++
				}
			}
		case c == '\\' && i+1 < len(r):
			i++ // an escaped "\>" is a literal
		case c == '>':
			j := i + 1
			if j < len(r) && r[j] == '>' {
				j++ // >>
			}
			if j < len(r) && r[j] == '|' {
				j++ // >| noclobber override
			}
			if j < len(r) && r[j] == '&' {
				j++ // >& : dup, close, or csh-style file
			}
			for j < len(r) && (r[j] == ' ' || r[j] == '\t') {
				j++
			}
			word := redirectTarget(r[j:])
			switch {
			case word == "":
				return true // "> file": the target is the next token
			case isFDDupOrClose(word), word == "/dev/null":
			default:
				return true
			}
		}
	}
	return false
}

func indexRune(r []rune, c rune) int {
	for i, x := range r {
		if x == c {
			return i
		}
	}
	return -1
}

func isFDDupOrClose(word string) bool {
	if word == "-" {
		return true
	}
	for _, c := range word {
		if c < '0' || c > '9' {
			return false
		}
	}
	return word != ""
}

// redirectTarget reads the word after a ">" the way the shell does (quotes
// dropped), stopping at whitespace or a metacharacter. A word the shell would
// expand ("$OUT") is cut to a non-/dev/null prefix and so counts as a write.
func redirectTarget(r []rune) string {
	var sb strings.Builder
	for i := 0; i < len(r); i++ {
		c := r[i]
		if c == '\'' || c == '"' {
			for i++; i < len(r) && r[i] != c; i++ {
				if c == '"' && r[i] == '\\' && i+1 < len(r) {
					i++
				}
				sb.WriteRune(r[i])
			}
			continue
		}
		if strings.ContainsRune(" \t|&;<>()`$", c) {
			break
		}
		sb.WriteRune(c)
	}
	return sb.String()
}

func stripPath(t string) string {
	if i := strings.LastIndex(t, "/"); i >= 0 {
		return t[i+1:]
	}
	return t
}

// gitSubcommandReadOnly: bare listing forms of otherwise-mutating subcommands
// are allowed only in their read-only argument shapes; everything unknown
// fails closed.
func gitSubcommandReadOnly(args []string) bool {
	if len(args) == 0 {
		return false // `git` alone prints usage; treat unknown for safety
	}
	switch args[0] {
	case "status", "log", "diff", "show", "fetch", "ls-remote", "rev-parse",
		"merge-base", "blame", "shortlog", "reflog", "describe", "grep",
		"cat-file", "ls-files", "ls-tree", "for-each-ref", "name-rev",
		"check-ignore", "check-attr", "var", "version", "cherry":
		// The diff options accept --output=<file>, which writes the patch to disk
		// (--output-indicator-* are display options and stay read-only).
		return !hasFlag(args[1:], "--output")
	case "archive":
		// -o/--output writes the archive to a file instead of stdout.
		return !hasFlagPrefix(args[1:], "-o", "--output")
	case "branch", "tag":
		for _, a := range args[1:] {
			if !strings.HasPrefix(a, "-") {
				return false // positional after branch/tag creates/deletes refs
			}
			if hasFlagPrefix([]string{a}, gitRefWriteFlags...) {
				return false // delete / move / copy / set-upstream / force need no positional
			}
		}
		return true
	case "remote":
		if len(args) == 1 {
			return true
		}
		return args[1] == "-v" || args[1] == "--verbose" || args[1] == "show"
	case "stash":
		return len(args) > 1 && (args[1] == "list" || args[1] == "show")
	case "worktree":
		return len(args) > 1 && args[1] == "list"
	case "config":
		if len(args) == 1 {
			return false
		}
		a := args[1]
		return a == "-l" || a == "--list" || strings.HasPrefix(a, "--get")
	}
	return false
}

// gitRefWriteFlags: branch/tag options that mutate a ref or the repo config on
// their own, without a positional name that would already fail the check above.
var gitRefWriteFlags = []string{
	"-d", "-D", "--delete", "-m", "-M", "--move", "-c", "-C", "--copy",
	"-u", "--set-upstream-to", "--unset-upstream", "-f", "--force", "--edit-description",
}

func ghSubcommandReadOnly(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch args[0] {
	case "api":
		for i := 1; i < len(args); i++ {
			a := args[i]
			method := ""
			switch {
			case a == "-X" || a == "--method":
				if i+1 >= len(args) {
					return false // method flag without a value: fail closed
				}
				i++
				method = args[i]
			case strings.HasPrefix(a, "-X"):
				method = a[2:] // -XPOST
			case strings.HasPrefix(a, "--method="):
				method = a[len("--method="):]
			case strings.HasPrefix(a, "--input") || strings.HasPrefix(a, "--field") ||
				strings.HasPrefix(a, "--raw-field") || strings.HasPrefix(a, "-F"):
				return false // body-carrying flags imply a write request
			}
			if method != "" && !strings.EqualFold(method, "GET") && !strings.EqualFold(method, "HEAD") {
				return false
			}
		}
		return true
	case "pr", "issue", "release", "run", "workflow", "repo", "org", "label", "milestone", "project", "search", "codespace", "gist", "api-token":
		if len(args) > 1 {
			switch args[1] {
			case "view", "list", "status", "checks", "diff", "url":
				return true
			}
		}
		return false
	case "auth":
		return len(args) > 1 && args[1] == "status"
	}
	return false
}

func goSubcommandReadOnly(args []string) bool {
	if len(args) == 0 {
		return false
	}
	switch args[0] {
	case "version", "list", "doc", "test", "vet", "build":
		return true // cache/bin writes only; source untouched; re-run safe
	case "env":
		// go env -w / -u rewrite the go env file.
		return !hasFlagPrefix(args[1:], "-w", "-u", "--write", "--unset")
	}
	return false
}

// binaryWriteFlag reports whether an allowlisted read-only binary received an
// argument that makes it write: sort -o/--output writes a file, date -s/--set
// sets the clock, hostname <name> (or -F/--file) sets the host name.
func binaryWriteFlag(bin string, args []string) bool {
	switch bin {
	case "sort":
		return hasFlagPrefix(args, "-o", "--output")
	case "date":
		return hasFlagPrefix(args, "-s", "--set")
	case "hostname":
		for _, a := range args {
			if !strings.HasPrefix(a, "-") || strings.HasPrefix(a, "-F") || strings.HasPrefix(a, "--file") {
				return true
			}
		}
	}
	return false
}

// hasFlag reports whether args carry flag as a bare token ("--output out") or
// with an attached "=" value ("--output=out").
func hasFlag(args []string, flag string) bool {
	for _, a := range args {
		if a == flag || strings.HasPrefix(a, flag+"=") {
			return true
		}
	}
	return false
}

// hasFlagPrefix is hasFlag for short options that also take the value glued on
// ("-XPOST", "-ofile"): any token starting with one of the prefixes.
func hasFlagPrefix(args []string, prefixes ...string) bool {
	for _, a := range args {
		for _, p := range prefixes {
			if strings.HasPrefix(a, p) {
				return true
			}
		}
	}
	return false
}

// readOnlyBinaries: binaries whose plain invocation cannot write (re-run
// always safe). Anything absent fails closed.
var readOnlyBinaries = map[string]bool{
	"cat": true, "head": true, "tail": true, "wc": true, "ls": true,
	"pwd": true, "echo": true, "printf": true, "stat": true, "file": true,
	"du": true, "df": true, "which": true, "type": true, "command": false,
	"whoami": true, "id": true, "uname": true, "date": true, "hostname": true,
	"printenv": true, "env": false, "basename": true, "dirname": true,
	"grep": true, "egrep": true, "fgrep": true, "rg": true, "jq": true,
	"sort": true, "uniq": true, "cut": true, "tr": true, "column": true,
	"diff": true, "cmp": true, "comm": true, "md5sum": true, "shasum": true,
	"sh1sum": true, "true": true, "false": true, "test": true, "[": true,
	"git": false, "gh": false, "go": false, // handled with subcommand guards
}

// shellCommandFromArgs extracts the command string from a shell-tool call's
// JSON arguments (run_command / start_command). Empty on any mismatch.
func shellCommandFromArgs(args []byte) string {
	var parsed struct {
		Command string `json:"command"`
	}
	if err := json.Unmarshal(args, &parsed); err != nil {
		return ""
	}
	return parsed.Command
}
