package toolreplay

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func entryWithImage(input string, nofit bool) Entry {
	return Entry{
		ToolName:  "observe",
		Input:     []byte(input),
		InputHash: HashInput([]byte(input)),
		Result: Result{Content: "shot", Images: []ResultImage{
			{MIME: "image/png", Base64: "AAAA", Width: 1600, Height: 400, NoFit: nofit},
		}},
	}
}

func savedVersion(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), `"version"`) {
			return strings.TrimSpace(l)
		}
	}
	t.Fatalf("no version member in %s:\n%s", path, raw)
	return ""
}

// A tape without a NoFit image is written as version 1 (every older binary
// reads it); one with a NoFit observation shot is written as version 2, which
// older binaries refuse instead of refitting the shot under replayed
// coordinates.
func TestSaveVersionsNoFitTapesAsTwo(t *testing.T) {
	dir := t.TempDir()
	plain := NewTape()
	plain.Record(entryWithImage(`{}`, false))
	plainPath := filepath.Join(dir, "plain.tape.json")
	if err := plain.Save(plainPath); err != nil {
		t.Fatal(err)
	}
	if got := savedVersion(t, plainPath); got != `"version": 1,` {
		t.Fatalf("NoFit-free tape written with %s, want version 1", got)
	}

	nofit := NewTape()
	nofit.Record(entryWithImage(`{}`, false))
	nofit.Record(entryWithImage(`{"mode":"nofit"}`, true))
	nofitPath := filepath.Join(dir, "nofit.tape.json")
	if err := nofit.Save(nofitPath); err != nil {
		t.Fatal(err)
	}
	if got := savedVersion(t, nofitPath); got != `"version": 2,` {
		t.Fatalf("NoFit tape written with %s, want version 2", got)
	}
	loaded, err := LoadTape(nofitPath)
	if err != nil {
		t.Fatalf("LoadTape of a v2 tape: %v", err)
	}
	e, ok := loaded.Lookup("observe", []byte(`{"mode":"nofit"}`), true)
	if !ok || !e.Result.Images[0].NoFit {
		t.Fatalf("v2 tape lost NoFit on load: ok=%v", ok)
	}
}

// The reader accepts versions 1 and 2 and refuses anything else with the
// version mismatch error - the same refusal an older binary (version 1 only)
// gives a v2 tape, which is what protects a NoFit shot from being refit.
func TestLoadTapeAcceptsOneAndTwoRefusesOthers(t *testing.T) {
	tape := NewTape()
	tape.Record(entryWithImage(`{}`, true))
	path := filepath.Join(t.TempDir(), "session.tape.json")
	if err := tape.Save(path); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	v1 := strings.Replace(string(raw), `"version": 2`, `"version": 1`, 1)
	if _, err := LoadTapeFromString(t, v1); err != nil {
		t.Fatalf("version 1 must load: %v", err)
	}
	for _, v := range []string{`"version": 0`, `"version": 3`, `"version": -1`} {
		if _, err := LoadTapeFromString(t, strings.Replace(string(raw), `"version": 2`, v, 1)); err == nil || !strings.Contains(err.Error(), "tape version mismatch") {
			t.Fatalf("%s must be refused with the version mismatch error, got %v", v, err)
		}
	}
	// A hand-edited or truncated file with no version member at all decodes
	// to 0 and is refused like any other unknown version.
	if _, err := LoadTapeFromString(t, strings.Replace(string(raw), `"version": 2`, `"version": null`, 1)); err == nil || !strings.Contains(err.Error(), "tape version mismatch") {
		t.Fatalf("a null version must be refused with the version mismatch error, got %v", err)
	}
	noVersion := regexp.MustCompile(`\s*"version":\s*2,`).ReplaceAllString(string(raw), "")
	if noVersion == string(raw) {
		t.Fatalf("version member not found in the saved tape:\n%s", raw)
	}
	if _, err := LoadTapeFromString(t, noVersion); err == nil || !strings.Contains(err.Error(), "tape version mismatch") {
		t.Fatalf("a missing version must be refused with the version mismatch error, got %v", err)
	}
}

func LoadTapeFromString(t *testing.T, content string) (*Tape, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tape.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return LoadTape(path)
}
