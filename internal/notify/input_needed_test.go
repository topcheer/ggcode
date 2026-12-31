package notify

import (
	"testing"

	"github.com/topcheer/ggcode/internal/config"
)

// OnInputNeeded must tolerate every mode / bell / desktop combination and an
// empty summary on the default emitter. The per-mode policy itself is pinned
// with a recording emitter in TestNotifierInputNeeded (emitter_test.go).
func TestOnInputNeededDoesNotPanic(t *testing.T) {
	configs := []config.NotificationConfig{
		{},
		{Mode: "off"},
		{Mode: "all", Bell: bellPtr(true), Desktop: true},
		{Mode: "errors", Desktop: true},
		{Mode: "long", Bell: bellPtr(false), Desktop: false},
		{Mode: "unknown", Bell: bellPtr(true)},
	}
	for _, cfg := range configs {
		OnInputNeeded(cfg, "test")
		OnInputNeeded(cfg, "")
	}
}
