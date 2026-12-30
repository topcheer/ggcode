// file regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package tool

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	goimage "image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	ggimage "github.com/topcheer/ggcode/internal/image"
)

// ---- from zz_issue3164_test.go ----

func findChange3164(files []FileChangeInfo, path string) *FileChangeInfo {
	for i := range files {
		if files[i].Path == path {
			return &files[i]
		}
	}
	return nil
}

func TestIssue3164_HeaderShapedContentCounted(t *testing.T) {
	diff := `diff --git a/docs/guide.md b/docs/guide.md
index 111..222 100644
--- a/docs/guide.md
+++ b/docs/guide.md
@@ -1,4 +1,6 @@
 context line
-plain old
+plain new
---- markdown hr (deleted)
++++ markdown hr (added)
--- strikethrough note (deleted)
+++ nested diff example (added)
-- dash marker (deleted)
++ plus marker (added)
`
	files := parseFileChanges(diff)
	fc := findChange3164(files, "docs/guide.md")
	if fc == nil {
		t.Fatalf("file missing from parsed changes: %+v", files)
	}

	if fc.Additions != 4 {
		t.Errorf("Additions = %d, want 4 (header-shaped content counted, #3164)", fc.Additions)
	}
	if fc.Deletions != 4 {
		t.Errorf("Deletions = %d, want 4 (header-shaped content counted, #3164)", fc.Deletions)
	}
}

func TestIssue3164_NewFileHeaderPairStillSkipped(t *testing.T) {
	diff := `diff --git a/new.md b/new.md
new file mode 100644
index 000..333
--- /dev/null
+++ b/new.md
@@ -0,0 +1,2 @@
+first real line
+++ literally-header-shaped content line
`
	files := parseFileChanges(diff)
	fc := findChange3164(files, "new.md")
	if fc == nil {
		t.Fatalf("new.md missing from parsed changes: %+v", files)
	}

	if fc.Additions != 2 {
		t.Errorf("Additions = %d, want 2 (header pair skipped, content counted)", fc.Additions)
	}
	if fc.Deletions != 0 {
		t.Errorf("Deletions = %d, want 0", fc.Deletions)
	}
}

func TestIssue3164_DeletedFileStillZero(t *testing.T) {
	diff := `diff --git a/gone.go b/gone.go
deleted file mode 100644
index 444..000
--- a/gone.go
+++ /dev/null
@@ -1,2 +0,0 @@
-func Gone() {}
---- weird but deleted content line
`
	files := parseFileChanges(diff)
	fc := findChange3164(files, "gone.go")
	if fc == nil {
		t.Fatalf("gone.go missing from parsed changes: %+v", files)
	}
	if fc.Additions != 0 || fc.Deletions != 2 {
		t.Errorf("deleted file counts = +%d/-%d, want +0/-2 (header pair skipped, content counted)", fc.Additions, fc.Deletions)
	}
}

// ---- from zz_issue4428_test.go ----

func TestIssue4428LockFileFieldRaceClean(t *testing.T) {
	dir := t.TempDir()
	m := NewCodeIndexManager(dir)
	defer m.Stop()
	m.doBuild(context.Background())

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			if m.tryLock() {
				m.unlock()
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			m.unlock()
		}
	}()
	wg.Wait()

	m.mu.Lock()
	stale := m.lockFile
	m.mu.Unlock()
	if stale != nil {
		t.Fatal("lockFile left set after balanced acquire/release cycles")
	}
	if !m.tryLock() {
		t.Fatal("tryLock must succeed after hammer (no leaked flock)")
	}
	m.unlock()
}

func TestIssue4428DirtyChannelFiltersNonCodeFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "code.go"), []byte("package p\nvar keepme int\n"), 0644); err != nil {
		t.Fatal(err)
	}
	m := NewCodeIndexManager(dir)
	defer m.Stop()
	m.doBuild(context.Background())

	m.mu.RLock()
	before := len(m.index.docs)
	m.mu.RUnlock()

	bin := filepath.Join(dir, "payload.bin")
	if err := os.WriteFile(bin, []byte("uniquetermbinpayload uniqbinx termz"), 0644); err != nil {
		t.Fatal(err)
	}
	m.MarkDirty([]string{bin})
	m.rebuildDirty("test")

	m.mu.RLock()
	defer m.mu.RUnlock()
	if len(m.index.docs) != before {
		t.Fatalf("non-code .bin entered the corpus via dirty channel: docs %d -> %d", before, len(m.index.docs))
	}
}

