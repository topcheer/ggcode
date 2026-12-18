package tool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// Regression: two KnowledgeGraphTool instances sharing one file (the Clone()
// a sub-agent gets) each did an unsynchronized read-modify-write. When both
// saves read the old disk state before either rename landed, the second one
// silently dropped the first instance's node. save() now holds a file lock
// across read-merge-write, so the second save re-reads the first one's write.
func TestKGConcurrentInstanceAddsBothSurvive(t *testing.T) {
	for round := 0; round < 25; round++ {
		dir := t.TempDir()
		a := &KnowledgeGraphTool{WorkingDir: dir}
		b := &KnowledgeGraphTool{WorkingDir: dir}
		if _, err := a.load(); err != nil {
			t.Fatal(err)
		}
		if _, err := b.load(); err != nil {
			t.Fatal(err)
		}

		var wg sync.WaitGroup
		start := make(chan struct{})
		for _, tc := range []struct {
			tool *KnowledgeGraphTool
			id   string
		}{{a, "node-a"}, {b, "node-b"}} {
			wg.Add(1)
			go func(tool *KnowledgeGraphTool, id string) {
				defer wg.Done()
				<-start
				if r, _ := tool.Execute(context.Background(), json.RawMessage(
					`{"action":"add","id":"`+id+`","type":"note","title":"`+id+`"}`)); r.IsError {
					t.Errorf("add %s: %s", id, r.Content)
				}
			}(tc.tool, tc.id)
		}
		close(start)
		wg.Wait()

		data, err := os.ReadFile(filepath.Join(dir, ".ggcode", kgFileName))
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{`"id": "node-a"`, `"id": "node-b"`} {
			if !strings.Contains(string(data), id) {
				t.Fatalf("round %d: concurrent add lost, missing %s in:\n%s", round, id, data)
			}
		}
	}
}

// Regression: a stale instance's save reverted another instance's newer
// update of the SAME node id. The disk merge only filled in missing ids, so
// the stale in-memory copy won over the newer on-disk write. The merge now
// keeps the newer UpdatedAt version.
func TestKGStaleInstanceKeepsOtherInstancesNewerNode(t *testing.T) {
	dir := t.TempDir()
	a := &KnowledgeGraphTool{WorkingDir: dir}
	b := &KnowledgeGraphTool{WorkingDir: dir}
	kgRun(t, a, `{"action":"add","id":"x","type":"decision","title":"v1"}`)
	kgRun(t, b, `{"action":"list"}`) // b caches x=v1
	kgRun(t, a, `{"action":"add","id":"x","type":"decision","title":"v2"}`)
	kgRun(t, b, `{"action":"add","id":"y","type":"note","title":"Y"}`) // b saves its stale cache

	data := kgFile(t, dir)
	if strings.Contains(data, `"title": "v1"`) {
		t.Fatalf("BUG: instance b's stale cache reverted x to v1:\n%s", data)
	}
	if !strings.Contains(data, `"title": "v2"`) {
		t.Fatalf("newer x=v2 lost:\n%s", data)
	}
	if !strings.Contains(data, `"id": "y"`) {
		t.Fatalf("b's own addition lost:\n%s", data)
	}
}

// Regression: after one instance deletes a node, a second instance whose
// cache still holds the pre-delete store must not resurrect it when its own
// add triggers the save-time disk merge.
func TestKGDeleteNotResurrectedByOtherInstanceAdd(t *testing.T) {
	dir := t.TempDir()
	a := &KnowledgeGraphTool{WorkingDir: dir}
	b := &KnowledgeGraphTool{WorkingDir: dir}
	kgRun(t, a, `{"action":"add","id":"gone","type":"entity","title":"old"}`)
	kgRun(t, b, `{"action":"list"}`) // b caches the node
	kgRun(t, a, `{"action":"delete","id":"gone"}`)
	kgRun(t, b, `{"action":"add","id":"fresh","type":"note","title":"F"}`)

	data := kgFile(t, dir)
	if strings.Contains(data, `"id": "gone"`) {
		t.Fatalf("BUG: deleted node resurrected by another instance's add:\n%s", data)
	}
	if !strings.Contains(data, `"id": "fresh"`) {
		t.Fatalf("other instance's add lost:\n%s", data)
	}
}
