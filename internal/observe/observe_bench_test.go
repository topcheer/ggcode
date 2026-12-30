package observe

import "testing"

// The cheap path a poller uses: these numbers are the whole cost an
// observed process pays per tick (see the package doc and docs/guide/
// observability.md). Run: go test -bench . -run NONE ./internal/observe/
func BenchmarkReadMetrics(b *testing.B) {
	for i := 0; i < b.N; i++ {
		ReadMetrics()
	}
}

func BenchmarkReadMemNoSites(b *testing.B) {
	for i := 0; i < b.N; i++ {
		ReadMem(0)
	}
}

func BenchmarkReadMemTopSites(b *testing.B) {
	for i := 0; i < b.N; i++ {
		ReadMem(10)
	}
}

func BenchmarkGoroutinesSummary(b *testing.B) {
	for i := 0; i < b.N; i++ {
		Goroutines()
	}
}

func BenchmarkTakeNoGoroutines(b *testing.B) {
	for i := 0; i < b.N; i++ {
		Take(false, nil)
	}
}
