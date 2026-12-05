package agentruntime

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/topcheer/ggcode/internal/memory"
)

func curatorSlotPath(mem *memory.AutoMemory) string {
	return filepath.Join(mem.Dir(), curatorSweepSlotFile)
}

func readCuratorSlot(t *testing.T, mem *memory.AutoMemory) sweepSlotState {
	t.Helper()
	raw, err := os.ReadFile(curatorSlotPath(mem))
	if err != nil {
		t.Fatalf("slot file: %v", err)
	}
	var st sweepSlotState
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatalf("slot json: %v", err)
	}
	return st
}

func writeCuratorSlot(t *testing.T, mem *memory.AutoMemory, st sweepSlotState) {
	t.Helper()
	if err := writeSweepSlot(curatorSlotPath(mem), st); err != nil {
		t.Fatal(err)
	}
}

func injectCuratorJitter(t *testing.T, d time.Duration) {
	t.Helper()
	prev := curatorSweepJitter
	curatorSweepJitter = func() time.Duration { return d }
	t.Cleanup(func() { curatorSweepJitter = prev })
}

// 2026-12-01: a fleet restart made every instance curate its whole backlog
// at t=0 from boot (N x ceil(backlog/40) concurrent LLM calls). The first
// startup-sweep chunk must wait a random jitter; the event-driven loop is
// unaffected.
func TestMemoryCurator_StartupSweepNeverRunsAtBoot(t *testing.T) {
	withTestHome(t)
	injectCuratorJitter(t, 600*time.Millisecond)
	project := memory.NewProjectAutoMemory(t.TempDir())
	if err := project.SaveMemory("herd-key", "body"); err != nil {
		t.Fatal(err)
	}
	fake := &fakeCuratorProvider{response: `{"actions":[]}`}
	cur := NewMemoryCurator(nil, project, fake, MemoryCuratorOptions{})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cur.Start(ctx)
	defer cur.Stop()

	time.Sleep(250 * time.Millisecond)
	if n := fake.callCount(); n != 0 {
		t.Fatalf("sweep ran at boot despite jitter: %d LLM call(s) within 250ms", n)
	}
	deadline := time.Now().Add(3 * time.Second)
	for fake.callCount() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("sweep never ran after the jitter window")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A store whose slot a live instance holds (fresh Running mark) is left out
// of this instance's pass; its own store is still swept.

// A stale Running mark (crashed instance, older than sweepSlotStaleAfter) is
// reclaimable, so a dead holder cannot starve the store forever.

// Slots stay held for the WHOLE pass (several chunks), and the heartbeat
// re-stamps them so a pass longer than sweepSlotStaleAfter is not reclaimed.
func TestMemoryCurator_SlotsHeldAcrossChunksAndHeartbeat(t *testing.T) {
	withTestHome(t)
	project := memory.NewProjectAutoMemory(t.TempDir())
	for i := 0; i < memoryCuratorSweepChunk+3; i++ {
		if err := project.SaveMemory("k-"+strings.Repeat("x", i+1), "body"); err != nil {
			t.Fatal(err)
		}
	}
	cur := NewMemoryCurator(nil, project, &fakeCuratorProvider{response: `{"actions":[]}`}, MemoryCuratorOptions{})
	if _, more := cur.nextSweepChunk(); !more {
		t.Fatal("expected more chunks pending")
	}
	if st := readCuratorSlot(t, project); !st.Running {
		t.Fatal("slot must be held between chunks of the same pass")
	}
	old := time.Now().Add(-5 * time.Minute)
	writeCuratorSlot(t, project, sweepSlotState{Running: true, StartedAt: old})
	refreshCuratorSweepSlots(nil, project, time.Now)
	if st := readCuratorSlot(t, project); time.Since(st.StartedAt) > time.Minute {
		t.Fatalf("heartbeat must re-stamp a running slot: started %s", st.StartedAt)
	}

	// a non-running slot is left alone by the heartbeat
	writeCuratorSlot(t, project, sweepSlotState{Running: false, StartedAt: old})
	refreshCuratorSweepSlots(nil, project, time.Now)
	if st := readCuratorSlot(t, project); st.Running || !st.StartedAt.Equal(old) {
		t.Fatalf("heartbeat must not touch a released slot: %+v", st)
	}
	// releaseSweepSlots is idempotent
	cur.releaseSweepSlots()
	cur.releaseSweepSlots()
}

// A store whose slot a live instance holds (fresh Running mark) is left out
// of this instance's pass; its own store is still swept.
func TestMemoryCurator_SweepSkipsStoreHeldByAnotherInstance(t *testing.T) {
	withTestHome(t)
	project := memory.NewProjectAutoMemory(t.TempDir())
	global := memory.NewProjectAutoMemory(t.TempDir())
	for _, k := range []string{"proj-a", "proj-b"} {
		if err := project.SaveMemory(k, "body"); err != nil {
			t.Fatal(err)
		}
	}
	if err := global.SaveMemory("glob-a", "body"); err != nil {
		t.Fatal(err)
	}

	writeCuratorSlot(t, global, sweepSlotState{Running: true, StartedAt: time.Now()})

	cur := NewMemoryCurator(global, project, &fakeCuratorProvider{response: `{"actions":[]}`}, MemoryCuratorOptions{})
	chunk, more := cur.nextSweepChunk()
	if len(chunk) != 2 || more {
		t.Fatalf("expected the 2 project keys only (single chunk), got %d keys more=%v: %+v", len(chunk), more, chunk)
	}
	for _, ev := range chunk {
		if ev.Scope != "project" {
			t.Fatalf("global scope must be skipped while another instance holds its slot, got %+v", ev)
		}
	}

	if st := readCuratorSlot(t, global); !st.Running {
		t.Fatal("held slot must not be released by the instance that did not acquire it")
	}
	if st := readCuratorSlot(t, project); !st.Running {
		t.Fatal("project slot must be held for the duration of the pass")
	}

	if c, _ := cur.nextSweepChunk(); len(c) != 0 {
		t.Fatalf("expected completion signal, got %d keys", len(c))
	}
	if st := readCuratorSlot(t, project); st.Running {
		t.Fatal("project slot must be released when the pass completes")
	}
	if st := readCuratorSlot(t, global); !st.Running {
		t.Fatal("global slot must still be marked running (owned by the other instance)")
	}
}

// A stale Running mark (crashed instance, older than sweepSlotStaleAfter) is
// reclaimable, so a dead holder cannot starve the store forever.
func TestMemoryCurator_SweepReclaimsStaleSlot(t *testing.T) {
	withTestHome(t)
	global := memory.NewProjectAutoMemory(t.TempDir())
	if err := global.SaveMemory("glob-a", "body"); err != nil {
		t.Fatal(err)
	}
	writeCuratorSlot(t, global, sweepSlotState{Running: true, StartedAt: time.Now().Add(-2 * sweepSlotStaleAfter)})

	cur := NewMemoryCurator(global, nil, &fakeCuratorProvider{response: `{"actions":[]}`}, MemoryCuratorOptions{})
	chunk, _ := cur.nextSweepChunk()
	if len(chunk) != 1 || chunk[0].Scope != "global" {
		t.Fatalf("stale slot must be reclaimed: %+v", chunk)
	}
	if st := readCuratorSlot(t, global); !st.Running || time.Since(st.StartedAt) > time.Minute {
		t.Fatalf("slot must be re-stamped by the new holder: %+v", st)
	}
}
