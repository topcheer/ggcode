package tool

import (
	"context"
	"encoding/json"
	"testing"
)

type generationProbe struct{ name string }

func (g generationProbe) Name() string        { return g.name }
func (g generationProbe) Description() string { return "probe" }
func (g generationProbe) Parameters() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}
func (g generationProbe) Execute(context.Context, json.RawMessage) (Result, error) {
	return Result{Content: "ok"}, nil
}

func TestRegistryGenerationCountsRegistrations(t *testing.T) {
	r := NewRegistry()
	if r.Generation() != 0 {
		t.Fatalf("new registry generation = %d, want 0", r.Generation())
	}
	if err := r.Register(generationProbe{name: "a"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Register(generationProbe{name: "b"}); err != nil {
		t.Fatal(err)
	}
	if got := r.Generation(); got != 2 {
		t.Fatalf("generation after two registrations = %d, want 2", got)
	}
	// A rejected registration is not a change.
	if err := r.Register(generationProbe{name: "a"}); err == nil {
		t.Fatal("duplicate registration must fail")
	}
	if got := r.Generation(); got != 2 {
		t.Fatalf("generation after a rejected registration = %d, want 2", got)
	}
	if !r.Unregister("a") {
		t.Fatal("unregister failed")
	}
	if got := r.Generation(); got != 3 {
		t.Fatalf("generation after a removal = %d, want 3", got)
	}
	if r.Unregister("missing") {
		t.Fatal("unregistering an unknown tool must report false")
	}
	if got := r.Generation(); got != 3 {
		t.Fatalf("generation after a no-op removal = %d, want 3", got)
	}
}
