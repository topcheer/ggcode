# Quality regression detection

Code: `internal/agent/quality_regression.go`; scorer `internal/agent/response_quality.go`;
call site `maybeReflect` in `internal/agent/reflection.go` (from `RunStreamWithContent`,
`internal/agent/agent.go`).

`ResponseQualityScorer` keeps one `QualityEntry` per finished run (score, `Signals.IterationRatio`,
`Signals.ErrorRate`, provider, model). After every `ScoreRun`, `maybeDetectRegression()` compares
the latest entry with the baseline of the same provider/model pair:

- Baseline = up to `regressionWindow = 10` previous entries for that pair; below
  `regressionMinHistory = 3` nothing is compared.
- Signals: `scoreDrop = baselineMean - current >= regressionScoreDrop (0.15)`;
  `IterationRatio > baselineMean * regressionIterationMultiple (1.6)`;
  `ErrorRate > max(regressionErrorFloor 0.15, baselineMean * regressionErrorMultiple 1.8)`.
- Severity (`classifyRegression`): drop >= 0.35 `severe`, >= 0.25 `moderate`, >= 0.15 `minor`;
  otherwise iteration ratio >= 2x baseline `moderate` / >= 1.6x `minor`; otherwise error-rate
  regression `minor`; otherwise score below the baseline minimum - 0.05 `minor`; else `none`.

A detected regression is stored as `latestRegression` on the scorer and written to the
`agent` debug log as `[quality regression: <severity>] <provider>/<model> run scored %.3f vs
baseline %.3f (n=%d): <signals>. Investigate recent config/model/context changes that may have
degraded agent quality.` It never blocks or injects anything into the conversation. The
provider's own reflection handler (`reflectionFunc`) runs afterwards in a goroutine.
