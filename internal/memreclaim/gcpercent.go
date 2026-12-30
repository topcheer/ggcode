package memreclaim

import "runtime/metrics"

// gcpercent.go: reading GOGC without touching it.
//
// runtime/debug.SetGCPercent(-1) is NOT a read: a negative percentage
// turns the garbage collector off (GOGC=off) and returns the previous
// setting. Code that used it as a getter left the collector disabled
// whenever the "restore" branch was skipped. The read-only view is the
// runtime/metrics gauge /gc/gogc:percent, which reports the raw setting
// (-1 as an uint64) for GOGC=off.

// GCPercent returns the current GOGC growth target, or -1 when the garbage
// collector is off (GOGC=off). It never changes the setting.
func GCPercent() int {
	s := []metrics.Sample{{Name: "/gc/gogc:percent"}}
	metrics.Read(s)
	raw := s[0].Value.Uint64()
	if raw > 1<<31 { // -1 as an uint64: GOGC=off
		return -1
	}
	return int(raw)
}

// GCEnabled reports whether automatic garbage collection is on.
func GCEnabled() bool { return GCPercent() >= 0 }