func TestIssue4428DirtyAppendHonorsTermBudget(t *testing.T) {
	dir := t.TempDir()
	seed := "package p\n"
	for j := 0; j < 20; j++ {
		seed += "var seedvar" + itoa(j) + " int\n"
	}
	if err := os.WriteFile(filepath.Join(dir, "seed.go"), []byte(seed), 0644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GGCODE_CODE_INDEX_MAX_TERMS", "30")
	m := NewCodeIndexManager(dir)
	defer m.Stop()
	m.doBuild(context.Background())

	m.mu.RLock()
	before := len(m.index.docs)
	m.mu.RUnlock()

	extra := "package p\n"
	for j := 0; j < 40; j++ {
		extra += "var extravar" + itoa(j) + " int\n"
	}
	extraPath := filepath.Join(dir, "extra.go")
	if err := os.WriteFile(extraPath, []byte(extra), 0644); err != nil {
		t.Fatal(err)
	}
	m.MarkDirty([]string{extraPath})
	m.rebuildDirty("test")

	m.mu.RLock()
	defer m.mu.RUnlock()
	if len(m.index.docs) != before {
		t.Fatalf("append bypassed term budget: docs %d -> %d", before, len(m.index.docs))
	}

	if m.index == nil || len(m.index.docs) == 0 {
		t.Fatal("index lost its seed doc after budget skip")
	}
}

func TestIssue4428DirtyChannelStillIndexesCodeFiles(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.go"), []byte("package p\nvar first int\n"), 0644); err != nil {
		t.Fatal(err)
	}
	m := NewCodeIndexManager(dir)
	defer m.Stop()
	m.doBuild(context.Background())

	b := filepath.Join(dir, "b.go")
	if err := os.WriteFile(b, []byte("package p\nvar addedmarker int\n"), 0644); err != nil {
		t.Fatal(err)
	}
	m.MarkDirty([]string{b})
	deadline := time.Now().Add(5 * time.Second)
	for {
		m.mu.RLock()
		n := len(m.index.docs)
		m.mu.RUnlock()
		if n == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("dirty channel failed to index a legit .go file: docs=%d", n)
		}
		m.rebuildDirty("test")
		time.Sleep(10 * time.Millisecond)
	}

	results, err := m.Search("addedmarker", 5)
	found := false
	for _, r := range results {
		if strings.Contains(r.path, "b.go") {
			found = true
		}
	}
	if err == nil && !found {
		t.Fatalf("addedmarker not searchable: %+v (err=%v)", results, err)
	}
}

// ---- from zz_model_image_fit_test.go ----

