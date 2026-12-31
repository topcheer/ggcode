// rejected regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package stream

import (
	"strings"
	"testing"
)

// ---- from zz_issue2274_test.go ----

func TestIssue2274RtmpsPassesValidate(t *testing.T) {
	c := &StreamConfig{Targets: []StreamTarget{{
		Name:    "yt",
		Enabled: true,
		URL:     "rtmps://a.rtmp.youtube.com/live2",
		Key:     "k-1234",
	}}}
	c.ApplyDefaults()
	if err := c.Validate(); err != nil {
		t.Errorf("rtmps target must validate: %v", err)
	}
}

func TestIssue2274AllPresetsValidate(t *testing.T) {
	for _, p := range Presets {
		c := &StreamConfig{Targets: []StreamTarget{{
			Name:    p.Name,
			Enabled: true,
			URL:     p.URL,
			Key:     "test-key",
		}}}
		c.ApplyDefaults()
		if err := c.Validate(); err != nil {
			t.Errorf("preset %s (%s) must validate, got: %v", p.Name, p.URL, err)
		}
	}
}

func TestIssue2274BadSchemeStillRejected(t *testing.T) {
	c := &StreamConfig{Targets: []StreamTarget{{Name: "bad", Enabled: true, URL: "http://example.com/live", Key: "k"}}}
	c.ApplyDefaults()
	if err := c.Validate(); err == nil {
		t.Error("non-stream scheme must still be rejected")
	}
}

// ---- from zz_issue2305_test.go ----

func validTarget() []StreamTarget {
	return []StreamTarget{{Name: "t", URL: "rtmp://a.example.com/live", Key: "k"}}
}

func TestIssue2305SrtRejectedAtConfigTime(t *testing.T) {
	c := &StreamConfig{Width: 1920, Height: 1080, Quality: 26, Targets: []StreamTarget{
		{Name: "s", URL: "srt://host:9000", Key: "k"},
	}}
	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), "srt:// targets are not supported") {
		t.Fatalf("srt target must be rejected with the honest message, got %v", err)
	}
}

func TestIssue2305RtmpRtmpsStillValid(t *testing.T) {
	for _, scheme := range []string{"rtmp://", "rtmps://"} {
		c := &StreamConfig{Width: 1920, Height: 1080, Quality: 26, Targets: []StreamTarget{
			{Name: "t", Enabled: true, URL: scheme + "a.example.com/live", Key: "k"},
		}}
		if err := c.Validate(); err != nil {
			t.Fatalf("%s target must stay valid, got %v", scheme, err)
		}
	}
}

func TestIssue2305OddDimensionsRejected(t *testing.T) {
	c := &StreamConfig{Width: 1281, Height: 720, Targets: validTarget()}
	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), "must be even") {
		t.Fatalf("odd width must be rejected, got %v", err)
	}
	c = &StreamConfig{Width: 1280, Height: 721, Targets: validTarget()}
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "must be even") {
		t.Fatalf("odd height must be rejected, got %v", err)
	}
}

func TestIssue2305FullURLTrimsWhitespace(t *testing.T) {
	tgt := StreamTarget{URL: " rtmp://a.example.com/live/ ", Key: "k"}
	if got := tgt.FullURL(); got != "rtmp://a.example.com/live/k" {
		t.Fatalf("FullURL must trim whitespace before appending the key, got %q", got)
	}
}
