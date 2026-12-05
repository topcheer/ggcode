package agent

import (
	"testing"
)

func TestIssue3499_CommandIsBuildLikeSegmentPrefix(t *testing.T) {
	tests := []struct {
		cmd  string
		want bool
	}{
		{"go build ./...", true},
		{"go test ./...", true},
		{"npm run build", true},
		{"cat logs/build.log", false},
		{"grep tsc", false},
		{"echo 'build failed'", false},
		{"go build", true},
		{"gobuild ./...", false},
		{"makefile", false},
		{"ls && make", true},
		{"cat a.log; go test ./...", true},
		{"", false},
	}
	for _, tt := range tests {
		got := commandIsBuildLike(map[string]interface{}{"command": tt.cmd})
		if got != tt.want {
			t.Errorf("commandIsBuildLike(%q) = %v, want %v", tt.cmd, got, tt.want)
		}
	}
}
