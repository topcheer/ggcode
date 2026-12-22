package provider

// Context-window knowledge, inferred from real overflow errors only.
//
// The proactive context-window probe (tiered requests of up to 1.5M tokens
// against an unknown model, silently, on model switch) was removed: it spent
// up to 1.5M input tokens per unknown model in one burst and its budget gave
// up after the first rejected tier. What remains parses the exact window out
// of an actual "context length exceeded" error (InferContextWindowFromError),
// caches it per vendor|baseURL|model, and never sends a request of its own.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/topcheer/ggcode/internal/config"
	"github.com/topcheer/ggcode/internal/debug"
	"github.com/topcheer/ggcode/internal/util"
)

var (
	probeCacheMu sync.RWMutex
	probeCache   = map[string]int{}
	probeLoaded  bool
)

func probeCachePath() string {
	return filepath.Join(config.ConfigDir(), "state", "context_windows.json")
}

const probeCacheVersion = 3

type probeCacheData struct {
	Version int            `json:"version"`
	Entries map[string]int `json:"entries"`
}

func loadProbeCache() {
	path := probeCachePath()
	data, err := os.ReadFile(path)
	if err != nil {
		debug.Log("probe", "no cache file at %s: %v", path, err)
		return
	}

	var cache probeCacheData
	if err := json.Unmarshal(data, &cache); err == nil && cache.Version > 0 {

		if cache.Version < probeCacheVersion {
			debug.Log("probe", "cache migration: v%d → v%d", cache.Version, probeCacheVersion)
			dropped := applyCacheMigration(cache.Version, &cache)
			cache.Version = probeCacheVersion
			saveProbeCacheData(cache)
			probeCacheMu.Lock()
			probeCache = cache.Entries
			probeCacheMu.Unlock()
			debug.Log("probe", "loaded %d entries from %s (dropped %d legacy entries)",
				len(cache.Entries), path, dropped)
			return
		}

		probeCacheMu.Lock()
		probeCache = cache.Entries
		probeCacheMu.Unlock()
		debug.Log("probe", "loaded %d entries from %s", len(cache.Entries), path)
		return
	}

	debug.Log("probe", "legacy cache format detected, migrating to v%d", probeCacheVersion)
	var legacyMap map[string]int
	if err := json.Unmarshal(data, &legacyMap); err != nil {
		debug.Log("probe", "cache parse error: %v", err)
		return
	}

	entries := make(map[string]int, len(legacyMap))
	for k, v := range legacyMap {
		entries[k] = v
	}
	cache = probeCacheData{
		Version: probeCacheVersion,
		Entries: entries,
	}
	dropped := applyCacheMigration(0, &cache)
	saveProbeCacheData(cache)
	probeCacheMu.Lock()
	probeCache = cache.Entries
	probeCacheMu.Unlock()
	debug.Log("probe", "loaded %d entries from %s (dropped %d legacy entries)",
		len(cache.Entries), path, dropped)
}

func applyCacheMigration(fromVersion int, cache *probeCacheData) int {
	dropped := 0
	if fromVersion < 2 {
		minTier := contextOverflowTiers[len(contextOverflowTiers)-1]
		for k, v := range cache.Entries {
			if v < minTier {
				delete(cache.Entries, k)
				dropped++
			}
		}
	}
	if fromVersion < 3 {

		for k := range cache.Entries {
			model := k
			if idx := strings.LastIndex(k, "|"); idx >= 0 {
				model = k[idx+1:]
			}
			if lookupKnownRetiredFamilyHijack(model) {
				delete(cache.Entries, k)
				dropped++
			}
		}
	}
	return dropped
}

func lookupKnownRetiredFamilyHijack(model string) bool {
	if LookupKnownModelContextWindow(model) != 0 {
		return false
	}
	for _, fam := range []string{"gpt-4", "qwen3", "glm-4", "deepseek-chat", "deepseek-v3"} {
		if strings.HasPrefix(strings.ToLower(model), fam) {
			return true
		}
	}
	return false
}

func saveProbeCache() {
	probeCacheMu.RLock()
	snap := make(map[string]int, len(probeCache))
	for k, v := range probeCache {
		snap[k] = v
	}
	probeCacheMu.RUnlock()

	cache := probeCacheData{
		Version: probeCacheVersion,
		Entries: snap,
	}
	saveProbeCacheData(cache)
}

