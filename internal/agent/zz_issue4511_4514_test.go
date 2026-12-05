//go:build goolm

package agent

import (
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestIssue4511_HighHitRulesSurviveEviction(t *testing.T) {
	now := time.Now()
	rs := &RuleStore{maxRules: 2, regexCache: map[string]*regexp.Regexp{}}
	rs.rules = []Rule{
		{Rule: "veteran rule", HitCount: 5, LastSeen: now.Add(-100 * 24 * time.Hour)},
		{Rule: "newcomer A", HitCount: 1, LastSeen: now.Add(-1 * 24 * time.Hour)},
		{Rule: "newcomer B", HitCount: 1, LastSeen: now.Add(-1 * 24 * time.Hour)},
	}
	rs.evict()
	if len(rs.rules) != 2 {
		t.Fatalf("expected exactly maxRules survivors, got %d: %v", len(rs.rules), rs.rules)
	}
	var vet bool
	for _, r := range rs.rules {
		if strings.Contains(r.Rule, "veteran") {
			vet = true
		}
	}
	if !vet {
		t.Fatalf("#4511 regression: 5-hit veteran evicted in favor of single-hit newcomers: %v", rs.rules)
	}
}
