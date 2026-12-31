package plugin

import (
	"fmt"
	"sync"
	"testing"
)

// Readers hammering the cache must not race writers disabling servers; once
// the writers are done every entry must be visible and nothing else disabled.
func TestMCPDisabledConcurrentReadWrite(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	resetDisabledCache()
	var wg sync.WaitGroup

	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 1000; j++ {
				MCPDisabledIn("", "test")
			}
		}()
	}

	errCh := make(chan error, 5*100)
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				if err := SetMCPDisabledIn(fmt.Sprintf("ws-race-%d", n%2), fmt.Sprintf("srv-%d-%d", n, j), true); err != nil {
					errCh <- err
				}
			}
		}(i)
	}
	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Errorf("concurrent SetMCPDisabledIn: %v", err)
	}
	for n := 0; n < 5; n++ {
		for j := 0; j < 100; j++ {
			if !MCPDisabledIn(fmt.Sprintf("ws-race-%d", n%2), fmt.Sprintf("srv-%d-%d", n, j)) {
				t.Fatalf("entry disabled concurrently is not visible: ws-race-%d srv-%d-%d", n%2, n, j)
			}
		}
	}
	if MCPDisabledIn("", "test") {
		t.Fatal("a name only ever looked up must not be disabled")
	}
}
