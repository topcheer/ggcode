package im

import (
	"math/rand"
	"strings"
	"testing"
	"unicode/utf8"

	tgmd "github.com/eekstunt/telegramify-markdown-go"
)

// MarkdownV2: a '\' must itself be escaped, in plain text and inside pre/code
// entities (where only '\' and '`' need escaping); otherwise Telegram rejects
// the whole message with 400 "can't parse entities".
func TestEscapeMarkdownV2_EscapesBackslash(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"plain windows path", `path C:\Users\dev ends`, `path C:\\Users\\dev ends`},
		{"inline code regex", "run `grep \\d+ file` now", "run `grep \\\\d+ file` now"},
		{"code block regex", "```go\nre := regexp.MustCompile(`\\d+`)\n```", "```go\nre := regexp.MustCompile(\\`\\\\d+\\`)\n```"},
		{"code block backtick", "```\na ` b\n```", "```\na \\` b\n```"},
		{"code block keeps dots literal", "```\nx.y!\n```", "```\nx.y!\n```"},
		{"bold", `**a\b**`, `**a\\b**`},
		{"link text", `[a\b](u)`, `[a\\b](u)`},
		{"literal backslash before special", `a\*b`, `a\\\*b`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := EscapeMarkdownV2(tc.in); got != tc.want {
				t.Fatalf("EscapeMarkdownV2(%q)\n got  %q\n want %q", tc.in, got, tc.want)
			}
		})
	}
}

// Each literal backslash becomes exactly one escaped pair - never a doubled
// escape ("\\\\" from a single "\").
func TestEscapeMarkdownV2_BackslashNotDoubleEscaped(t *testing.T) {
	got := EscapeMarkdownV2(`one\two\\three\\\four`)
	want := `one\\two\\\\three\\\\\\four`
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if n := strings.Count(got, "\\"); n != 12 {
		t.Fatalf("expected 12 backslashes (6 literal x2), got %d in %q", n, got)
	}
}

// The review repro shape: escaping first and hard-cutting at 4096 runes left a
// chunk ending in a dangling "\" or inside an HTML character reference, which
// Telegram rejects with 400 - the whole message was lost.
func TestTGFormatMessages_SplitNeverCutsEscapePair(t *testing.T) {
	a := newTGTestAdapter("", "MarkdownV2")
	escaped := EscapeMarkdownV2(strings.Repeat("a", 4095) + "* tail")
	msgs, err := a.formatMessages(strings.Repeat("a", 4095) + "* tail")
	if err != nil {
		t.Fatal(err)
	}
	assertTGChunksValid(t, "escape pair", msgs, escaped)
	if len(msgs) != 2 {
		t.Fatalf("expected 2 chunks, got %d: %v", len(msgs), msgs)
	}
	if got := msgs[0].Text; got != strings.Repeat("a", 4095) {
		t.Fatalf("chunk 1 = %q, want the 4095 plain runes only", got)
	}
	if got := msgs[1].Text; got != `\* tail` {
		t.Fatalf("chunk 2 = %q, want the intact escape pair", got)
	}
}

func TestTGFormatMessages_SplitNeverCutsHTMLEntity(t *testing.T) {
	a := newTGTestAdapter("", "HTML")
	raw := strings.Repeat("a", 4095) + "<b>&x</b> tail"
	escaped := tgEscapeHTML(raw)
	msgs, err := a.formatMessages(raw)
	if err != nil {
		t.Fatal(err)
	}
	assertTGChunksValid(t, "html entity", msgs, escaped)
	if len(msgs) != 2 {
		t.Fatalf("expected 2 chunks, got %d: %v", len(msgs), msgs)
	}
	if got := msgs[0].Text; got != strings.Repeat("a", 4095) {
		t.Fatalf("chunk 1 = %q, want the 4095 plain runes only", got)
	}
	if got := msgs[1].Text; !strings.HasPrefix(got, "&lt;b&gt;&amp;x&lt;/b&gt; tail") {
		t.Fatalf("chunk 2 = %q, want it to start with the whole escaped tags", got)
	}
}

