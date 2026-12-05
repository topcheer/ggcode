package agent

import (
	"bytes"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/topcheer/ggcode/internal/codehealth"
	"github.com/topcheer/ggcode/internal/debug"
)

const (
	maxComplexityGateWarnings = 5

	maxComplexityGateFires = 3

	complexityGateThreshold = 20

	complexityGateMaxLength = 120

	complexityGateMaxNesting = 5

	complexityGateAnalyzeThreshold = 1
	complexityGateAnalyzeMaxFuncs  = 1000
)

type complexityGateState struct {
	reported map[string]bool
	fires    int
}

func newComplexityGateState() *complexityGateState {
	return &complexityGateState{}
}

var complexityBaselineFn = gitBaselineMetrics

func gitBaselineMetrics(absPath, workingDir string) (map[string]codehealth.FuncMetrics, bool) {
	if workingDir == "" {
		return nil, false
	}
	out, err := exec.Command("git", "-C", workingDir, "rev-parse", "--is-inside-work-tree").Output()
	if err != nil || strings.TrimSpace(string(out)) != "true" {
		debug.Log("complexity-gate", "no git baseline for %s (not a repo: %v)", absPath, err)
		return nil, false
	}

	rel := absPath
	if r, rerr := filepath.Rel(workingDir, absPath); rerr == nil && !strings.HasPrefix(r, "..") {
		rel = r
	}

	spec := "HEAD:./" + filepath.ToSlash(rel)
	var stderr bytes.Buffer
	cmd := exec.Command("git", "-C", workingDir, "show", spec)
	cmd.Stderr = &stderr
	content, err := cmd.Output()
	if err != nil {
		msg := stderr.String()
		if strings.Contains(msg, "does not exist in") || strings.Contains(msg, "exists on disk, but not in") {

			return map[string]codehealth.FuncMetrics{}, true
		}
		debug.Log("complexity-gate", "baseline unavailable for %s: %v (%s)", rel, err, strings.TrimSpace(msg))
		return nil, false
	}

	report, err := codehealth.AnalyzeSource(rel, content, codehealth.Options{
		ThresholdComplexity: complexityGateAnalyzeThreshold,
		MaxFunctions:        complexityGateAnalyzeMaxFuncs,
	})
	if err != nil {
		debug.Log("complexity-gate", "failed to parse HEAD revision of %s: %v", rel, err)
		return nil, false
	}
	baseline := make(map[string]codehealth.FuncMetrics, len(report.TopFunctions))
	for _, fn := range report.TopFunctions {
		baseline[fn.Function] = fn
	}
	return baseline, true
}
