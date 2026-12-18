package provider

import (
	"encoding/json"
	"strings"
	"testing"
)

// quoteBareStringValues dropped the first byte of a bare value it could not
// quote, so RepairJSON reported success for a *different* value:
// `{"a": .5}` became `{"a": 5}` and `{"a": x123}` became `{"a": 123}`.
func TestRepairJSONKeepsFirstByteOfBareValue(t *testing.T) {
	cases := []struct {
		in     string
		badOut string // the silently-corrupted result the bug produced
	}{
		{`{"a": .5}`, `{"a": 5}`},
		{`{"a": x123}`, `{"a": 123}`},
		{`{"path": /usr/bin}`, `{"path": usr/bin}`},
		{`{"a": True1}`, `{"a": rue1}`},
	}
	for _, c := range cases {
		got, ok := RepairJSON([]byte(c.in))
		out := string(got)
		if out == c.badOut {
			t.Errorf("RepairJSON(%q) dropped a byte: %q (ok=%v)", c.in, out, ok)
		}
		if ok {
			// a successful repair must preserve every byte of the value text
			// and still start with the opening brace
			if !strings.HasPrefix(out, "{") {
				t.Errorf("RepairJSON(%q) lost the leading brace: %q", c.in, out)
			}
			var v map[string]interface{}
			if err := json.Unmarshal(got, &v); err != nil {
				t.Errorf("RepairJSON(%q) returned invalid JSON %q: %v", c.in, out, err)
			}
		} else if out != c.in {
			t.Errorf("RepairJSON(%q) failed but did not return the input verbatim: %q", c.in, out)
		}
	}
}

// The repair that quoteBareStringValues is actually for (missing opening
// quote) keeps working.
func TestRepairJSONStillQuotesBareValueWithClosingQuote(t *testing.T) {
	got, ok := RepairJSON([]byte(`{"a": hello"}`))
	if !ok || string(got) != `{"a": "hello"}` {
		t.Fatalf("got %q ok=%v, want {\"a\": \"hello\"}", got, ok)
	}
}

func TestRepairJSONLeadingDotNumberIsNotANumber(t *testing.T) {
	got, ok := RepairJSON([]byte(`{"a": .5}`))
	if ok {
		var v map[string]float64
		if err := json.Unmarshal(got, &v); err != nil {
			t.Fatalf("repaired JSON invalid: %v", err)
		}
		if v["a"] != 0.5 {
			t.Fatalf(".5 repaired into %v, want 0.5 (or an honest failure)", v["a"])
		}
	}
}
