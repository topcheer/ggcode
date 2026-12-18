//go:build goolm

package config

import (
	"os"
	"strings"
	"testing"
)

func TestIssue4508_OpenCodePermanentFailureClearsToken(t *testing.T) {
	b, err := os.ReadFile("config_vendor.go")
	if err != nil {
		t.Skip("source not readable in this environment")
	}
	s := string(b)

	idx := strings.Index(s, "func refreshOpenCodeOAuthToken(")
	if idx < 0 {
		t.Fatal("refreshOpenCodeOAuthToken not found")
	}
	end := strings.Index(s[idx+1:], "\nfunc ")
	if end < 0 {
		end = len(s) - idx - 1
	}
	fn := s[idx : idx+1+end]
	if !strings.Contains(fn, "isPermanentRefreshFailure(refreshErr)") {
		t.Fatal("#4508 regression: no permanent-failure branch in the opencode path")
	}
	// The delete is stale-guarded (DeleteIfStale only removes the token this
	// refresh actually tried, never a newer one stored by another process),
	// but a permanently rejected refresh token is still cleared.
	if !strings.Contains(fn, "store.DeleteIfStale(") {
		t.Fatal("#4508 regression: dead token not deleted on permanent rejection")
	}
}