// A code block or bold span longer than one chunk is closed at the end of each
// chunk and reopened in the next, so every chunk is a self-contained MarkdownV2
// message instead of an unterminated entity (400 "can't find end of entity").
func TestTGFormatMessages_SplitKeepsEntitiesBalanced(t *testing.T) {
	a := newTGTestAdapter("", "MarkdownV2")

	raw := "Intro.\n```\n" + strings.Repeat("x", 10000) + "\n```\nOutro."
	msgs, err := a.formatMessages(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) < 3 {
		t.Fatalf("expected >=3 chunks for a 10000-rune code block, got %d", len(msgs))
	}
	for i, m := range msgs {
		if n := utf8.RuneCountInString(m.Text); n > tgMaxTextLen {
			t.Fatalf("chunk %d has %d runes, exceeds %d", i, n, tgMaxTextLen)
		}
		if strings.Count(m.Text, "```")%2 != 0 {
			t.Fatalf("chunk %d has an unbalanced code fence: %q", i, m.Text)
		}
		if closing, link := tgScanMDV2(m.Text); closing != "" || link >= 0 {
			t.Fatalf("chunk %d leaves entities open (closing=%q link=%d)", i, closing, link)
		}
	}
	if !strings.HasSuffix(msgs[0].Text, "```") {
		t.Fatalf("first chunk must close the reopened code block: %q", tailOf(msgs[0].Text))
	}
	for _, m := range msgs[1 : len(msgs)-1] {
		if !strings.HasPrefix(m.Text, "```") || !strings.HasSuffix(m.Text, "```") {
			t.Fatalf("middle chunk must reopen and close the code block: %q ... %q", headOf(m.Text), tailOf(m.Text))
		}
	}
	if !strings.HasPrefix(msgs[len(msgs)-1].Text, "```") || !strings.HasSuffix(msgs[len(msgs)-1].Text, "\n```\nOutro\\.") {
		t.Fatalf("last chunk must reopen the code block and end with the original fence: %q ... %q",
			headOf(msgs[len(msgs)-1].Text), tailOf(msgs[len(msgs)-1].Text))
	}

	bold := "**" + strings.Repeat("b", 5000) + "**"
	msgs, err = a.formatMessages(bold)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 {
		t.Fatalf("expected 2 chunks for 5000 bold runes, got %d", len(msgs))
	}
	for i, m := range msgs {
		if !strings.HasPrefix(m.Text, "**") || !strings.HasSuffix(m.Text, "**") {
			t.Fatalf("chunk %d must start and end inside a balanced bold entity: %q ... %q", i, headOf(m.Text), tailOf(m.Text))
		}
		if n := utf8.RuneCountInString(m.Text); n > tgMaxTextLen {
			t.Fatalf("chunk %d has %d runes, exceeds %d", i, n, tgMaxTextLen)
		}
	}
}

