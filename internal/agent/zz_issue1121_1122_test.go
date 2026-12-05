package agent

import (
	"strings"
	"testing"
)

const rangeGoroutineCaptureSrc = `package main

func process(items []int) {
	for _, item := range items {
		go func() {
			println(item)
		}()
	}
}
`

const registrySrc1121 = `package main
type Handler struct{ Name string }

var handlers = make(map[string]Handler)

func register(items []Handler) {
	for _, it := range items {
		handlers[it.Name] = it
	}
}
`

func TestIssue1121_PackageLevelRegistryNoWarning(t *testing.T) {
	warnings := checkMapPrealloc("registry.go", "", registrySrc1121)
	if len(warnings) != 0 {
		t.Fatalf("#1121: package-level registry map must not warn, got: %v", warnings)
	}
}

func TestIssue1121_LocalMapStillWarnedInMixedFunc(t *testing.T) {
	code := `package main
type Handler struct{ Name string }
type Item struct{ Key string; H Handler }

var handlers = make(map[string]Handler)

func register(items []Item) map[string]bool {
	seen := make(map[string]bool)
	for _, it := range items {
		handlers[it.Key] = it.H
		seen[it.Key] = true
	}
	return seen
}
`
	warnings := checkMapPrealloc("mixed.go", "", code)
	if len(warnings) != 1 {
		t.Fatalf("#1121: expected exactly 1 warning for local 'seen', got %d: %v", len(warnings), warnings)
	}
	if !strings.Contains(warnings[0], `"seen"`) {
		t.Fatalf("#1121: expected the warning to name the local 'seen', got: %s", warnings[0])
	}
}