// fitTestPNG encodes a w x h opaque PNG.
func fitTestPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := goimage.NewRGBA(goimage.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			img.Set(x, y, color.RGBA{uint8(x % 256), uint8(y % 256), 128, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// jpegDimsOf decodes the header of a base64 image body.
func jpegDimsOf(t *testing.T, b64 string) (string, int, int) {
	t.Helper()
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		t.Fatal(err)
	}
	cfg, format, err := goimage.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("DecodeConfig: %v", err)
	}
	return format, cfg.Width, cfg.Height
}

// The user-visible path: a wide PNG read through read_file reaches the model
// as JPEG with its long edge capped at image.ModelImageMaxEdge, while the
// file on disk keeps its original bytes.
func TestReadFileImageIsFittedForModel(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "wide.png")
	src := fitTestPNG(t, 1600, 400)
	if err := os.WriteFile(p, src, 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := ReadFile{WorkingDir: dir}.Execute(context.Background(), json.RawMessage(`{"path":"wide.png"}`))
	if err != nil || res.IsError {
		t.Fatalf("read_file: err=%v res=%+v", err, res)
	}
	if len(res.Images) != 1 {
		t.Fatalf("expected 1 image, got %d", len(res.Images))
	}
	got := res.Images[0]
	if got.MIME != "image/jpeg" || got.Width != 800 || got.Height != 200 {
		t.Fatalf("model-bound image = %s %dx%d, want image/jpeg 800x200", got.MIME, got.Width, got.Height)
	}
	if format, w, h := jpegDimsOf(t, got.Base64); format != "jpeg" || w != 800 || h != 200 {
		t.Fatalf("encoded body = %s %dx%d, want jpeg 800x200", format, w, h)
	}
	if onDisk, _ := os.ReadFile(p); !bytes.Equal(onDisk, src) {
		t.Fatal("the file on disk must keep its original bytes")
	}
}

func TestReadFileGIFPassesThroughUnchanged(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "anim.gif")
	var buf bytes.Buffer
	if err := gif.Encode(&buf, goimage.NewRGBA(goimage.Rect(0, 0, 40, 30)), nil); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := ReadFile{WorkingDir: dir}.Execute(context.Background(), json.RawMessage(`{"path":"anim.gif"}`))
	if err != nil || res.IsError {
		t.Fatalf("read_file: err=%v res=%+v", err, res)
	}
	if res.Images[0].MIME != "image/gif" || res.Images[0].Base64 != base64.StdEncoding.EncodeToString(buf.Bytes()) {
		t.Fatal("GIF must reach the model unchanged (animation would be lost)")
	}
}

// llm_call images are read from disk and attached the same way.
func TestLLMCallRealImageIsFittedForModel(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "wide.png"), fitTestPNG(t, 1000, 500), 0o644); err != nil {
		t.Fatal(err)
	}
	f := &fakeLLMProvider{name: "fake", replies: []string{"a cat"}}
	res, _ := LLMCallTool{Provider: f, WorkingDir: dir}.Execute(context.Background(),
		json.RawMessage(`{"prompt":"describe","image_paths":["wide.png"]}`))
	if res.IsError {
		t.Fatalf("err: %s", res.Content)
	}
	blocks := lastUserMsg(f).Content
	if len(blocks) != 2 || blocks[1].Type != "image" || blocks[1].ImageMIME != "image/jpeg" {
		t.Fatalf("expected text+jpeg image blocks, got %+v", blocks)
	}
	if format, w, h := jpegDimsOf(t, blocks[1].ImageData); format != "jpeg" || w != 800 || h != 400 {
		t.Fatalf("encoded body = %s %dx%d, want jpeg 800x400", format, w, h)
	}
}

// mobile observe screenshots (imageResult) reach the model fitted.
func TestMobileObserveImageResultIsFittedForModel(t *testing.T) {
	res := imageResult(fitTestPNG(t, 1600, 400), "png", 0, "desc")
	if res.Images[0].MIME != "image/jpeg" {
		t.Fatalf("MIME = %q, want image/jpeg", res.Images[0].MIME)
	}
	if format, w, h := jpegDimsOf(t, res.Images[0].Base64); format != "jpeg" || w != 800 || h != 200 {
		t.Fatalf("encoded body = %s %dx%d, want jpeg 800x200", format, w, h)
	}
}

// Observation shots carry coordinates in their pixel space, so they are
// marked NoFit for the tool-result choke point - the annotated copy too.
func TestObservationShotIsMarkedNoFit(t *testing.T) {
	src := fitTestJPEG(t, 1440, 900, 90)
	shot := shotFromImage(ggimage.Image{Data: src, MIME: ggimage.MIMEJPEG, Width: 1440, Height: 900}, "")
	if !shot.NoFit {
		t.Fatal("shotFromImage must mark observation shots NoFit")
	}
	annotated, err := annotateDesktopImage(shot, nil, desktopCaptureRect{X: 0, Y: 0, W: 1440, H: 900}, 1.0, "jpeg")
	if err != nil {
		t.Fatal(err)
	}
	if !annotated.NoFit || annotated.Width != 1440 || annotated.Height != 900 {
		t.Fatalf("annotated copy = NoFit=%v %dx%d, want NoFit=true 1440x900", annotated.NoFit, annotated.Width, annotated.Height)
	}
}

