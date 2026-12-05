package knight

import (
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/config"
)

func TestBucketBudgetIsolationUnderDefaultConfig(t *testing.T) {
	cfg := config.KnightConfig{Enabled: true}
	b := NewBudget(t.TempDir(), cfg)
	if got := b.DailyLimit(); got != defaultKnightDailyTokenBudget {
		t.Fatalf("NewBudget default config: DailyLimit() = %d, want %d", got, defaultKnightDailyTokenBudget)
	}

	bb := newBucketBudget(normalizeDailyTokenBudget(cfg))
	if bb.daily != defaultKnightDailyTokenBudget {
		t.Fatalf("bucket budget daily = %d, want %d", bb.daily, defaultKnightDailyTokenBudget)
	}
	evalCap := bb.bucketCap[BudgetBucketEval]
	analysisCap := bb.bucketCap[BudgetBucketAnalysis]
	if evalCap <= 0 || analysisCap <= 0 {
		t.Fatalf("bucket caps must be non-zero under default config, eval=%d analysis=%d", evalCap, analysisCap)
	}
	if analysisCap <= evalCap {
		t.Fatalf("analysis cap (%d) must exceed eval cap (%d) per design goal", analysisCap, evalCap)
	}

	now := time.Now()

	bb.record(BudgetBucketEval, evalCap, now)
	if bb.canSpend(BudgetBucketEval, now) {
		t.Fatalf("eval bucket must be blocked after spending its cap (%d)", evalCap)
	}

	if !bb.canSpend(BudgetBucketAnalysis, now) {
		t.Fatalf("analysis bucket must remain spendable after eval exhaustion")
	}
}

func TestKnightConstructionBudgetParity(t *testing.T) {
	cases := []struct {
		name string
		cfg  config.KnightConfig
	}{
		{"unset default", config.KnightConfig{Enabled: true}},
		{"negative falls back", config.KnightConfig{Enabled: true, DailyTokenBudget: -42}},
		{"explicit positive", config.KnightConfig{Enabled: true, DailyTokenBudget: 1_000_000}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			k := New(tc.cfg, t.TempDir(), t.TempDir(), nil)
			normalized := normalizeDailyTokenBudget(tc.cfg)
			if got := k.budget.DailyLimit(); got != normalized {
				t.Fatalf("budget.DailyLimit() = %d, want normalized %d", got, normalized)
			}
			if k.bucketBudget.daily != normalized {
				t.Fatalf("bucketBudget.daily = %d, want normalized %d", k.bucketBudget.daily, normalized)
			}
			for bucket, cap := range k.bucketBudget.bucketCap {
				if cap <= 0 {
					t.Fatalf("bucket %s cap = %d, want > 0", bucket, cap)
				}
			}
		})
	}
}
