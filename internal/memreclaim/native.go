package memreclaim

// native.go: memory the Go runtime does not account for.
//
// Go's MemStats and heap profiles only describe the Go heap. Bytes held by
// the C allocator (cgo frameworks: ScreenCaptureKit, CoreGraphics, ...) and
// the OS-level resident/footprint number the user sees in Activity Monitor
// are invisible to them. A long-lived TUI on macOS accumulated several GB of
// NSError/block objects in the malloc zone while every Go-side number said
// "50 MB in use" (#6162); the sampler's attribution gap was the only hint.
// NativeMemory makes that gap explicit in every record.

// NativeMemory is process memory outside the Go heap. A field is 0 when the
// platform cannot report it. The JSON names are the sampler's contract
// (statsRecord.Native, Snapshot.Native, /mem dump's snapshot.json): the
// configuration guide documents them as mallocBytes / mallocNodes /
// footprintBytes.
type NativeMemory struct {
	// MallocBytes is the live byte count of the C allocator's default zone
	// (malloc_zone_statistics size_in_use on darwin).
	MallocBytes uint64 `json:"mallocBytes"`
	// MallocNodes is the number of live allocations in that zone (the default
	// zone is where Foundation/AppKit objects live; the nano/scalable zones are
	// not included). A leak of
	// many small framework objects (NSError + block per failed call) shows
	// here long before the byte count is impressive: 78 million nodes was
	// 4.6 GB (#6162).
	MallocNodes uint64 `json:"mallocNodes"`
	// FootprintBytes is the OS's memory footprint of the process (darwin
	// phys_footprint: resident dirty pages plus compressed pages).
	FootprintBytes uint64 `json:"footprintBytes"`
}

// nativeStatsFn is the platform hook (seam for tests).
var nativeStatsFn = nativeStats

// Native reports the process's non-Go memory (C allocator bytes, OS
// footprint); zero fields mean the platform cannot report them.
func Native() NativeMemory { return nativeStatsFn() }
