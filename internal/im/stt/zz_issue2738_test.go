package stt

import (
	"os"
	"path/filepath"
	"testing"
)

func TestModelDownloadedInProcessObservation(t *testing.T) {
	// Isolate from a host that has the model cached under ~/.cache/whisper.
	t.Setenv("HOME", t.TempDir())
	w := &LocalWhisper{}
	if w.modelDownloaded("turbo") {
		t.Fatal("no cache file yet: modelDownloaded must be false")
	}
	w.markModelDownloaded("turbo")
	if !w.modelDownloaded("turbo") {
		t.Fatal("markModelDownloaded(turbo) must make modelDownloaded(turbo) true")
	}
}

func TestModelDownloadedCacheDirProbe(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	w := &LocalWhisper{}
	if w.modelDownloaded("turbo") {
		t.Fatal("no cache file yet: modelDownloaded must be false")
	}
	cacheDir := filepath.Join(home, ".cache", "whisper")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cacheDir, "turbo.pt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !w.modelDownloaded("turbo") {
		t.Fatal("turbo.pt present in cache dir: probe must report downloaded")
	}

	if err := os.Remove(filepath.Join(cacheDir, "turbo.pt")); err != nil {
		t.Fatal(err)
	}
	if !w.modelDownloaded("turbo") {
		t.Fatal("probe hit must be memoized in downloadedModels")
	}
}
