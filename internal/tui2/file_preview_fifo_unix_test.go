//go:build !windows

package tui2

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// TestFilePreviewSampleDoesNotBlockOnFIFO reproduces the frozen UI: selecting
// a FIFO in the file browser used to reach os.Open, which blocks until a
// writer opens the pipe. The preview must reject it without opening.
func TestFilePreviewSampleDoesNotBlockOnFIFO(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "channel")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	done := make(chan struct{})
	var info os.FileInfo
	var err error
	go func() {
		defer close(done)
		_, info, err = filePreviewSample(fifo)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("filePreviewSample blocked on a FIFO")
	}
	if !errors.Is(err, errNotPreviewable) {
		t.Fatalf("error = %v, want errNotPreviewable", err)
	}
	if info == nil || info.Mode()&os.ModeNamedPipe == 0 {
		t.Fatalf("mode = %v, want a named pipe", info)
	}
	if got := fileTypeLabel(info.Mode()); got != "Named pipe (FIFO)" {
		t.Fatalf("fileTypeLabel = %q, want %q", got, "Named pipe (FIFO)")
	}
}
