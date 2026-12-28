package main

import (
	"strings"
	"testing"
)

// The share panel prints the connect URL as a ws:// URL wrapped over several
// framed rows; the parser must strip the frame and reassemble the rows.
func TestRoomE2EExtractURLReassemblesWrappedShareURL(t *testing.T) {
	const head = "ws://127.0.0.1:18080/ws?auth_ticket=eyJyb29tX2lkIjoiODRiYmM2NDk5ZDBjZjJjODNlODI3MjAwNDQ1NjZjOWQiLCJyb2xlIjoiY2xpZW50Iiwia2luZCI6ImNvbm5lY3QiLCJleHAiOjE3OTg0MjI2"
	const mid = "OTksInYiOjN9.O1ZvntRR_Jkx74Xh_udEWOIlXqVlxHSvWqCbcnw1bk8&kx_pub=b03a3fa740479d3308214bdc63c7538bf7ff342a1f10feed76ef435ef2a08909&proto=3&role=client&room_id=84bbc6499d0c"
	const tail = "f2c83e82720044566c9d"
	want := head + mid + tail

	// A framed panel: the URL starts in a row after the left border and runs
	// on over the next rows; the right border follows every row.
	rows := []string{
		"│                                                                                      │",
		"│" + head + " │",
		"│" + mid + " │",
		"│" + tail + " │",
		"│c copy URL · esc close   Copy URL                                                     │",
	}
	screen := strings.Join(rows, "\n")
	if got := roomE2EExtractURL(screen); got != want {
		t.Fatalf("ExtractURL = %q\nwant %q", got, want)
	}
	// A URL that is still being rendered (the room id is not complete yet)
	// is not reported as done.
	if got := roomE2EExtractURL(strings.Join(rows[:3], "\n")); roomE2EDoneURL.MatchString(got) {
		t.Fatalf("partial URL reported as complete: %q", got)
	}
	if !roomE2EDoneURL.MatchString(want) {
		t.Fatalf("the complete URL must satisfy the done rule: %q", want)
	}
}

// The renderer keeps what the terminal would show: cursor moves, wrapped
// wide runes as one cell and two-byte escapes that print nothing.
func TestRoomE2ERenderFollowsCursorAndSkipsCharsetSwitches(t *testing.T) {
	raw := "\x1b(B\x1b[2;3Hab\x1b[3;1H\x1b(B\x1b[10;20Hcd"
	got := roomE2ERender([]byte(raw), 40, 12)
	if got[1] != "  ab" {
		t.Fatalf("row 2 = %q, want %q", got[1], "  ab")
	}
	if got[9] != strings.Repeat(" ", 19)+"cd" {
		t.Fatalf("row 10 = %q", got[9])
	}
	for i, r := range got {
		if strings.Contains(r, "(B") {
			t.Fatalf("row %d kept a charset switch: %q", i+1, r)
		}
	}
}
