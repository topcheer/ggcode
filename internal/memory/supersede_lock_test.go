package memory

import (
	"fmt"
	"sync"
	"testing"
)

// ApplySupersession rewrites the shared .superseded.json sidecar
// (load -> add records -> full overwrite). Only the final rename was locked,
// so concurrent save_memory calls from parallel subagents - separate
// AutoMemory instances over the same directory - each loaded the index, added
// their own record and overwrote each other: last writer wins and the other
// writer's supersede record was silently lost. Meant to run under -race.
func TestApplySupersession_ConcurrentWritersKeepEveryRecord(t *testing.T) {
	const writers = 16
	// A few rounds: the lost update needs two writers to overlap inside the
	// load->save window, so one round alone could pass by luck on a fast box.
	for round := 0; round < 5; round++ {
		dir := t.TempDir()
		instances := make([]*AutoMemory, writers)
		for i := range instances {
			instances[i] = &AutoMemory{dir: dir}
		}

		var wg sync.WaitGroup
		start := make(chan struct{})
		errs := make(chan error, writers)
		for i := 0; i < writers; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				<-start
				errs <- instances[i].ApplySupersession(fmt.Sprintf("winner-%d", i), []string{fmt.Sprintf("loser-%d", i)})
			}(i)
		}
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				t.Fatalf("round %d: ApplySupersession: %v", round, err)
			}
		}

		idx := (&AutoMemory{dir: dir}).loadSuperseded()
		if len(idx.Entries) != writers {
			t.Fatalf("round %d: %d concurrent supersede writes left %d records, want %d (lost update)", round, writers, len(idx.Entries), writers)
		}
		for i := 0; i < writers; i++ {
			loser := fmt.Sprintf("loser-%d", i)
			rec := idx.Entries[loser]
			if rec == nil || rec.By != fmt.Sprintf("winner-%d", i) {
				t.Fatalf("round %d: record for %q is %+v, want superseded by winner-%d", round, loser, rec, i)
			}
		}
	}
}
