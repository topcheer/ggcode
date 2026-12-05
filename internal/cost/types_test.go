package cost

import "testing"

func TestFormatCost(t *testing.T) {
	tests := []struct {
		usd  float64
		want string
	}{
		{0, "$0.0000"},
		{0.005, "$0.0050"},
		{0.009999, "$0.0100"},
		{0.01, "$0.01"},
		{0.1, "$0.10"},
		{1.5, "$1.50"},
		{123.456, "$123.46"},
		{-0.005, "-$0.0050"},
		{-0.02, "-$0.02"},
		{-1234.567, "-$1234.57"},
	}
	for _, tt := range tests {
		if got := FormatCost(tt.usd); got != tt.want {
			t.Errorf("FormatCost(%v) = %q, want %q", tt.usd, got, tt.want)
		}
	}
}
