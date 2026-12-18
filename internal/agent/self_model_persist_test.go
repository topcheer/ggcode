package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// save() used to rewrite self_model.json with os.WriteFile after every tool
// call: non-atomic (a crash mid-write truncates the card) and unconditional.
func TestSelfModelSaveAtomicAndSkippedWhenUnchanged(t *testing.T) {
	dir := t.TempDir()
	path := SelfModelPath(dir)

	m := &AgentSelfModel{Skills: map[string]*SkillStat{}}
	m.Record(path, "grep", true, "")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("first record must persist: %v", err)
	}
	var persisted AgentSelfModel
	if err := json.Unmarshal(data, &persisted); err != nil {
		t.Fatalf("persisted card is not valid JSON: %v", err)
	}
	if persisted.Skills["grep"] == nil || persisted.Skills["grep"].Success != 1 {
		t.Fatalf("persisted card lost the grep outcome: %s", data)
	}
	// atomic replace leaves no temp file behind
	entries, _ := os.ReadDir(filepath.Dir(path))
	for _, e := range entries {
		if e.Name() != "self_model.json" {
			t.Fatalf("unexpected leftover %q next to the card (non-atomic write?)", e.Name())
		}
	}

	// unchanged content -> no write (a sentinel dropped into the file survives)
	if err := os.WriteFile(path, []byte("sentinel"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.save(path)
	if got, _ := os.ReadFile(path); string(got) != "sentinel" {
		t.Fatalf("save() with unchanged content must skip the write, file now: %q", got)
	}

	// changed content -> written, and the sentinel is gone
	m.Record(path, "edit_file", true, "")
	if got, _ := os.ReadFile(path); string(got) == "sentinel" {
		t.Fatal("save() with changed content must rewrite the card")
	}
	if err := json.Unmarshal(mustRead(t, path), &persisted); err != nil {
		t.Fatalf("rewritten card is not valid JSON: %v", err)
	}
	if persisted.Skills["edit_file"] == nil || persisted.Skills["edit_file"].Success != 1 {
		t.Fatal("rewritten card lost the new outcome")
	}
}

// A card loaded from disk is in sync with the file: an immediate save is a
// no-op until something actually changes.
func TestSelfModelLoadThenSaveUnchangedIsNoop(t *testing.T) {
	dir := t.TempDir()
	path := SelfModelPath(dir)
	src := &AgentSelfModel{Skills: map[string]*SkillStat{}}
	src.Record(path, "grep", false, "bad pattern")
	src.AddLimit(path, "cannot render GUI")

	loaded := LoadSelfModel(path)
	if err := os.WriteFile(path, []byte("sentinel"), 0o600); err != nil {
		t.Fatal(err)
	}
	loaded.save(path)
	if got, _ := os.ReadFile(path); string(got) != "sentinel" {
		t.Fatal("save() right after a clean load must be a no-op")
	}
	loaded.Record(path, "grep", true, "")
	if got, _ := os.ReadFile(path); string(got) == "sentinel" {
		t.Fatal("save() after a real change must rewrite the card")
	}
	var persisted AgentSelfModel
	if err := json.Unmarshal(mustRead(t, path), &persisted); err != nil {
		t.Fatal(err)
	}
	if persisted.Skills["grep"].Success != 1 || persisted.Skills["grep"].Fail != 1 {
		t.Fatalf("merge-on-load counts lost: %+v", persisted.Skills["grep"])
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