func fitTestJPEG(t *testing.T, w, h, quality int) []byte {
	t.Helper()
	img := goimage.NewRGBA(goimage.Rect(0, 0, w, h))
	for x := 0; x < w; x++ {
		for y := 0; y < h; y++ {
			img.Set(x, y, color.RGBA{uint8(x % 256), uint8(y % 256), 64, 255})
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: quality}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// ---- from zz_r484_stale_penalty_test.go ----

func TestR484_StaleThresholds(t *testing.T) {
	now := time.Now()
	idx := skillUsageIndex{
		"fresh":  {LastUsed: now.Add(-7 * 24 * time.Hour)},
		"stale":  {LastUsed: now.Add(-45 * 24 * time.Hour)},
		"zombie": {LastUsed: now.Add(-120 * 24 * time.Hour)},
		"zero":   {},
	}
	if stalePenalty(idx, "fresh", now) != 0 {
		t.Fatal("7-day-old skill is not stale")
	}
	if stalePenalty(idx, "stale", now) != 4 {
		t.Fatal("45-day-old skill must take the 30-day penalty")
	}
	if stalePenalty(idx, "zombie", now) != 8 {
		t.Fatal("120-day-old skill must take the deep-stale penalty")
	}
	if stalePenalty(idx, "zero", now) != 0 {
		t.Fatal("zero LastUsed record -> no penalty")
	}
	if stalePenalty(idx, "unknown", now) != 0 {
		t.Fatal("unknown skill -> no penalty")
	}
}

func writeSkillUsage(t *testing.T, dir string, entries map[string]time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, ".ggcode"), 0o755); err != nil {
		t.Fatal(err)
	}
	payload := map[string]skillUsageLite{}
	for name, ts := range entries {
		payload[name] = skillUsageLite{LastUsed: ts}
	}
	data := []byte("{")
	first := true
	for name, e := range payload {
		if !first {
			data = append(data, ',')
		}
		first = false
		data = append(data, `"`+name+`":{"last_used":"`+e.LastUsed.UTC().Format(time.RFC3339Nano)+`"}`...)
	}
	data = append(data, '}')
	if err := os.WriteFile(filepath.Join(dir, ".ggcode", "skill-usage.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestR484_NoUsageFileZeroImpact(t *testing.T) {
	dir := t.TempDir()
	idx := loadSkillUsageIndex(dir)
	if len(idx) != 0 {
		t.Fatalf("missing file must yield empty index, got %d", len(idx))
	}
	if stalePenalty(idx, "deploy-aws", time.Now()) != 0 {
		t.Fatal("no record -> no penalty (new skills must not be buried)")
	}
}

func TestR484_RankingDemotesStaleOverFresh(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	writeSkillUsage(t, dir, map[string]time.Time{
		"deploy-aws": now.Add(-120 * 24 * time.Hour),
		"deploy-gcp": now.Add(-1 * 24 * time.Hour),
	})
	skills := makeFakeSkills()
	tool := SkillTool{
		Skills:     skills,
		NameLister: skills,
		WorkingDir: dir,
	}
	matches := tool.collectSkillMatches(skills.SkillNames(), "deploy")
	if len(matches) < 2 {
		t.Fatalf("both deploy skills must match, got %d", len(matches))
	}
	var awsScore, gcpScore int
	for _, m := range matches {
		switch m.name {
		case "deploy-aws":
			awsScore = m.score
		case "deploy-gcp":
			gcpScore = m.score
		}
	}

	if awsScore >= gcpScore {
		t.Fatalf("stale deploy-aws (%d) must rank below fresh deploy-gcp (%d)", awsScore, gcpScore)
	}
	if awsScore < 1 {
		t.Fatal("demote never erases: strong lexical match must stay >= 1")
	}
}

func TestR484_CorruptUsageFileDegradesGracefully(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".ggcode"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".ggcode", "skill-usage.json"), []byte("not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	if idx := loadSkillUsageIndex(dir); len(idx) != 0 {
		t.Fatal("corrupt file must degrade to empty index (pure-lexical behavior)")
	}
}
