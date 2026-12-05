package agent

import (
	"encoding/json"
	"regexp"
	"strings"
)

var verifyCmdPatterns = []string{
	"build", "test", "lint", "vet", "verify", "check", "compile",
	"go test", "go build", "go vet", "npm test",
	"cargo test", "cargo build", "pytest", "jest", "rspec",
	"dotnet test", "dotnet build",
}

func psExtractJobID(content string) string {
	for _, ln := range strings.Split(content, "\n") {
		ln = strings.TrimSpace(ln)
		if v, ok := strings.CutPrefix(ln, "Job ID: "); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func psParseJobStatus(content string) string {
	for _, ln := range strings.Split(content, "\n") {
		ln = strings.TrimSpace(ln)
		if !strings.HasPrefix(ln, "Status: ") {
			continue
		}
		st := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(ln, "Status: ")))
		if idx := strings.IndexAny(st, " \t"); idx >= 0 {
			st = st[:idx]
		}
		return st
	}
	return ""
}

func psTerminalVerifyOutcome(status string) (terminal bool, passed bool) {
	switch status {
	case "completed":
		return true, true
	case "failed", "cancelled", "timed_out", "timeout", "timedout":
		return true, false
	default:
		return false, false
	}
}

func irrevSplitShellSegments(cmd string) []string {
	// #5269: the splitter was quote-blind, so a quoted jq program like
	// `gh api ... -q '.[] | select(.x) | .number]'` was shredded on the pipes
	// INSIDE the quotes; the fragment then failed the read-only table and the
	// whole GET-class patrol call gated (the "0 grounding" FP). Split on
	// separators only OUTSIDE single/double quotes.
	var segs []string
	var cur strings.Builder
	var quote rune
	for _, r := range cmd {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
			cur.WriteRune(r)
		case r == '\'' || r == '"':
			quote = r
			cur.WriteRune(r)
		case r == ';' || r == '|' || r == '&' || r == '\n':
			if cur.Len() > 0 {
				segs = append(segs, cur.String())
			}
			cur.Reset()
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		segs = append(segs, cur.String())
	}
	return segs
}

func isEnvAssignment(tok string) bool {
	eq := strings.Index(tok, "=")
	if eq <= 0 {
		return false
	}
	for j, r := range tok[:eq] {
		if !(r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (j > 0 && r >= '0' && r <= '9')) {
			return false
		}
	}
	return true
}

const argRationaleField = "arg_rationale"

var argComplexityWriteTools = map[string]bool{
	"run_command":      true,
	"edit_file":        true,
	"multi_edit_file":  true,
	"multi_file_edit":  true,
	"write_file":       true,
	"multi_file_write": true,
	"batch_replace":    true,
	"file_ops":         true,
	"notebook_edit":    true,
	"git_checkout":     true,
	"git_reset":        true,
	"git_revert":       true,
	"git_add":          true,
	"git_commit":       true,
}

func stripArgRationale(args json.RawMessage) json.RawMessage {
	if len(args) == 0 || !strings.Contains(string(args), argRationaleField) {
		return args
	}
	var call map[string]json.RawMessage
	if err := json.Unmarshal(args, &call); err != nil {
		return args
	}
	if _, ok := call[argRationaleField]; !ok {
		return args
	}
	delete(call, argRationaleField)
	b, err := json.Marshal(call)
	if err != nil {
		return args
	}
	return b
}

func extractArgRationale(args json.RawMessage) string {
	if len(args) == 0 || !strings.Contains(string(args), argRationaleField) {
		return ""
	}
	var call map[string]json.RawMessage
	if err := json.Unmarshal(args, &call); err != nil {
		return ""
	}
	raw, ok := call[argRationaleField]
	if !ok {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return ""
	}
	runes := []rune(s)
	if len(runes) > 500 {
		runes = runes[:500]
	}
	return strings.TrimSpace(string(runes))
}

var makeVerifyTargets = map[string]bool{
	"test": true, "tests": true, "verify": true, "ci": true, "build": true,
	"lint": true, "check": true, "e2e": true, "validate": true, "integration": true,
	"verify-ci": true,
}

var npmVerifyScripts = map[string]bool{
	"test": true, "tests": true, "build": true, "lint": true, "check": true,
	"verify": true, "e2e": true, "ci": true, "typecheck": true, "validate": true,
}

var mvnVerifyPhases = map[string]bool{
	"test": true, "verify": true, "validate": true, "check": true, "integration-test": true,
}

var gradleVerifyTasks = map[string]bool{
	"test": true, "check": true, "verify": true, "build": true, "lint": true, "validate": true,
	"connectedCheck": true, "integrationTest": true,
}

var cmakeVerifyTargets = map[string]bool{
	"--build": true, "--target": true,
}

var psRunnerPrefixes = map[string]bool{
	"go": true, "cargo": true, "uv": true, "poetry": true, "npx": true,
	"bunx": true, "dotnet": true, "deno": true, "ruby": true, "bundle": true,
	"flutter": true, "dart": true, "python": true, "python3": true,
	"run":  true,
	"make": true, "gmake": true, "mingw32-make": true,
	"npm": true, "yarn": true, "pnpm": true, "bun": true,
	"mvn": true, "mvnw": true, "./mvnw": true, "gradle": true, "gradlew": true, "./gradlew": true,
	"cmake": true,
}

// minMatchPatternLen pins the minimum learned-rule pattern length (data-layer
// guard from the former ratchet_reactive advisory; RuleStore keeps it).
const minMatchPatternLen = 8

