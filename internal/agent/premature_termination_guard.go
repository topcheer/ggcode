package agent

const (
	ptGuardWindow          = 12
	ptGuardMinSteps        = 8
	ptGuardStruggleDensity = 0.5
	// #5199-user-report alignment: measured against CompactionFill (the
	// real auto-compact threshold), not the raw window. 0.85 of the
	// compaction point ≈ 76% of the raw window with the default 10%
	// output reserve - close enough to compaction that "context is high"
	// is true when said, instead of firing at 60% of the raw window while
	// compaction sits ~30 points away.
	ptGuardOccupancy = 0.85
)

type prematureTerminationGuard struct {
	errs  []bool
	fired bool
}

func newPrematureTerminationGuard() *prematureTerminationGuard {
	return &prematureTerminationGuard{}
}

func (g *prematureTerminationGuard) reset() {
	g.errs = nil
	g.fired = false
}

func (g *prematureTerminationGuard) recordToolStep(isError bool) {
	g.errs = append(g.errs, isError)
	if len(g.errs) > ptGuardWindow {
		g.errs = g.errs[len(g.errs)-ptGuardWindow:]
	}
}

// #5199-user-report: compaction-relative fill (tokens vs the ACTUAL
// auto-compact threshold), not the raw window - the raw-window ratio
// reads "nearly exhausted" at 60% while compaction fires around 90%.
