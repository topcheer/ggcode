package agent

import (
	"fmt"
	"sync"
	"testing"
)

// a.lastTool is written under a.mu in executeTool (agent_tool.go). The
// interrupt snapshot in runStreamEpilogue used to read it bare while a
// cancelled tool call was still in flight; run with -race, an unlocked read
// is reported here.
func TestLastToolNameReadUnderLock(t *testing.T) {
	a := &Agent{}
	const readers, rounds = 8, 500

	var wg sync.WaitGroup
	for r := 0; r < readers; r++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < rounds; i++ {
				_ = a.lastToolName()
			}
		}()
	}
	for i := 0; i < rounds; i++ {
		a.mu.Lock()
		a.lastTool = fmt.Sprintf("tool-%d", i)
		a.mu.Unlock()
	}
	wg.Wait()

	if got := a.lastToolName(); got != fmt.Sprintf("tool-%d", rounds-1) {
		t.Fatalf("lastToolName = %q, want the last written value", got)
	}
}
