package toolreplay

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

type fakeTool struct {
	name   string
	calls  int
	result string
}

func TestHashInput_DifferentKeys(t *testing.T) {
	h1 := HashInput(json.RawMessage(`{"a":1,"b":2}`))
	h2 := HashInput(json.RawMessage(`{"b":2,"a":1}`))
	if h1 != h2 {
		t.Errorf("expected same hash for reordered keys, got %q != %q", h1, h2)
	}
}

func TestHashInput_DifferentValues(t *testing.T) {
	h1 := HashInput(json.RawMessage(`{"a":1}`))
	h2 := HashInput(json.RawMessage(`{"a":2}`))
	if h1 == h2 {
		t.Error("expected different hashes for different values")
	}
}

func TestHashInput_Empty(t *testing.T) {
	h := HashInput(nil)
	if h == "" {
		t.Error("expected non-empty hash for nil input")
	}
}

func TestReplay_StrictFIFO(t *testing.T) {
	tape := NewTape()

	e1 := Entry{ToolName: "cmd", Input: json.RawMessage(`{"x":1}`), Result: Result{Content: "first"}}
	e2 := Entry{ToolName: "cmd", Input: json.RawMessage(`{"x":1}`), Result: Result{Content: "second"}}
	tape.Record(e1)
	tape.Record(e2)

	r1, ok := tape.Lookup("cmd", json.RawMessage(`{"x":1}`), true)
	if !ok || r1.Result.Content != "first" {
		t.Fatalf("expected 'first', got %q (ok=%v)", r1.Result.Content, ok)
	}
	r2, ok := tape.Lookup("cmd", json.RawMessage(`{"x":1}`), true)
	if !ok || r2.Result.Content != "second" {
		t.Fatalf("expected 'second', got %q (ok=%v)", r2.Result.Content, ok)
	}

	_, ok = tape.Lookup("cmd", json.RawMessage(`{"x":1}`), true)
	if ok {
		t.Error("expected no match on third strict FIFO call")
	}
}

func TestReplay_NonStrictFIFO(t *testing.T) {
	tape := NewTape()
	tape.Record(Entry{ToolName: "t", Input: json.RawMessage(`{}`), Result: Result{Content: "only"}})

	for i := 0; i < 5; i++ {
		e, ok := tape.Lookup("t", json.RawMessage(`{}`), false)
		if !ok || e.Result.Content != "only" {
			t.Fatalf("call %d: expected 'only', got %q (ok=%v)", i, e.Result.Content, ok)
		}
	}
}

func TestTapeSaveLoad(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.tape.json")

	tape := NewTape()
	tape.Record(Entry{
		ToolName: "grep",
		Input:    json.RawMessage(`{"pattern":"TODO"}`),
		Result:   Result{Content: "3 matches", IsError: false},
	})
	tape.Record(Entry{
		ToolName: "read_file",
		Input:    json.RawMessage(`{"path":"main.go"}`),
		Result:   Result{Content: "package main", IsError: false},
	})

	if err := tape.Save(path); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	if _, err := os.Stat(path); err != nil {
		t.Fatalf("tape file not created: %v", err)
	}

	loaded, err := LoadTape(path)
	if err != nil {
		t.Fatalf("LoadTape failed: %v", err)
	}
	if loaded.Len() != 2 {
		t.Fatalf("expected 2 entries, got %d", loaded.Len())
	}

	e, ok := loaded.Lookup("grep", json.RawMessage(`{"pattern":"TODO"}`), true)
	if !ok {
		t.Fatal("grep entry not found after load")
	}
	if e.Result.Content != "3 matches" {
		t.Fatalf("expected '3 matches', got %q", e.Result.Content)
	}
}
