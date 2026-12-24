package tui2

import (
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"
)

// lineEmitterLines / lineEmitterInterval are the stream
// TestPausedRowCountsLinesFromRealRunCommandPayloads asks the helper for:
// the 300 lines at 10 ms per line the bash `for i in $(seq 1 300)` loop used
// to produce.
const (
	lineEmitterLines    = 300
	lineEmitterInterval = "10ms"
)

// TestHelperEmitLines is the line emitter behind
// TestPausedRowCountsLinesFromRealRunCommandPayloads (the os.Args[0]
// helper-process pattern, like TestHelperFakeMCPServerProcess in
// agentruntime). Re-run as
//
//	'<test binary>' '-test.run=^TestHelperEmitLines$' -- <n> <interval>
//
// it prints line-1..line-<n>, sleeping <interval> between lines, and exits
// before the testing framework can add its own trailing "PASS" line - the
// stream's newline count is the contract under test. RunCommand's input has
// no env field, so the `--` args are the guard; a plain `go test` run leaves
// this a no-op. Emitting from the binary instead of
// `for i in $(seq 1 300); do echo line-$i; sleep 0.01; done` keeps the
// fixture off POSIX shell syntax, which the PowerShell runner on Windows
// rejects (parse error -> IsError before the first window).
func TestHelperEmitLines(t *testing.T) {
	var rest []string
	for i, a := range os.Args {
		if a == "--" {
			rest = os.Args[i+1:]
			break
		}
	}
	if len(rest) == 0 {
		return
	}
	n, err := strconv.Atoi(rest[0])
	if err != nil || n < 0 {
		os.Exit(2)
	}
	interval := 10 * time.Millisecond
	if len(rest) > 1 {
		if interval, err = time.ParseDuration(rest[1]); err != nil {
			os.Exit(2)
		}
	}
	for i := 1; i <= n; i++ {
		fmt.Println("line-" + strconv.Itoa(i))
		if i < n {
			time.Sleep(interval)
		}
	}
	os.Exit(0)
}
