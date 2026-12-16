//go:build darwin

package tool

import (
	"context"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/screen"
	"github.com/topcheer/ggcode/internal/screen/mac"
)

var watchSeqRe = regexp.MustCompile(`seq: (\d+)`)

func parseWatchSeq(t *testing.T, content string) uint64 {
	t.Helper()
	m := watchSeqRe.FindStringSubmatch(content)
	if m == nil {
		t.Fatalf("content has no seq line: %q", content)
	}
	v, err := strconv.ParseUint(m[1], 10, 64)
	if err != nil {
		t.Fatalf("parse seq %q: %v", m[1], err)
	}
	return v
}

func TestScreenshotWatchFlow(t *testing.T) {
	if !mac.Permissions().ScreenCapture {
		t.Skip("Screen Recording permission not granted")
	}
	tool := ScreenshotTool{}
	ctx := context.Background()

	// 1. Watched capture: waits (times out on a static screen), reports seq.
	res, err := tool.Execute(ctx, json.RawMessage(`{"action":"capture","format":"jpeg","max_width":400,"wait_change_ms":250,"diff":true}`))
	if err != nil || res.IsError {
		t.Fatalf("watched capture: err=%v res=%+v", err, res)
	}
	if !strings.Contains(res.Content, "change: none within") && !strings.Contains(res.Content, "change: detected") {
		t.Errorf("watched capture lacks a wait outcome: %q", res.Content)
	}
	if len(res.Images) != 1 || res.Images[0].Width == 0 {
		t.Fatalf("watched capture images: %+v", res.Images)
	}
	seq1 := parseWatchSeq(t, res.Content)

	// 2. A follow-up since_seq waits relative to that frame and reports a new seq.
	res, err = tool.Execute(ctx, json.RawMessage(`{"action":"capture","format":"jpeg","max_width":400,"since_seq":`+strconv.FormatUint(seq1, 10)+`,"wait_change_ms":150}`))
	if err != nil || res.IsError {
		t.Fatalf("since_seq capture: err=%v res=%+v", err, res)
	}
	seq2 := parseWatchSeq(t, res.Content)
	if seq2 <= seq1 {
		t.Errorf("seq did not advance: got %d after %d", seq2, seq1)
	}
	if !strings.Contains(res.Content, "since seq "+strconv.FormatUint(seq1, 10)+":") {
		t.Errorf("since_seq summary missing: %q", res.Content)
	}

	// 3. Plain diff capture compares against the previous watched frame.
	res, err = tool.Execute(ctx, json.RawMessage(`{"action":"capture","format":"jpeg","max_width":400,"diff":true}`))
	if err != nil || res.IsError {
		t.Fatalf("diff capture: err=%v res=%+v", err, res)
	}
	if !strings.Contains(res.Content, "since seq "+strconv.FormatUint(seq2, 10)+": changed=") {
		t.Errorf("diff summary missing: %q", res.Content)
	}

	// 4. An unknown since_seq is rejected with the latest seq in the message.
	res, err = tool.Execute(ctx, json.RawMessage(`{"action":"capture","since_seq":999999}`))
	if err != nil {
		t.Fatalf("unknown since_seq: unexpected err %v", err)
	}
	if !res.IsError || !strings.Contains(res.Content, "not in the frame history") {
		t.Errorf("unknown since_seq: got %+v want an IsError mentioning the history", res)
	}

	// 5. A plain capture (no watch params) is unchanged: no seq line.
	res, err = tool.Execute(ctx, json.RawMessage(`{"action":"capture","format":"jpeg","max_width":400}`))
	if err != nil || res.IsError {
		t.Fatalf("plain capture: err=%v res=%+v", err, res)
	}
	if strings.Contains(res.Content, "seq:") {
		t.Errorf("plain capture has a seq line: %q", res.Content)
	}
}

func TestScreenWatchProbeNative(t *testing.T) {
	if !mac.Permissions().ScreenCapture {
		t.Skip("Screen Recording permission not granted")
	}
	thumb, w, h, ok := screenWatchProbe(context.Background())
	if !ok {
		t.Fatal("screenWatchProbe: got ok=false want the native probe")
	}
	if len(thumb) != screen.ThumbW*screen.ThumbH {
		t.Errorf("thumb length: got %d want %d", len(thumb), screen.ThumbW*screen.ThumbH)
	}
	if w <= 0 || h <= 0 {
		t.Errorf("display logical size: got %dx%d want > 0", w, h)
	}
}
