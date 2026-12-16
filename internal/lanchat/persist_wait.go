package lanchat

import (
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/safego"
)

// hubPersistWait bounds how long Close waits for an async pin save.
const hubPersistWait = 2 * time.Second

// waitHubPersist waits for the hub's in-flight persistence goroutines, up to
// d, so a caller that removes the store directory right after Close never
// races a save that is still writing.
func waitHubPersist(wg interface{ Wait() }, d time.Duration) {
	done := make(chan struct{})
	safego.Go("lanchat.persistWait", func() {
		wg.Wait()
		close(done)
	})
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		debug.Log("lanchat", "close: persistence still running after %s", d)
	}
}
