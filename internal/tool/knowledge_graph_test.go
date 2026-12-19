package tool

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func newKGTool(t *testing.T) (*KnowledgeGraphTool, string) {
	t.Helper()
	dir := t.TempDir()
	tool := &KnowledgeGraphTool{WorkingDir: dir}
	return tool, dir
}

func TestKGInvalidNodeType(t *testing.T) {
	tool, _ := newKGTool(t)
	r, _ := tool.Execute(context.Background(), json.RawMessage(`{"action":"add","type":"invalid","title":"Test"}`))
	if !r.IsError {
		t.Error("expected error for invalid node type")
	}
}

func TestKGInvalidEdgeType(t *testing.T) {
	tool, _ := newKGTool(t)
	tool.Execute(context.Background(), json.RawMessage(`{"action":"add","id":"a","type":"entity","title":"A"}`))
	tool.Execute(context.Background(), json.RawMessage(`{"action":"add","id":"b","type":"entity","title":"B"}`))

	r, _ := tool.Execute(context.Background(), json.RawMessage(`{"action":"link","id":"a","to":"b","type":"invalid-edge"}`))
	if !r.IsError {
		t.Error("expected error for invalid edge type")
	}
}

func TestKGAddMissingTitle(t *testing.T) {
	tool, _ := newKGTool(t)
	r, _ := tool.Execute(context.Background(), json.RawMessage(`{"action":"add","type":"note"}`))
	if !r.IsError {
		t.Error("expected error for missing title")
	}
}

func TestKGSlugify(t *testing.T) {
	cases := []struct {
		input    string
		expected string
	}{
		{"Use Go for Backend", "use-go-for-backend"},
		{"Test_Node", "test-node"},
		{"Path/To/Module", "path-to-module"},
		{"Double  Space", "double-space"},
	}
	for _, c := range cases {
		got := slugify(c.input)
		if got != c.expected {
			t.Errorf("slugify(%q) = %q, want %q", c.input, got, c.expected)
		}
	}
}

