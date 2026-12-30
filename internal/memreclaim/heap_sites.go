package memreclaim

import "time"

// heap_sites.go: the heap profile by allocation site, for an outside reader.
//
// The sampler (sample.go) aggregates the Go heap profile's text form into
// per-site rows for its JSONL records; observe (the WebUI's /api/observe)
// needs the same rows on demand. HeapSites is that reader - one profile
// encode (no forced GC: pprof.Lookup("heap") reads the profile as it is),
// aggregated exactly as the sampler's records, with the raw-sample scale
// caveat below.

// HeapSite is one allocation site of the Go heap: the innermost frame and
// its caller, with the sampled bytes and object counts in both views.
//
// Bytes are RAW UNSCALED SAMPLED BYTES (the ATTRIBUTION SCALE block in
// sample.go): a site's true share is roughly its bytes scaled by the
// sampling rate against the object size; the ranking is reliable, the
// absolute numbers are a lower bound. Compare rows against each other and
// against Total, not against HeapInuse.
type HeapSite struct {
	Site         string `json:"site"`
	Function     string `json:"function"`
	Caller       string `json:"caller,omitempty"`
	InuseBytes   uint64 `json:"inuseBytes"`
	LiveObjects  uint64 `json:"liveObjects"`
	AllocBytes   uint64 `json:"allocBytes,omitempty"`
	AllocObjects uint64 `json:"allocObjects,omitempty"`
}

// HeapTail is everything past the top-N cut, summed.
type HeapTail struct {
	Sites       uint64 `json:"sites"`
	InuseBytes  uint64 `json:"inuseBytes"`
	LiveObjects uint64 `json:"liveObjects"`
}

// HeapSitesResult is the aggregated heap profile.
type HeapSitesResult struct {
	At         time.Time  `json:"at"`
	SampleRate uint64     `json:"sampleRate"` // runtime.MemProfileRate as recorded in the profile
	InuseTotal uint64     `json:"inuseTotal"` // sampled in-use bytes over ALL sites
	AllocTotal uint64     `json:"allocTotal"` // sampled cumulative allocation bytes over ALL sites
	Top        []HeapSite `json:"top"`        // by in-use bytes, then by live objects
	AllocTop   []HeapSite `json:"allocTop"`   // by cumulative allocation bytes
	Tail       HeapTail   `json:"tail"`
	Sites      int        `json:"sites"` // sites in Top (the cut)
}

// HeapSites aggregates the current Go heap profile by allocation site: the
// top n sites by in-use bytes (n <= 0 keeps every site, bounded by the
// profile), the same by cumulative allocation, and the tail sums. It never
// forces a GC; on a large heap the encode takes a few milliseconds.
func HeapSites(n int) HeapSitesResult {
	if n <= 0 {
		n = 1 << 20 // every site the profile has
	}
	agg := heapProfileAgg(n)
	res := HeapSitesResult{At: time.Now(), SampleRate: agg.Rate, InuseTotal: agg.Total, AllocTotal: agg.AllocTotal, Sites: len(agg.Top)}
	for _, s := range agg.Top {
		res.Top = append(res.Top, HeapSite{Site: s.Site, Function: s.Fn, Caller: s.Caller, InuseBytes: s.Bytes, LiveObjects: s.Objects})
	}
	for _, s := range agg.AllocTop {
		res.AllocTop = append(res.AllocTop, HeapSite{Site: s.Site, Function: s.Fn, Caller: s.Caller, InuseBytes: s.Bytes, LiveObjects: s.Objects, AllocBytes: s.AllocBytes, AllocObjects: s.AllocObjects})
	}
	res.Tail = HeapTail{Sites: agg.Tail.Sites, InuseBytes: agg.Tail.InuseBytes, LiveObjects: agg.Tail.LiveObjects}
	return res
}