// A link is never cut in half: the whole [text](url) moves to the next chunk.
func TestTGFormatMessages_SplitKeepsLinkWhole(t *testing.T) {
	a := newTGTestAdapter("", "MarkdownV2")
	raw := strings.Repeat("a", 4070) + "[title](https://example.com/x) tail"
	msgs, err := a.formatMessages(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 {
		t.Fatalf("expected 2 chunks, got %d: %v", len(msgs), msgs)
	}
	if strings.Contains(msgs[0].Text, "[") || strings.Contains(msgs[0].Text, "](") {
		t.Fatalf("first chunk must not contain a partial link: %q", tailOf(msgs[0].Text))
	}
	if !strings.HasPrefix(msgs[1].Text, "[title](https://example.com/x) tail") {
		t.Fatalf("second chunk must start with the whole link: %q", headOf(msgs[1].Text))
	}
}

// Long CJK/emoji text: chunks are split on rune boundaries (valid UTF-8, never
// inside a multi-byte sequence) and nothing is dropped or duplicated.
func TestTGFormatMessages_SplitUnicodeRunesSafe(t *testing.T) {
	for _, mode := range []string{"MarkdownV2", "HTML"} {
		a := newTGTestAdapter("", mode)
		raw := strings.Repeat("中文😀é _x_ <y> &z", 600)
		escaped := raw
		if mode == "MarkdownV2" {
			escaped = EscapeMarkdownV2(raw)
		} else {
			escaped = tgEscapeHTML(raw)
		}
		msgs, err := a.formatMessages(raw)
		if err != nil {
			t.Fatal(err)
		}
		if len(msgs) < 2 {
			t.Fatalf("%s: expected multiple chunks, got %d", mode, len(msgs))
		}
		assertTGChunksValid(t, mode, msgs, escaped)
	}
}

// Property check over random special-character soup: every chunk is at most
// 4096 runes, valid UTF-8, never ends in a dangling escape, and leaves no
// MarkdownV2 entity open.
func TestTGFormatMessages_SplitSpecialSoupProperty(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	alphabet := []rune("ab 中😀\\_*[]()~`>#+-=|{}.!&;\n <>/")
	for iter := 0; iter < 300; iter++ {
		n := 4090 + rng.Intn(200)
		runes := make([]rune, n)
		for i := range runes {
			runes[i] = alphabet[rng.Intn(len(alphabet))]
		}
		raw := string(runes)
		for _, mode := range []string{"MarkdownV2", "HTML"} {
			escaped := EscapeMarkdownV2(raw)
			if mode == "MarkdownV2" {
				// A source with an unterminated fence is rejected by Telegram
				// no matter how it is split; the splitter can only preserve
				// balance, not create it.
				if closing, link := tgScanMDV2(escaped); closing != "" || link >= 0 {
					continue
				}
			} else {
				escaped = tgEscapeHTML(raw)
			}
			chunks := splitTGFormatted(escaped, tgMaxTextLen, mode == "HTML")
			if len(chunks) == 0 {
				t.Fatalf("iter %d %s: no chunks", iter, mode)
			}
			for i, c := range chunks {
				if !utf8.ValidString(c) {
					t.Fatalf("iter %d %s chunk %d invalid UTF-8", iter, mode, i)
				}
				if rc := utf8.RuneCountInString(c); rc > tgMaxTextLen {
					t.Fatalf("iter %d %s chunk %d has %d runes (limit %d)", iter, mode, i, rc, tgMaxTextLen)
				}
				if mode == "MarkdownV2" {
					if closing, link := tgScanMDV2(c); closing != "" || link >= 0 {
						t.Fatalf("iter %d chunk %d leaves entities open (closing=%q link=%d): %q", iter, i, closing, link, c)
					}
				}
			}
			if mode == "HTML" && strings.Join(chunks, "") != strings.TrimSpace(escaped) {
				t.Fatalf("iter %d HTML: content changed", iter)
			}
		}
	}
}

func assertTGChunksValid(t *testing.T, label string, msgs []tgmd.Message, escaped string) {
	t.Helper()
	var joined strings.Builder
	for i, m := range msgs {
		text := m.Text
		if n := utf8.RuneCountInString(text); n > tgMaxTextLen {
			t.Fatalf("%s: chunk %d has %d runes, exceeds Telegram limit %d", label, i, n, tgMaxTextLen)
		}
		if !utf8.ValidString(text) {
			t.Fatalf("%s: chunk %d is not valid UTF-8", label, i)
		}
		joined.WriteString(text)
	}
	if joined.String() != escaped {
		t.Fatalf("%s: chunks do not reassemble into the escaped text\n got  %q\n want %q", label, joined.String(), escaped)
	}
}

func headOf(s string) string {
	if utf8.RuneCountInString(s) <= 40 {
		return s
	}
	return string([]rune(s)[:40]) + "..."
}

func tailOf(s string) string {
	r := []rune(s)
	if len(r) <= 40 {
		return s
	}
	return "..." + string(r[len(r)-40:])
}