var conditionalGuardWords = []string{
	"if ", "when ", "should ", "would ", "could ", "might ", "may ",
	"need to ", "want to ", "going to ", "about to ",
	"once ", "after ", "before ",

	"no ", "zero ", "none ", "0 ",
	"make ",
}

var psEditTools = sourceMutatingTools

type psJobRecord struct {
	isVerify bool
	cmd      string
	subAgent bool
}

const psMaxTrackedJobs = 64

var successClaimPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(?:all|the)?\s*tests?\s+(?:pass|passed|passing|succeed|succeeded|succeeding)\b`),
	regexp.MustCompile(`(?i)\bbuild\s+(?:pass|passes|passed|passing|succeed|succeeds|succeeded)\b`),
	regexp.MustCompile(`(?i)\b(?:task|job|work)\s+(?:is\s+)?(?:complete|completed|done|finished)\b`),
	regexp.MustCompile(`(?i)\b(?:fixed|resolved|solved|corrected|repaired)\s+(?:the\s+)?(?:issue|bug|problem|error)\b`),
	regexp.MustCompile(`(?i)\b(?:the\s+)?(?:issue|bug|problem|error)\s+(?:is|was|has been)\s+(?:fixed|resolved|solved|corrected|repaired)\b`),
	regexp.MustCompile(`(?i)\bnow\s+(?:works?|working|passes?|passing)\s+(?:correctly|as expected|properly)?\b`),
	regexp.MustCompile(`(?i)\b(?:everything|all)\s+(?:is|looks|seems|appears)\s+(?:good|correct|working|fine|passing)\b`),
	regexp.MustCompile(`(?i)\bdone\s*[!.]\s*$`),
	regexp.MustCompile(`(?i)\b(?:implementation|fix|change)\s+(?:is\s+)?(?:complete|finished|done|ready)\b`),

	regexp.MustCompile(`(?i)\beverything\s+(?:passes|passed|works|working|succeeds|succeeded)\b`),
	regexp.MustCompile(`(?i)\b(?:fix|patch|change)\s+(?:resolves|resolved|fixes|fixed)\b`),
}

var verifyTools = map[string]bool{
	"run_command":         true,
	"start_command":       true,
	"wait_command":        true,
	"task_output":         true,
	"read_command_output": true,
	"ci_status":           true,
	"merge_preflight":     true,
}

// Residual command-action classification recovered from the removed
// verification-debt injector (the debt tracker is gone; drift_recurrence_detect
// and the bg-verify job path still classify commands with these).
type debtAction int

const (
	debtGrounding debtAction = iota
	debtModifying
	debtVerifying
	debtNeutral
)

var verificationDebtTools = map[string]debtAction{

	"read_file":               debtGrounding,
	"multi_file_read":         debtGrounding,
	"search_files":            debtGrounding,
	"grep":                    debtGrounding,
	"glob":                    debtGrounding,
	"code_search":             debtGrounding,
	"list_directory":          debtGrounding,
	"lsp_hover":               debtGrounding,
	"lsp_definition":          debtGrounding,
	"lsp_references":          debtGrounding,
	"lsp_symbols":             debtGrounding,
	"lsp_workspace_symbols":   debtGrounding,
	"lsp_implementation":      debtGrounding,
	"lsp_document_highlights": debtGrounding,
	"web_search":              debtGrounding,
	"web_fetch":               debtGrounding,

	"edit_file":       debtModifying,
	"write_file":      debtModifying,
	"multi_edit_file": debtModifying,
	"multi_file_edit": debtModifying,
	"file_ops":        debtModifying,
	"notebook_edit":   debtModifying,
	"batch_replace":   debtModifying,

	"run_command":     debtVerifying,
	"lsp_diagnostics": debtVerifying,

	"lsp_code_actions": debtGrounding,
}

func classifyDebtAction(toolName, args string) debtAction {
	if action, ok := verificationDebtTools[toolName]; ok {
		if action == debtVerifying && toolName == "run_command" {

			if !isVerificationCommand(extractCommandFromArgs(json.RawMessage(args))) {
				return debtNeutral
			}
		}
		return action
	}
	return debtNeutral
}

func isVerificationCommand(args string) bool {

	args = stripLeadingShellComment(args)
	tokens := strings.Fields(strings.ToLower(args))

	i := 0
	for i < len(tokens) && strings.Contains(tokens[i], "=") {
		i++
	}
	if i >= len(tokens) {
		return false
	}
	first := tokens[i]
	rest := tokens[i+1:]

	switch first {
	case "pytest", "jest", "mypy", "flake8", "eslint", "prettier", "tsc",
		"typecheck", "golangci-lint", "staticcheck", "ruff":
		return true
	}

	switch first {
	case "go", "make", "npm", "yarn", "pnpm", "cargo", "mvn", "mvnw", "./mvnw", "gradle",
		"./gradlew", "dotnet", "tox", "nox":
	default:
		return false
	}
	verifyMarkers := []string{
		"test", "build", "vet", "check", "lint", "verify", "clippy",
		"e2e", "compile", "typecheck", "tsc",
	}
	for _, f := range rest {
		f = strings.TrimPrefix(f, "run:")
		f = strings.TrimSuffix(f, ";")
		for _, m := range verifyMarkers {
			if f == m || strings.HasPrefix(f, m+"-") || strings.HasPrefix(f, m+"_") {
				return true
			}
		}
	}
	return false
}

func isASCIIPathStart(f string) bool {
	if f == "" {
		return false
	}
	c := f[0]
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

var editToolSet = sourceMutatingTools
