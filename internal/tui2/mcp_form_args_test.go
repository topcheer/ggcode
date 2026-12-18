package tui2

import (
	"reflect"
	"strings"
	"testing"
)

func TestSplitArgsQuotedMatchesFieldsWithoutQuotes(t *testing.T) {
	// Unquoted input must keep the previous strings.Fields behavior exactly.
	inputs := []string{
		"",
		"   ",
		"-y demo-server",
		"  --header   Authorization:Bearer\t",
		"a b",
	}
	for _, in := range inputs {
		got := splitArgsQuoted(in)
		want := strings.Fields(in)
		if len(got) != len(want) {
			t.Fatalf("splitArgsQuoted(%q) = %q, want %q", in, got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("splitArgsQuoted(%q)[%d] = %q, want %q", in, i, got[i], want[i])
			}
		}
	}
}

func TestSplitArgsQuotedKeepsQuotedRunsTogether(t *testing.T) {
	cases := []struct {
		in   string
		want []string
	}{
		{in: `--header "Authorization: Bearer x"`, want: []string{"--header", "Authorization: Bearer x"}},
		{in: `"two words" plain`, want: []string{"two words", "plain"}},
		{in: `plain "two words"`, want: []string{"plain", "two words"}},
		{in: `"a b" "c d"`, want: []string{"a b", "c d"}},
		{in: `--msg "hello world" --tag fast`, want: []string{"--msg", "hello world", "--tag", "fast"}},
		{in: `"unclosed quote`, want: []string{"unclosed quote"}},
	}
	for _, tc := range cases {
		got := splitArgsQuoted(tc.in)
		if !reflect.DeepEqual(got, tc.want) {
			t.Fatalf("splitArgsQuoted(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestJoinArgsQuotedRoundTrips(t *testing.T) {
	cases := [][]string{
		{"-y", "demo-server"},
		{"--header", "Authorization: Bearer x"},
		{"a b", "c", "d e"},
		{},
	}
	for _, args := range cases {
		joined := joinArgsQuoted(args)
		got := splitArgsQuoted(joined)
		if len(got) == 0 && len(args) == 0 {
			continue
		}
		if !reflect.DeepEqual(got, args) {
			t.Fatalf("round trip of %q: joined %q -> %q", args, joined, got)
		}
	}
	if got := joinArgsQuoted([]string{"-y", "demo-server"}); got != "-y demo-server" {
		t.Fatalf("unquoted join = %q, want %q", got, "-y demo-server")
	}
	if got := joinArgsQuoted([]string{"Authorization: Bearer x"}); got != `"Authorization: Bearer x"` {
		t.Fatalf("quoted join = %q, want %q", got, `"Authorization: Bearer x"`)
	}
}
