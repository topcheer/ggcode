package ocr

import "testing"

func TestGroupWordsByLine(t *testing.T) {
	words := []Line{
		{Text: "Next", X: 10, Y: 130, W: 30, H: 12},
		{Text: "World", X: 55, Y: 101, W: 40, H: 12},
		{Text: "Hello", X: 10, Y: 100, W: 40, H: 12},
		{Text: "   ", X: 0, Y: 0, W: 1, H: 1},
	}
	lines := GroupWordsByLine(words)
	if len(lines) != 2 || lines[0].Text != "Hello World" || lines[0].W != 85 || lines[1].Text != "Next" {
		t.Fatalf("grouping = %+v", lines)
	}
	if GroupWordsByLine(nil) != nil {
		t.Fatal("nil input must yield nil")
	}
}
