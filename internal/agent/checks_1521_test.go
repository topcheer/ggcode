package agent

import "testing"

func Test1521LongRedirectionDetected(t *testing.T) {
	long := "Actually, I meant the opposite - " + makeStr('x', 150)
	mid := makeStr('y', 120) + " the wrong approach might actually be right if we consider edge cases"
	if c := detectNegativeFeedback(mid); c != "" {
		t.Fatalf("mid-sentence actually in a long reflective message must NOT classify, got %q", c)
	}
	if c := detectNegativeFeedback(long); c != "redirection" {
		t.Fatalf("long redirection must fire regardless of length, got %q", c)
	}
}

func makeStr(b byte, n int) string {
	s := make([]byte, n)
	for i := range s {
		s[i] = b
	}
	return string(s)
}
