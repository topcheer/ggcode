package tool

import (
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/provider"
)

func notesDef(name, desc, notes string) provider.ToolDefinition {
	d := provider.ToolDefinition{Name: name, Description: desc, Parameters: []byte(`{}`)}
	if notes != "" {
		d.Description += ServerNotesMarker + notes
	}
	return d
}

func TestDedupeServerNotesKeepsOneCarrierPerServer(t *testing.T) {
	defs := []provider.ToolDefinition{
		notesDef("read_file", "Read a file", ""),
		notesDef("mcp__cf__docs", "Search Cloudflare docs", "Use search before docs."),
		notesDef("mcp__cf__execute", "Run JS against the API", "Use search before docs."),
		notesDef("mcp__cf__search", "Search the API spec", "Use search before docs."),
		notesDef("mcp__pen__execute", "Run JS on the canvas", "Read the skill first."),
		notesDef("mcp__pen__get_style", "Get styles", "Read the skill first."),
	}
	got := DedupeServerNotes(defs)
	if len(got) != len(defs) {
		t.Fatalf("definition count changed: %d -> %d", len(defs), len(got))
	}
	if strings.Count(strings.Join(descriptions(got), "\n"), "Use search before docs.") != 1 {
		t.Fatalf("cf notes must appear exactly once: %q", descriptions(got))
	}
	if !strings.HasSuffix(got[1].Description, ServerNotesMarker+"Use search before docs.") {
		t.Fatalf("first cf tool must keep the notes: %q", got[1].Description)
	}
	if got[2].Description != "Run JS against the API" || got[3].Description != "Search the API spec" {
		t.Fatalf("later cf tools must lose the notes: %q / %q", got[2].Description, got[3].Description)
	}
	if !strings.HasSuffix(got[4].Description, ServerNotesMarker+"Read the skill first.") {
		t.Fatalf("each server keeps its own carrier: %q", got[4].Description)
	}
	if got[5].Description != "Get styles" {
		t.Fatalf("second pen tool must lose the notes: %q", got[5].Description)
	}
	if got[0].Description != "Read a file" {
		t.Fatalf("built-in tool must be untouched: %q", got[0].Description)
	}
}

func TestDedupeServerNotesPreservesReadOnlySuffix(t *testing.T) {
	defs := []provider.ToolDefinition{
		notesDef("mcp__cf__docs", "Search docs (read-only)", "notes"),
		notesDef("mcp__cf__search", "Search spec (read-only)", "notes"),
	}
	got := DedupeServerNotes(defs)
	if got[1].Description != "Search spec (read-only)" {
		t.Fatalf("suffix before the notes must survive stripping: %q", got[1].Description)
	}
}

func TestDedupeServerNotesWorksWithActivatedSubsets(t *testing.T) {
	// A single activated tool keeps its notes even though it is not the
	// server's first tool in the full list.
	defs := []provider.ToolDefinition{
		notesDef("run_command", "Run a command", ""),
		notesDef("mcp__pen__get_style", "Get styles", "Read the skill first."),
	}
	got := DedupeServerNotes(defs)
	if !strings.HasSuffix(got[1].Description, ServerNotesMarker+"Read the skill first.") {
		t.Fatalf("a lone activated tool must keep its notes: %q", got[1].Description)
	}
}

func TestDedupeServerNotesDoesNotMutateInput(t *testing.T) {
	orig := notesDef("mcp__cf__docs", "Search docs", "notes")
	defs := []provider.ToolDefinition{orig, notesDef("mcp__cf__search", "Search spec", "notes")}
	_ = DedupeServerNotes(defs)
	if defs[1].Description != "Search spec"+ServerNotesMarker+"notes" {
		t.Fatalf("input slice was mutated: %q", defs[1].Description)
	}
}

func TestDedupeServerNotesPassthrough(t *testing.T) {
	defs := []provider.ToolDefinition{
		notesDef("read_file", "Read a file", ""),
		notesDef("mcp__pen__get_style", "No notes here", ""),
		notesDef("mcp__cf__docs", "own text mentions Server usage notes: inline", ""),
	}
	got := DedupeServerNotes(defs)
	for i := range defs {
		if got[i].Description != defs[i].Description {
			t.Fatalf("def %d changed: %q -> %q", i, defs[i].Description, got[i].Description)
		}
	}
}

func TestDedupeServerNotesMismatchedNotesKeepACarrierEach(t *testing.T) {
	// Defensive: two tools of one server with different notes blocks must not
	// leave either block without a carrier.
	defs := []provider.ToolDefinition{
		notesDef("mcp__cf__docs", "Search docs", "notes A"),
		notesDef("mcp__cf__search", "Search spec", "notes B"),
		notesDef("mcp__cf__execute", "Run JS", "notes A"),
	}
	got := DedupeServerNotes(defs)
	if !strings.Contains(got[1].Description, "notes B") {
		t.Fatalf("a distinct notes block needs its own carrier: %q", descriptions(got))
	}
	if got[2].Description != "Run JS" {
		t.Fatalf("a repeat of an already-carried block is still stripped: %q", got[2].Description)
	}
}

func descriptions(defs []provider.ToolDefinition) []string {
	out := make([]string, len(defs))
	for i := range defs {
		out[i] = defs[i].Description
	}
	return out
}
