package main

import (
	"testing"
	"time"
)

func TestParseA2ATimeoutNonPositive(t *testing.T) {
	cases := []struct {
		in   string
		want time.Duration
	}{
		{"", 5 * time.Minute},
		{"-5m", 5 * time.Minute},
		{"-1s", 5 * time.Minute},
		{"0s", 5 * time.Minute},
		{"not-a-duration", 5 * time.Minute},
		{"10m", 10 * time.Minute},
		{"30s", 30 * time.Second},
	}
	for _, tc := range cases {
		if got := parseA2ATimeout(tc.in); got != tc.want {
			t.Errorf("parseA2ATimeout(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}
