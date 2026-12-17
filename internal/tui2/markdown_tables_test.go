package tui2

import (
	"strings"
	"testing"

	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/widgets"
)

func TestSplitMarkdownTables(t *testing.T) {
	src := "Before\n\n| Name | Count | Note |\n|:-----|------:|:----:|\n| **alpha** | 12 | [link](https://x) |\n| beta | 345 | `code` |\n\nAfter"
	segs := splitMarkdownTables(src)
	var tables []*mdTable
	for _, seg := range segs {
		if seg.table != nil {
			tables = append(tables, seg.table)
		}
	}
	if len(tables) != 1 {
		t.Fatalf("tables = %d, want 1", len(tables))
	}
	tbl := tables[0]
	if len(tbl.headers) != 3 || tbl.headers[0] != "Name" || tbl.headers[1] != "Count" || tbl.headers[2] != "Note" {
		t.Fatalf("headers = %#v", tbl.headers)
	}
	if len(tbl.rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(tbl.rows))
	}
	if tbl.rows[0][0] != "alpha" || tbl.rows[0][2] != "link" || tbl.rows[1][2] != "code" {
		t.Fatalf("rows = %#v", tbl.rows)
	}
	if len(tbl.align) != 3 || tbl.align[0] != widgets.AlignLeft || tbl.align[1] != widgets.AlignRight || tbl.align[2] != widgets.AlignCenter {
		t.Fatalf("align = %#v", tbl.align)
	}
}

func TestMarkdownTableInsideFenceIgnored(t *testing.T) {
	src := "```\n| A | B |\n|---|---|\n| 1 | 2 |\n```\n"
	segs := splitMarkdownTables(src)
	for _, seg := range segs {
		if seg.table != nil {
			t.Fatalf("table inside code fence was converted: %#v", seg.table)
		}
	}
	if !strings.Contains(segs[0].text, "| A | B |") {
		t.Fatalf("fenced content changed: %q", segs[0].text)
	}
}

func TestMarkdownTableRendersInTranscript(t *testing.T) {
	sim := newSim(t, 100, 30)
	app := opentui.New(opentui.Options{Screen: sim, Mouse: true})
	text := "Here is the result:\n\n| Name | Count |\n|:-----|------:|\n| alpha | 12 |\n| beta | 345 |\n\nAll done."
	sh := New(Options{
		App: app, SessionName: "table",
		Backend:  &fakeBackend{},
		Messages: []Message{{Role: "assistant", Text: text}},
	})
	startRun(t, app)
	screen := waitText(t, app, sim, "alpha")
	for _, want := range []string{"Name", "Count", "beta", "345", "All done."} {
		if !strings.Contains(screen, want) {
			t.Fatalf("screen missing %q:\n%s", want, screen)
		}
	}
	if strings.Contains(screen, "|:-----") || strings.Contains(screen, "|------:") {
		t.Fatalf("raw table separator leaked to screen:\n%s", screen)
	}
	h := sh.markdownHeightWithTables(text, 60)
	if h < 5 {
		t.Fatalf("table height = %d, want >= 5", h)
	}
	if got := sh.markdownHeightWithTables("plain text", 60); got < 1 {
		t.Fatalf("plain markdown height = %d", got)
	}
}