func TestKGAddAndList(t *testing.T) {
	tool, _ := newKGTool(t)

	r, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"add","type":"decision","title":"Use Go for backend","content":"Go for performance","status":"accepted","tags":["architecture"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if r.IsError {
		t.Fatalf("add failed: %s", r.Content)
	}

	r, err = tool.Execute(context.Background(), json.RawMessage(`{"action":"add","type":"pattern","title":"Repository Pattern","content":"Use repos for data access"}`))
	if err != nil {
		t.Fatal(err)
	}
	if r.IsError {
		t.Fatalf("add pattern failed: %s", r.Content)
	}

	r, err = tool.Execute(context.Background(), json.RawMessage(`{"action":"list"}`))
	if err != nil {
		t.Fatal(err)
	}
	if r.IsError {
		t.Fatalf("list failed: %s", r.Content)
	}
	if !contains(r.Content, "Use Go for backend") {
		t.Errorf("list missing decision: %s", r.Content)
	}
	if !contains(r.Content, "Repository Pattern") {
		t.Errorf("list missing pattern: %s", r.Content)
	}
}

func TestKGAddUpdate(t *testing.T) {
	tool, _ := newKGTool(t)

	_, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"add","id":"arch-1","type":"entity","title":"Auth Module","content":"Handles login"}`))
	if err != nil {
		t.Fatal(err)
	}

	_, err = tool.Execute(context.Background(), json.RawMessage(`{"action":"add","id":"arch-1","type":"entity","title":"Auth Module v2","content":"Handles login + OAuth"}`))
	if err != nil {
		t.Fatal(err)
	}

	r, _ := tool.Execute(context.Background(), json.RawMessage(`{"action":"query","query":"v2"}`))
	if !contains(r.Content, "Auth Module v2") {
		t.Errorf("update not reflected: %s", r.Content)
	}

	r, _ = tool.Execute(context.Background(), json.RawMessage(`{"action":"stats"}`))
	if !contains(r.Content, "1/") {
		t.Errorf("expected 1 node, got: %s", r.Content)
	}
}

func TestKGLinkAndTrace(t *testing.T) {
	tool, _ := newKGTool(t)

	for _, p := range []struct{ id, title, typ string }{
		{"auth", "Auth Module", "entity"},
		{"oauth", "OAuth Provider", "entity"},
		{"session", "Session Manager", "entity"},
	} {
		_, err := tool.Execute(context.Background(), mustMarshal(map[string]interface{}{
			"action": "add", "id": p.id, "type": p.typ, "title": p.title,
		}))
		if err != nil {
			t.Fatal(err)
		}
	}

	r, err := tool.Execute(context.Background(), json.RawMessage(`{"action":"link","id":"auth","to":"oauth","type":"depends-on"}`))
	if err != nil {
		t.Fatal(err)
	}
	if r.IsError {
		t.Fatalf("link failed: %s", r.Content)
	}

	_, _ = tool.Execute(context.Background(), json.RawMessage(`{"action":"link","id":"oauth","to":"session","type":"relates-to"}`))

	r, _ = tool.Execute(context.Background(), json.RawMessage(`{"action":"trace","id":"auth"}`))
	if !contains(r.Content, "depends-on") {
		t.Errorf("trace missing depends-on edge: %s", r.Content)
	}
	if !contains(r.Content, "OAuth Provider") {
		t.Errorf("trace missing target: %s", r.Content)
	}
	if !contains(r.Content, "relates-to") {
		t.Errorf("trace missing 2nd hop: %s", r.Content)
	}
}

func TestKGLinkDuplicate(t *testing.T) {
	tool, _ := newKGTool(t)
	tool.Execute(context.Background(), json.RawMessage(`{"action":"add","id":"a","type":"entity","title":"A"}`))
	tool.Execute(context.Background(), json.RawMessage(`{"action":"add","id":"b","type":"entity","title":"B"}`))

	r, _ := tool.Execute(context.Background(), json.RawMessage(`{"action":"link","id":"a","to":"b","type":"relates-to"}`))
	if contains(r.Content, "already exists") {
		t.Fatal("first link should not be duplicate")
	}

	r, _ = tool.Execute(context.Background(), json.RawMessage(`{"action":"link","id":"a","to":"b","type":"relates-to"}`))
	if !contains(r.Content, "already exists") {
		t.Errorf("expected duplicate edge: %s", r.Content)
	}
}

func TestKGDeleteRemovesEdges(t *testing.T) {
	tool, _ := newKGTool(t)
	tool.Execute(context.Background(), json.RawMessage(`{"action":"add","id":"a","type":"entity","title":"A"}`))
	tool.Execute(context.Background(), json.RawMessage(`{"action":"add","id":"b","type":"entity","title":"B"}`))
	tool.Execute(context.Background(), json.RawMessage(`{"action":"link","id":"a","to":"b","type":"relates-to"}`))

	r, _ := tool.Execute(context.Background(), json.RawMessage(`{"action":"delete","id":"b"}`))
	if r.IsError {
		t.Fatalf("delete failed: %s", r.Content)
	}
	if !contains(r.Content, "1 edges") {
		t.Errorf("expected 1 edge removed: %s", r.Content)
	}
}

func TestKGQueryByType(t *testing.T) {
	tool, _ := newKGTool(t)
	tool.Execute(context.Background(), json.RawMessage(`{"action":"add","type":"decision","title":"Decision One"}`))
	tool.Execute(context.Background(), json.RawMessage(`{"action":"add","type":"pattern","title":"Pattern One"}`))

	r, _ := tool.Execute(context.Background(), json.RawMessage(`{"action":"query","type":"decision"}`))
	if !contains(r.Content, "Decision One") {
		t.Errorf("missing result: %s", r.Content)
	}
	if contains(r.Content, "Pattern One") {
		t.Errorf("type filter not applied: %s", r.Content)
	}
}

func TestKGStats(t *testing.T) {
	tool, _ := newKGTool(t)
	tool.Execute(context.Background(), json.RawMessage(`{"action":"add","type":"decision","title":"D1","status":"accepted"}`))
	tool.Execute(context.Background(), json.RawMessage(`{"action":"add","type":"note","title":"N1"}`))

	r, _ := tool.Execute(context.Background(), json.RawMessage(`{"action":"stats"}`))
	if !contains(r.Content, "2/") {
		t.Errorf("expected 2 nodes: %s", r.Content)
	}
	if !contains(r.Content, "decision: 1") {
		t.Errorf("missing decision count: %s", r.Content)
	}
	if !contains(r.Content, "note: 1") {
		t.Errorf("missing note count: %s", r.Content)
	}
}

func TestKGEmptyList(t *testing.T) {
	tool, _ := newKGTool(t)
	r, _ := tool.Execute(context.Background(), json.RawMessage(`{"action":"list"}`))
	if !contains(r.Content, "empty") {
		t.Errorf("expected empty message: %s", r.Content)
	}
}

func TestKGEmptyQuery(t *testing.T) {
	tool, _ := newKGTool(t)
	r, _ := tool.Execute(context.Background(), json.RawMessage(`{"action":"query","query":"nothing"}`))
	if !contains(r.Content, "No matching") {
		t.Errorf("expected no results: %s", r.Content)
	}
}

func TestKGPersistenceAcrossInstances(t *testing.T) {
	dir := t.TempDir()

	tool1 := &KnowledgeGraphTool{WorkingDir: dir}
	_, err := tool1.Execute(context.Background(), json.RawMessage(`{"action":"add","id":"test","type":"decision","title":"Persisted Decision"}`))
	if err != nil {
		t.Fatal(err)
	}

	tool2 := &KnowledgeGraphTool{WorkingDir: dir}
	r, err := tool2.Execute(context.Background(), json.RawMessage(`{"action":"list"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !contains(r.Content, "Persisted Decision") {
		t.Errorf("persistence failed - node not found: %s", r.Content)
	}

	if _, err := os.Stat(filepath.Join(dir, ".ggcode", kgFileName)); os.IsNotExist(err) {
		t.Error("knowledge-graph.json file not created")
	}
}

func TestKGTraceNoOutgoing(t *testing.T) {
	tool, _ := newKGTool(t)
	tool.Execute(context.Background(), json.RawMessage(`{"action":"add","id":"solo","type":"entity","title":"Solo Entity"}`))

	r, _ := tool.Execute(context.Background(), json.RawMessage(`{"action":"trace","id":"solo"}`))
	if !contains(r.Content, "no outgoing") {
		t.Errorf("expected no relationships: %s", r.Content)
	}
}

func mustMarshal(m map[string]interface{}) json.RawMessage {
	b, _ := json.Marshal(m)
	return b
}

func TestKnowledgeGraphPartialUpdatePreservesType(t *testing.T) {
	tool, _ := newKGTool(t)

	add := `{"action":"add","id":"d1","title":"Use context pinning","type":"decision","content":"decided"}`
	if r, err := tool.Execute(context.Background(), json.RawMessage(add)); err != nil || r.IsError {
		t.Fatalf("add: %v %s", err, r.Content)
	}

	upd := `{"action":"add","id":"d1","title":"Use context pinning v2","status":"superseded"}`
	if r, err := tool.Execute(context.Background(), json.RawMessage(upd)); err != nil || r.IsError {
		t.Fatalf("update: %v %s", err, r.Content)
	}
	r, _ := tool.Execute(context.Background(), json.RawMessage(`{"action":"list"}`))
	if !contains(r.Content, "[decision] (1)") {
		t.Errorf("partial update demoted node type: %s", r.Content)
	}

	chg := `{"action":"add","id":"d1","title":"Use context pinning v2","type":"note"}`
	if r, err := tool.Execute(context.Background(), json.RawMessage(chg)); err != nil || r.IsError {
		t.Fatalf("explicit change: %v %s", err, r.Content)
	}
	r, _ = tool.Execute(context.Background(), json.RawMessage(`{"action":"list"}`))
	if !contains(r.Content, "[note] (1)") {
		t.Errorf("explicit type change not applied: %s", r.Content)
	}
}

// A store that no longer parses used to fail every call until someone deleted
// the file by hand. It is moved aside as <file>.corrupt-<ts> (a timestamp, so
// a second corruption never overwrites the first copy), the tool starts from
// an empty graph, and the next save writes a clean file.
func TestKGRecoversFromCorruptStore(t *testing.T) {
	kg, dir := newKGTool(t)
	path := filepath.Join(dir, ".ggcode", kgFileName)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{\"nodes\": {\"a\": "), 0644); err != nil {
		t.Fatal(err)
	}

	r, err := kg.Execute(context.Background(), json.RawMessage(`{"action":"list"}`))
	if err != nil || r.IsError {
		t.Fatalf("a corrupt store must not fail the tool: %v %s", err, r.Content)
	}
	if quarantined, _ := filepath.Glob(path + ".corrupt-*"); len(quarantined) != 1 {
		t.Fatalf("expected one quarantined copy %s.corrupt-*, got %v", path, quarantined)
	}
	if saved, _ := os.ReadFile(path); saved != nil {
		t.Fatalf("the corrupt file must be moved aside, not left in place (%q)", saved)
	}

	add := `{"action":"add","title":"Recovered","type":"note","content":"after corruption"}`
	if r, err := kg.Execute(context.Background(), json.RawMessage(add)); err != nil || r.IsError {
		t.Fatalf("add after recovery: %v %s", err, r.Content)
	}
	data, err := os.ReadFile(path)
	if err != nil || !json.Valid(data) {
		t.Fatalf("save after recovery must write a valid store: %v %q", err, data)
	}
	fresh := &KnowledgeGraphTool{WorkingDir: dir}
	r, _ = fresh.Execute(context.Background(), json.RawMessage(`{"action":"list"}`))
	if !strings.Contains(r.Content, "Recovered") {
		t.Errorf("node added after recovery must persist for a new instance, got %s", r.Content)
	}
}

