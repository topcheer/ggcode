package memreclaim

import (
	"testing"
)

// #5710 sampler widening pins: topSites attribution must aggregate by
// (innermost fn, immediate caller) with +0x PC offsets stripped, so one
// function sampled at several PCs merges into one row and the caller
// context distinguishes workload paths. The pre-widening key was the raw
// "pkg.Func+0x3cf" symbol - the same addPostings showed up as two split
// rows and there was no way to tell who allocated.

const issue5710Profile = `heap profile: 6: 900 [10: 1600] @ heap/524288
# runtime.MemStats
# Alloc = 900
# HeapInuse = 900
2: 500 [2: 500] @ 0x1 0x2
#	0x1  github.com/topcheer/ggcode/internal/sessionidx.addPostings+0x3cf  /p/sessionidx.go:1
#	0x2  github.com/topcheer/ggcode/internal/sessionidx.(*Index).indexLine+0x11  /p/sessionidx.go:2
3: 300 [3: 300] @ 0x3 0x4
#	0x3  github.com/topcheer/ggcode/internal/sessionidx.addPostings+0x3a3  /p/sessionidx.go:3
#	0x4  github.com/topcheer/ggcode/internal/sessionidx.(*Index).indexLine+0x12  /p/sessionidx.go:4
1: 100 [1: 100] @ 0x5 0x6
#	0x5  github.com/topcheer/ggcode/internal/sessionidx.addPostings+0x3cf  /p/sessionidx.go:1
#	0x6  github.com/topcheer/ggcode/internal/sessionidx.(*Manager).TailMissingSources+0x55  /p/manager.go:5
1: 50 [1: 50] @ 0x7
#	0x7  runtime.mallocgc+0x0  /p/runtime.go:6
`

// stripSymOff must only strip a genuine trailing +0x suffix (function
// names containing '+' elsewhere must survive).
func TestIssue5710StripSymOff(t *testing.T) {
	if got := stripSymOff("pkg.Func+0x3cf"); got != "pkg.Func" {
		t.Fatalf("strip failed: %q", got)
	}
	if got := stripSymOff("pkg.Func"); got != "pkg.Func" {
		t.Fatalf("bare symbol mangled: %q", got)
	}
	if got := stripSymOff("weird+name"); got != "weird+name" {
		t.Fatalf("non-offset plus mangled: %q", got)
	}
}
