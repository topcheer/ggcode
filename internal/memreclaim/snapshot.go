package memreclaim

import (
	"fmt"
	"runtime"
	"time"
)

// Snapshot is one reading of the process's memory: the Go heap (MemStats),
// goroutines and the native side (C allocator, OS footprint).
type Snapshot struct {
	At           time.Time        `json:"at"`
	HeapAlloc    uint64           `json:"heapAllocBytes"`
	HeapInuse    uint64           `json:"heapInuseBytes"`
	HeapIdle     uint64           `json:"heapIdleBytes"`
	HeapReleased uint64           `json:"heapReleasedBytes"`
	HeapSys      uint64           `json:"heapSysBytes"`
	Sys          uint64           `json:"sysBytes"`
	NumGC        uint32           `json:"numGC"`
	Goroutines   int              `json:"goroutines"`
	Native       NativeMemory     `json:"native"`
	MemStats     runtime.MemStats `json:"-"`
}

// Take reads the Go heap, the goroutine count and the native side. MemStats
// is a stop-the-world read of ~100 µs; call it from a user action (/mem), not
// per frame.
func Take() Snapshot {
	var ms runtime.MemStats
	(*statsFn.Load())(&ms)
	return Snapshot{
		At:           time.Now(),
		HeapAlloc:    ms.HeapAlloc,
		HeapInuse:    ms.HeapInuse,
		HeapIdle:     ms.HeapIdle,
		HeapReleased: ms.HeapReleased,
		HeapSys:      ms.HeapSys,
		Sys:          ms.Sys,
		NumGC:        ms.NumGC,
		Goroutines:   runtime.NumGoroutine(),
		Native:       nativeStatsFn(),
		MemStats:     ms,
	}
}

// Summary renders the reading as one line for the transcript. The native part
// is omitted where the platform reports nothing.
func (s Snapshot) Summary() string {
	line := fmt.Sprintf("Go heap %s in use (%s alloc, %s released to OS, %s sys) | goroutines %d",
		MiB(s.HeapInuse), MiB(s.HeapAlloc), MiB(s.HeapReleased), MiB(s.Sys), s.Goroutines)
	if s.Native.MallocBytes > 0 {
		line += fmt.Sprintf(" | C allocator %s", MiB(s.Native.MallocBytes))
		// Millions of small blocks are the signature of a framework leak
		// (one NSError + block per failed call), invisible in bytes alone.
		if s.Native.MallocNodes >= 1_000_000 {
			line += fmt.Sprintf(" in %.1fM blocks", float64(s.Native.MallocNodes)/1e6)
		}
	}
	if s.Native.FootprintBytes > 0 {
		line += fmt.Sprintf(" | process footprint %s", MiB(s.Native.FootprintBytes))
	}
	return line
}

// MiB formats a byte count as a compact human value.
func MiB(b uint64) string {
	switch {
	case b >= 1<<30:
		return fmt.Sprintf("%.2f GB", float64(b)/(1<<30))
	case b >= 1<<20:
		return fmt.Sprintf("%.0f MB", float64(b)/(1<<20))
	case b >= 1<<10:
		return fmt.Sprintf("%.0f KB", float64(b)/(1<<10))
	default:
		return fmt.Sprintf("%d B", b)
	}
}
