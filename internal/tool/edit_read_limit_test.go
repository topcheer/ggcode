package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeOversizedFile(t *testing.T, path string) {
	t.Helper()
	data := bytes.Repeat([]byte("x"), maxFileSize+1)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

// The edit tools used to os.ReadFile the whole target before editing, so a
// file above read_file's 10MB whole-file cap was slurped into memory (or
// OOM'd the process) instead of failing with a clear error. They now share
// the bounded readWholeFileForEdit helper.
func TestEditFileRefusesOversizedFile(t *testing.T) {
	dir := t.TempDir()
	writeOversizedFile(t, filepath.Join(dir, "big.txt"))

	res, err := EditFile{WorkingDir: dir}.Execute(context.Background(),
		json.RawMessage(`{"file_path":"big.txt","old_text":"x","new_text":"y"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(res.Content, "too large") {
		t.Errorf("expected a too-large error, got isErr=%v content=%q", res.IsError, res.Content)
	}
}

func TestMultiEditFileRefusesOversizedFile(t *testing.T) {
	dir := t.TempDir()
	writeOversizedFile(t, filepath.Join(dir, "big.txt"))

	res, err := MultiEditFile{WorkingDir: dir}.Execute(context.Background(),
		json.RawMessage(`{"file_path":"big.txt","edits":[{"old_text":"x","new_text":"y"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(res.Content, "too large") {
		t.Errorf("expected a too-large error, got isErr=%v content=%q", res.IsError, res.Content)
	}
}

func TestNotebookEditRefusesOversizedFile(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "big.ipynb")
	writeOversizedFile(t, fp)

	res, err := NotebookEdit{}.Execute(context.Background(),
		json.RawMessage(`{"notebook_path":`+jsonString(fp)+`,"operation":"replace","cell_number":0,"source":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(res.Content, "too large") {
		t.Errorf("expected a too-large error, got isErr=%v content=%q", res.IsError, res.Content)
	}
}

func TestMultiFileEditRefusesOversizedFile(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "big.txt")
	writeOversizedFile(t, fp)

	res, err := MultiFileEdit{WorkingDir: dir}.Execute(context.Background(),
		json.RawMessage(`{"mode":"atomic","files":[{"path":`+jsonString(fp)+`,"edits":[{"old_text":"x","new_text":"y"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(res.Content, "too large") {
		t.Errorf("expected a too-large planning error, got isErr=%v content=%q", res.IsError, res.Content)
	}
}

func TestMultiFileWriteAtomicRefusesOversizedSnapshot(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "big.txt")
	writeOversizedFile(t, fp)

	res, err := MultiFileWrite{WorkingDir: dir}.Execute(context.Background(),
		json.RawMessage(`{"mode":"atomic","files":[{"path":`+jsonString(fp)+`,"content":"new"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(res.Content, "cannot back up") {
		t.Errorf("expected atomic mode to refuse the unbounded backup, got isErr=%v content=%q", res.IsError, res.Content)
	}
	// The oversized file must be untouched.
	info, err := os.Stat(fp)
	if err != nil || info.Size() != int64(maxFileSize+1) {
		t.Errorf("oversized file was modified by the refused atomic write: size=%v err=%v", info.Size(), err)
	}
}

// write_file only reads the old content for its no-change diff; an oversized
// existing file skips that diff and is overwritten normally.
func TestWriteFileOverwritesOversizedFileWithoutReadingIt(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "big.txt")
	writeOversizedFile(t, fp)

	res, err := WriteFile{WorkingDir: dir}.Execute(context.Background(),
		json.RawMessage(`{"path":"big.txt","content":"replacement"}`))
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("write_file failed on an oversized file: %q", res.Content)
	}
	got, err := os.ReadFile(fp)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "replacement" {
		t.Errorf("file was not overwritten: %q", got)
	}
}

func TestReadWholeFileForEditAllowsFileAtCap(t *testing.T) {
	dir := t.TempDir()
	fp := filepath.Join(dir, "ok.txt")
	if err := os.WriteFile(fp, bytes.Repeat([]byte("x"), maxFileSize), 0o644); err != nil {
		t.Fatal(err)
	}
	data, err := readWholeFileForEdit(fp)
	if err != nil {
		t.Fatalf("a file exactly at the cap must be readable: %v", err)
	}
	if len(data) != maxFileSize {
		t.Errorf("read %d bytes, want %d", len(data), maxFileSize)
	}
}
