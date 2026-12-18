package main

import "testing"

func TestOpenTUI2BrowserRejectsNonHTTPURLs(t *testing.T) {
	for _, target := range []string{"", "file:///etc/passwd", "javascript:alert(1)", "not a url"} {
		if err := openTUI2Browser(target); err == nil {
			t.Errorf("openTUI2Browser(%q) unexpectedly succeeded", target)
		}
	}
}

func TestTUI2ETLocalAddrAndTokenSuffix(t *testing.T) {
	cases := []struct {
		url  string
		addr string
		suf  string
	}{
		{url: "http://127.0.0.1:8765#token=abc", addr: "127.0.0.1:8765", suf: "#token=abc"},
		{url: "http://localhost:8765/", addr: "localhost:8765", suf: ""},
		{url: "", addr: "", suf: ""},
	}
	for _, tc := range cases {
		if got := tui2ETLocalAddr(tc.url); got != tc.addr {
			t.Errorf("tui2ETLocalAddr(%q) = %q, want %q", tc.url, got, tc.addr)
		}
		if got := tui2ETTokenSuffix(tc.url); got != tc.suf {
			t.Errorf("tui2ETTokenSuffix(%q) = %q, want %q", tc.url, got, tc.suf)
		}
	}
}
