package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/uilang"
)

// The plain HOME warning keeps the removed prompt's contract: title and
// message from the catalog, EOF continues, only y/yes continues otherwise.
func TestConfirmHomeDirPlainMatchesLegacyContract(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"y\n", true}, {"YES \n", true}, {"n\n", false}, {"\n", false}, {"", true}, {"maybe\n", false},
	}
	for _, tc := range cases {
		var out bytes.Buffer
		prevIn, prevOut := plainOnboardStdin, plainOnboardStdout
		plainOnboardStdin, plainOnboardStdout = strings.NewReader(tc.in), &out
		got := confirmHomeDirPlain(uilang.LangEnglish)
		plainOnboardStdin, plainOnboardStdout = prevIn, prevOut
		if got != tc.want {
			t.Fatalf("confirmHomeDirPlain(%q) = %v, want %v", tc.in, got, tc.want)
		}
		if !strings.Contains(out.String(), plainCatalogs[uilang.LangEnglish]["home.warn.title"]) ||
			!strings.Contains(out.String(), plainCatalogs[uilang.LangEnglish]["home.warn.message"]) ||
			!strings.Contains(out.String(), "Continue in HOME directory? [y/N]: ") {
			t.Fatalf("transcript must carry the title, the message and the prompt, got %q", out.String())
		}
	}
	for _, lang := range []uilang.Language{uilang.LangEnglish, uilang.LangZhCN} {
		var out bytes.Buffer
		prevIn, prevOut := plainOnboardStdin, plainOnboardStdout
		plainOnboardStdin, plainOnboardStdout = strings.NewReader("n\n"), &out
		confirmHomeDirPlain(lang)
		plainOnboardStdin, plainOnboardStdout = prevIn, prevOut
		if !strings.Contains(out.String(), plainCatalogs[lang]["home.warn.title"]) || strings.TrimSpace(plainCatalogs[lang]["home.warn.title"]) == "" {
			t.Fatalf("%v: the HOME warning title must come from the plain catalog", lang)
		}
	}
}