func saveProbeCacheData(cache probeCacheData) {
	path := probeCachePath()
	var unlock func()
	if lock, err := util.FileLock(path + ".flock"); err == nil {
		unlock = lock
		defer unlock()
	} else {
		debug.Log("probe", "cache lock unavailable: %v", err)
	}

	if data, err := os.ReadFile(probeCachePath()); err == nil {
		var onDisk probeCacheData
		if json.Unmarshal(data, &onDisk) == nil {
			merged := make(map[string]int, len(cache.Entries)+len(onDisk.Entries))
			for k, v := range onDisk.Entries {
				merged[k] = v
			}
			for k, v := range cache.Entries {
				merged[k] = v
			}
			cache.Entries = merged
		}
	}
	data, err := json.MarshalIndent(cache, "", "  ")
	if err != nil {
		debug.Log("probe", "cache marshal error: %v", err)
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		debug.Log("probe", "cache mkdir error: %v", err)
		return
	}
	if err := util.AtomicWriteFile(path, data, 0o644); err != nil {
		debug.Log("probe", "cache save error: %v", err)
	} else {
		debug.Log("probe", "cache saved %d entries to %s", len(cache.Entries), path)
	}
}

func LookupProbeCache(key string) int {
	if !probeLoaded {
		loadProbeCache()
		probeLoaded = true
	}
	probeCacheMu.RLock()
	defer probeCacheMu.RUnlock()
	return probeCache[key]
}

func SetProbeCache(key string, window int) {
	if window <= 0 {
		return
	}
	probeCacheMu.Lock()
	probeCache[key] = window
	probeCacheMu.Unlock()
	saveProbeCache()
	debug.Log("probe", "cached context_window=%d for key=%s", window, key)
}

var contextOverflowTiers = []int{
	2_000_000,
	1_000_000,
	512_000,
	256_000,
	200_000,
	168_000,
	128_000,
}

func matchOverflowTier(tokenCount int) int {
	for _, tier := range contextOverflowTiers {
		if tier <= tokenCount {
			return tier
		}
	}
	return 0
}

func InferContextWindowFromError(
	err error,
	currentTokenCount int,
	currentMaxTokens int,
	probeKey string,
	setMaxTokens func(int),
) int {
	if probeKey == "" {
		return 0
	}

	exactWindow := parseContextWindowFromError(err)
	if exactWindow <= 0 {
		debug.Log("probe", "overflow inference: no exact window in error, refusing to guess (tokens=%d, current=%d, key=%s)",
			currentTokenCount, currentMaxTokens, probeKey)
		return 0
	}

	tier := matchOverflowTier(exactWindow)
	if tier == 0 {
		tier = exactWindow
	}

	if tier >= currentMaxTokens {
		debug.Log("probe", "overflow inference: tier=%d >= current=%d, no update needed",
			tier, currentMaxTokens)
		return 0
	}

	debug.Log("probe", "overflow inference: parsed=%d tier=%d (was %d, key=%s)",
		exactWindow, tier, currentMaxTokens, probeKey)
	setMaxTokens(tier)
	SetProbeCache(probeKey, tier)
	return tier
}

var contextLimitPatterns = []*regexp.Regexp{

	regexp.MustCompile(`(?i)maximum context length\D+(\d+)`),

	regexp.MustCompile(`(?i)(\d+)\s*tokens?\s*>\s*(\d+)(?:\s*tokens?)?\s*maximum`),

	regexp.MustCompile(`(?i)maximum is\s+(\d+)`),

	regexp.MustCompile(`(?i)exceeds.*?\((\d+)[^)]*\)`),

	regexp.MustCompile(`(?i)(?:token|context|prompt|input)\s+limit\W+(\d+)`),

	regexp.MustCompile(`(?i)limit\W+(?:of\s+)?(\d+)\s*tokens?`),

	regexp.MustCompile(`(?i)maximum of\s+(\d+)\s*tokens?`),

	regexp.MustCompile(`(?i)model.*?max\w*\W+(\d+)\s*tokens?`),
}

func parseContextWindowFromError(err error) int {
	if err == nil {
		return 0
	}
	msg := err.Error()
	for i, re := range contextLimitPatterns {
		m := re.FindStringSubmatch(msg)
		if len(m) >= 2 {

			n, err := strconv.Atoi(m[len(m)-1])
			if err == nil && n >= 1000 {
				debug.Log("probe", "parsed context_window=%d from error (pattern #%d): %s", n, i, msg)
				return n
			}
		}
	}
	debug.Log("probe", "could not parse context window from error: %s", msg)
	return 0
}

func MakeProbeKey(vendor, baseURL, model string) string {
	return strings.Join([]string{
		strings.TrimSpace(vendor),
		strings.TrimSpace(baseURL),
		strings.TrimSpace(model),
	}, "|")
}
