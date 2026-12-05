package agent

type branchGuardState struct {
	fired        bool
	cachedBranch string
}

func newBranchGuardState() *branchGuardState {
	return &branchGuardState{}
}

func (s *branchGuardState) reset() {
	s.fired = false
	s.cachedBranch = ""
}

var defaultProtectedBranches = []string{
	"main",
	"master",
	"develop",
	"development",
	"production",
	"prod",
	"staging",
	"release/",
	"hotfix/",
}
