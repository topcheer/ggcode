package tui2

import (
	"fmt"
	"image"
	"sync"
	"testing"
)

func testImage() image.Image { return image.NewRGBA(image.Rect(0, 0, 1, 1)) }

// TestImageCachePutEvictsLeastRecentlyUsed pins the capacity fix: the decoded
// bitmap cache used to grow for the lifetime of the session, so a long session
// with many screenshots retained every decoded bitmap (tens of MB each).
func TestImageCachePutEvictsLeastRecentlyUsed(t *testing.T) {
	sh := &Shell{}
	for i := 0; i < 100; i++ {
		sh.imageCachePut(fmt.Sprintf("img-%03d", i), testImage(), nil)
	}
	sh.imageMu.Lock()
	defer sh.imageMu.Unlock()
	if len(sh.imageCache) != imageCacheLimit {
		t.Fatalf("cached %d bitmaps, want %d", len(sh.imageCache), imageCacheLimit)
	}
	for i := 0; i < 100-imageCacheLimit; i++ {
		key := fmt.Sprintf("img-%03d", i)
		if _, ok := sh.imageCache[key]; ok {
			t.Fatalf("oldest entry %q survived eviction", key)
		}
	}
	for i := 100 - imageCacheLimit; i < 100; i++ {
		key := fmt.Sprintf("img-%03d", i)
		if _, ok := sh.imageCache[key]; !ok {
			t.Fatalf("recent entry %q was evicted", key)
		}
	}
}

// TestImageCacheTouchKeepsHotEntry verifies the LRU part: reading an entry must
// protect it from the next eviction round.
func TestImageCacheTouchKeepsHotEntry(t *testing.T) {
	sh := &Shell{}
	for i := 0; i < 10; i++ {
		sh.imageCachePut(fmt.Sprintf("img-%03d", i), testImage(), nil)
	}
	sh.imageMu.Lock()
	sh.imageCacheTouchLocked("img-000")
	sh.imageMu.Unlock()
	// Fill up to one entry over the limit so exactly one entry is evicted:
	// img-001, not the refreshed img-000.
	for i := 10; i <= imageCacheLimit; i++ {
		sh.imageCachePut(fmt.Sprintf("img-%03d", i), testImage(), nil)
	}
	sh.imageMu.Lock()
	defer sh.imageMu.Unlock()
	if _, ok := sh.imageCache["img-000"]; !ok {
		t.Fatal("touched entry img-000 was evicted")
	}
	if _, ok := sh.imageCache["img-001"]; ok {
		t.Fatal("untouched entry img-001 survived eviction")
	}
}

// TestImageEncodedPutEvictsOldestFirst covers the native-protocol payload
// cache: those images never get a decoded bitmap, so eviction falls back to
// insertion order.
func TestImageEncodedPutEvictsOldestFirst(t *testing.T) {
	sh := &Shell{}
	sh.imageMu.Lock()
	defer sh.imageMu.Unlock()
	for i := 0; i < 100; i++ {
		sh.imageEncodedPutLocked(fmt.Sprintf("png-%03d", i), []byte{byte(i)})
	}
	if len(sh.imageEncoded) != imageEncodedLimit {
		t.Fatalf("cached %d payloads, want %d", len(sh.imageEncoded), imageEncodedLimit)
	}
	for i := 0; i < 100-imageEncodedLimit; i++ {
		key := fmt.Sprintf("png-%03d", i)
		if _, ok := sh.imageEncoded[key]; ok {
			t.Fatalf("oldest payload %q survived eviction", key)
		}
	}
	for i := 100 - imageEncodedLimit; i < 100; i++ {
		key := fmt.Sprintf("png-%03d", i)
		if _, ok := sh.imageEncoded[key]; !ok {
			t.Fatalf("recent payload %q was evicted", key)
		}
	}
}

// TestImageEncodedFollowsDecodedRecency verifies that a payload whose bitmap is
// still being displayed outlives a payload whose bitmap is stale.
func TestImageEncodedFollowsDecodedRecency(t *testing.T) {
	sh := &Shell{}
	sh.imageCachePut("a", testImage(), nil)
	sh.imageCachePut("b", testImage(), nil)
	sh.imageMu.Lock()
	defer sh.imageMu.Unlock()
	sh.imageEncodedPutLocked("a", []byte("A"))
	sh.imageEncodedPutLocked("b", []byte("B"))
	sh.imageCacheTouchLocked("a")
	sh.evictImageEncodedLocked(1)
	if _, ok := sh.imageEncoded["b"]; ok {
		t.Fatal("stale payload b survived eviction")
	}
	if _, ok := sh.imageEncoded["a"]; !ok {
		t.Fatal("hot payload a was evicted")
	}
}

// TestImageCacheEvictionDropsEncodedPayload verifies the two caches stay in
// step: once a bitmap is evicted its payload is dead weight.
func TestImageCacheEvictionDropsEncodedPayload(t *testing.T) {
	sh := &Shell{}
	sh.imageCachePut("old", testImage(), nil)
	sh.imageMu.Lock()
	sh.imageEncodedPutLocked("old", []byte("old"))
	sh.imageMu.Unlock()
	for i := 0; i < imageCacheLimit; i++ {
		sh.imageCachePut(fmt.Sprintf("new-%03d", i), testImage(), nil)
	}
	sh.imageMu.Lock()
	defer sh.imageMu.Unlock()
	if _, ok := sh.imageCache["old"]; ok {
		t.Fatal("old bitmap survived eviction")
	}
	if _, ok := sh.imageEncoded["old"]; ok {
		t.Fatal("payload of an evicted bitmap is still cached")
	}
}

// TestImageCacheConcurrentPuts exercises the cache from several goroutines;
// run with -race to prove the mutex covers every access.
func TestImageCacheConcurrentPuts(t *testing.T) {
	sh := &Shell{}
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				key := fmt.Sprintf("g%d-%03d", g, i)
				sh.imageCachePut(key, testImage(), nil)
				sh.imageMu.Lock()
				sh.imageCacheTouchLocked(key)
				sh.imageEncodedPutLocked(key, []byte{byte(g)})
				sh.imageMu.Unlock()
			}
		}(g)
	}
	wg.Wait()
	sh.imageMu.Lock()
	defer sh.imageMu.Unlock()
	if len(sh.imageCache) > imageCacheLimit {
		t.Fatalf("cached %d bitmaps, want <= %d", len(sh.imageCache), imageCacheLimit)
	}
	if len(sh.imageEncoded) > imageEncodedLimit {
		t.Fatalf("cached %d payloads, want <= %d", len(sh.imageEncoded), imageEncodedLimit)
	}
}