// A file that becomes unreadable between load and save must be kept, not
// overwritten by the save that cannot merge it.
func TestKGSaveQuarantinesFileCorruptedAfterLoad(t *testing.T) {
	kg, dir := newKGTool(t)
	path := filepath.Join(dir, ".ggcode", kgFileName)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{}"), 0644); err != nil {
		t.Fatal(err)
	}
	if r, _ := kg.Execute(context.Background(), json.RawMessage(`{"action":"list"}`)); r.IsError {
		t.Fatalf("load: %s", r.Content)
	}
	// External damage after load().
	if err := os.WriteFile(path, []byte("not json"), 0644); err != nil {
		t.Fatal(err)
	}
	add := `{"action":"add","title":"After damage","type":"note","content":"x"}`
	if r, err := kg.Execute(context.Background(), json.RawMessage(add)); err != nil || r.IsError {
		t.Fatalf("add: %v %s", err, r.Content)
	}
	if quarantined, _ := filepath.Glob(path + ".corrupt-*"); len(quarantined) != 1 {
		t.Fatalf("the damaged file must be quarantined by the save, got %v", quarantined)
	}
	data, _ := os.ReadFile(path)
	if !json.Valid(data) || !strings.Contains(string(data), "After damage") {
		t.Fatalf("save must write a clean store, got %q", data)
	}
}
