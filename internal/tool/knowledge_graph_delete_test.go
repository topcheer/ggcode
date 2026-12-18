package tool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func kgRun(t *testing.T, tool *KnowledgeGraphTool, args string) Result {
	t.Helper()
	res, err := tool.Execute(context.Background(), json.RawMessage(args))
	if err != nil {
		t.Fatalf("%s: %v", args, err)
	}
	if res.IsError {
		t.Fatalf("%s: %s", args, res.Content)
	}
	return res
}

func kgFile(t *testing.T, dir string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, ".ggcode", kgFileName))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// Regression: save() merged the on-disk store back in, which re-added every
// node (and edge) the delete had just removed, so deletes never stuck.
func TestKGDeleteIsNotResurrectedBySaveMerge(t *testing.T) {
	tool, dir := newKGTool(t)
	kgRun(t, tool, `{"action":"add","id":"a","type":"entity","title":"A"}`)
	kgRun(t, tool, `{"action":"add","id":"b","type":"entity","title":"B"}`)
	kgRun(t, tool, `{"action":"link","id":"a","to":"b","type":"relates-to"}`)

	res := kgRun(t, tool, `{"action":"delete","id":"b"}`)
	if !strings.Contains(res.Content, "1 edges") {
		t.Errorf("expected the touching edge to be removed: %s", res.Content)
	}
	if !strings.Contains(res.Content, "Remaining: 1 nodes, 0 edges") {
		t.Errorf("post-delete counts must exclude the deleted node: %s", res.Content)
	}

	if data := kgFile(t, dir); strings.Contains(data, `"id": "b"`) || strings.Contains(data, `"to": "b"`) {
		t.Errorf("BUG: node b (or an edge to it) still on disk after delete:\n%s", data)
	}

	// Later writes on the same instance must not bring it back either.
	kgRun(t, tool, `{"action":"add","id":"c","type":"note","title":"C"}`)
	if data := kgFile(t, dir); strings.Contains(data, `"id": "b"`) || strings.Contains(data, `"to": "b"`) {
		t.Errorf("BUG: node b resurrected by a later save:\n%s", data)
	}
	if q := kgRun(t, tool, `{"action":"query","query":"B"}`); strings.Contains(q.Content, "b") {
		t.Errorf("query still finds deleted node b: %s", q.Content)
	}
	if l := kgRun(t, tool, `{"action":"list"}`); strings.Contains(l.Content, "- b:") || strings.Contains(l.Content, "- b ") {
		t.Errorf("list still shows deleted node b: %s", l.Content)
	}
}

// The disk merge itself must keep doing its job: another instance's additions
// made after this instance loaded are not lost by this instance's save.
func TestKGDeleteKeepsCrossInstanceMergeForAdds(t *testing.T) {
	dir := t.TempDir()
	a := &KnowledgeGraphTool{WorkingDir: dir}
	b := &KnowledgeGraphTool{WorkingDir: dir}
	kgRun(t, a, `{"action":"add","id":"x","type":"decision","title":"v1"}`)
	kgRun(t, b, `{"action":"list"}`) // b loads the store (x present)
	kgRun(t, a, `{"action":"add","id":"y","type":"note","title":"Y"}`)
	kgRun(t, b, `{"action":"add","id":"z","type":"note","title":"Z"}`)
	data := kgFile(t, dir)
	for _, id := range []string{`"id": "x"`, `"id": "y"`, `"id": "z"`} {
		if !strings.Contains(data, id) {
			t.Errorf("BUG: instance a's concurrent addition lost on b's save, missing %s:\n%s", id, data)
		}
	}
}

// A node re-created by another instance after this instance deleted it is a
// new fact, not the deleted one, and must survive the tombstone.
func TestKGDeleteTombstoneKeepsLaterRecreation(t *testing.T) {
	dir := t.TempDir()
	a := &KnowledgeGraphTool{WorkingDir: dir}
	b := &KnowledgeGraphTool{WorkingDir: dir}
	kgRun(t, a, `{"action":"add","id":"b","type":"entity","title":"old"}`)
	kgRun(t, b, `{"action":"list"}`) // b loads the store
	kgRun(t, a, `{"action":"delete","id":"b"}`)
	kgRun(t, b, `{"action":"add","id":"b","type":"entity","title":"recreated"}`)
	kgRun(t, a, `{"action":"add","id":"c","type":"note","title":"C"}`) // a saves with a disk merge
	data := kgFile(t, dir)
	if !strings.Contains(data, `"title": "recreated"`) {
		t.Errorf("BUG: later re-creation of b lost, file:\n%s", data)
	}
	if strings.Contains(data, `"title": "old"`) {
		t.Errorf("BUG: stale pre-delete version of b written back, file:\n%s", data)
	}
}
