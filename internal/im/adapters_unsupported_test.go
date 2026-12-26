package im

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/topcheer/ggcode/internal/config"
)

// The factory used to log "unknown platform ... skipping start" and return
// nil, so the IM form's save read as a success ("Updated IM adapter") for an
// adapter that never starts. An explicit start now reports it.
func TestStartNamedAdapterReportsUnsupportedPlatform(t *testing.T) {
	mgr := NewManager()
	cfg := config.IMConfig{Adapters: map[string]config.IMAdapterConfig{
		"syno": {Enabled: true, Platform: string(PlatformSynology)},
	}}
	err := StartNamedAdapter(context.Background(), cfg, "syno", mgr)
	if !errors.Is(err, ErrUnsupportedPlatform) {
		t.Fatalf("start of a recipe-less platform = %v, want ErrUnsupportedPlatform", err)
	}
	if !strings.Contains(err.Error(), "synology") {
		t.Fatalf("error must name the platform: %v", err)
	}
}
