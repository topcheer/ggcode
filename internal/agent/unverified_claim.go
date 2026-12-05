package agent

var successClaimPhrases = []string{
	"tests pass", "all tests pass", "test passes", "tests are passing",
	"all passing", "tests passing", "unit tests pass",
	"build passes", "build succeeds", "build is successful",
	"build passes successfully", "compiles successfully", "compiles fine",
	"lint clean", "linting passes", "lint passes",
	"verified", "verification passed", "verification successful",
	"confirmed working", "confirmed it works", "confirmed the fix",
	"validated", "validation passed",
	"all green", "everything passes", "all checks pass",
	"ci passes", "ci will pass",
	"no errors", "no compilation errors", "no test failures",
	"all tests successful", "tests are successful",
	"type checks", "type checking passes",
}

var verificationToolNames = map[string]bool{
	"lsp_diagnostics": true,
	"code_health":     true,
	"review_changes":  true,
	"scan_todos":      true,
}

type unverifiedClaimState struct {
	fired bool
}

func newUnverifiedClaimState() *unverifiedClaimState {
	return &unverifiedClaimState{}
}

func (u *unverifiedClaimState) reset() {
	u.fired = false
}
