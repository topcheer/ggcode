package agentruntime

import (
	"sync"
	"testing"
	"time"
)

const issue1155MaxDescChars = 180

func TestIssue1154SectionCollectorStopIdempotentConcurrent(t *testing.T) {
	sc := newSectionCollector(t.TempDir())
	sc.Start()

	const callers = 8
	var wg sync.WaitGroup
	wg.Add(callers)
	for i := 0; i < callers; i++ {
		go func() {
			defer wg.Done()
			sc.Stop()
		}()
	}
	stopped := make(chan struct{})
	go func() {
		wg.Wait()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(15 * time.Second):
		t.Fatal("concurrent Stop calls did not finish (possible deadlock)")
	}

	select {
	case <-sc.done:
	default:
		t.Error("background loop did not exit after Stop")
	}

	sc.Stop()
	sc.Stop()
}

func TestIssue1154SectionCollectorLifecycleEdges(t *testing.T) {
	sc := newSectionCollector(t.TempDir())
	sc.Start()
	sc.Start()
	doneSignal := make(chan struct{})
	go func() {
		sc.Stop()
		close(doneSignal)
	}()
	select {
	case <-doneSignal:
	case <-time.After(15 * time.Second):
		t.Fatal("Stop after duplicate Start hung")
	}

	sc2 := newSectionCollector(t.TempDir())
	finished := make(chan struct{})
	go func() {
		sc2.Stop()
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(15 * time.Second):
		t.Fatal("Stop without Start hung waiting for done")
	}

	sc2.Start()
	select {
	case <-sc2.done:
	case <-time.After(15 * time.Second):
		t.Fatal("loop started after Stop did not observe closed stop channel")
	}
}

func TestIssue1154GlobalCollectorInitStopSnapshotRaceStress(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	defer StopGlobalSectionCollector()

	dirs := []string{dirA, dirB}
	const workers = 6
	const iterations = 12
	var wg sync.WaitGroup
	stopCh := make(chan struct{})
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				select {
				case <-stopCh:
					return
				default:
				}
				switch w % 3 {
				case 0:
					InitGlobalSectionCollector(dirs[w%len(dirs)])
				case 1:
					GlobalSectionSnapshot()
				default:
					StopGlobalSectionCollector()
				}
				time.Sleep(time.Millisecond)
			}
		}(w)
	}
	allDone := make(chan struct{})
	go func() {
		wg.Wait()
		close(allDone)
	}()
	select {
	case <-allDone:
	case <-time.After(60 * time.Second):
		close(stopCh)
		t.Fatal("global collector stress test exceeded deadline")
	}

	InitGlobalSectionCollector(dirA)
	if _, ok := GlobalSectionSnapshot(); !ok {
		t.Fatal("expected available snapshot after final Init")
	}
}
