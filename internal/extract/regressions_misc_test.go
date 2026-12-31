// misc regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package extract

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"strings"
	"testing"
)

// ---- from zz_1542d_test.go ----

func Test1542D_UnparseableUDoesNotArmSubstituteDrops(t *testing.T) {

	res := rtfExtract(t, `{\rtf1\u99999999999 end}`)
	if !strings.Contains(res.Text, "end") {
		t.Fatalf("text after unparseable \\uN lost: %q", res.Text)
	}
}

func Test1542D_NarrowGateKnownTradeOff(t *testing.T) {
	res := rtfExtract(t, `{\rtf1\u233 ?x}`)

	if !strings.Contains(res.Text, "é") || !strings.Contains(res.Text, "x") {
		t.Fatalf("expected é+x, got %q", res.Text)
	}
	if strings.Contains(res.Text, "?") {
		t.Fatalf("substitute '?' should be dropped, got %q", res.Text)
	}
}

// ---- from zz_epub_builder_test.go ----

func buildMinimalEPUB(t *testing.T, overrides map[string]string) []byte {
	t.Helper()
	defaultFiles := map[string]string{
		"mimetype": "application/epub+zip",
		"META-INF/container.xml": `<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>
</container>`,
		"OEBPS/content.opf": `<?xml version="1.0"?>
<package xmlns="http://www.idpf.org/2007/opf" version="2.0" unique-identifier="id">
  <manifest><item id="c1" href="chap1.xhtml" media-type="application/xhtml+xml"/></manifest>
  <spine><itemref idref="c1"/></spine>
</package>`,
		"OEBPS/chap1.xhtml": `<html><body><p>chapter</p></body></html>`,
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range defaultFiles {
		if override, ok := overrides[name]; ok {
			if override == "" {
				continue
			}
			body = override
		}
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	for name, body := range overrides {
		if _, isDefault := defaultFiles[name]; !isDefault {
			w, err := zw.Create(name)
			if err != nil {
				t.Fatalf("create %s: %v", name, err)
			}
			if _, err := w.Write([]byte(body)); err != nil {
				t.Fatalf("write %s: %v", name, err)
			}
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

// ---- from zz_issue1205_test.go ----

func TestIssue1205_UnsupportedNestedFormats_Marked(t *testing.T) {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)

	f1, _ := w.Create("readme.txt")
	f1.Write([]byte("Hello from readme"))

	f2, _ := w.Create("inner.zip")
	var innerBuf bytes.Buffer
	innerW := zip.NewWriter(&innerBuf)
	if3, _ := innerW.Create("inner.txt")
	if3.Write([]byte("nested content"))
	innerW.Close()
	f2.Write(innerBuf.Bytes())

	f3, _ := w.Create("archive.tar.xz")
	f3.Write(bytes.Repeat([]byte{0xaa, 0x55}, 100))

	f4, _ := w.Create("data.rar")
	f4.Write(bytes.Repeat([]byte{0xff, 0x00}, 100))

	f5, _ := w.Create("backup.7z")
	f5.Write(bytes.Repeat([]byte{0x12, 0x34}, 100))

	w.Close()

	res, err := Extract("outer.zip", buf.Bytes())
	if err != nil {
		t.Fatalf("archive extract: %v", err)
	}

	if !strings.Contains(res.Text, "archive.tar.xz") {
		t.Fatalf(".tar.xz entry must be listed, got %q", res.Text)
	}
	if !strings.Contains(res.Text, "[Unsupported nested archive format: .tar.xz]") {
		t.Fatalf(".tar.xz must have unsupported-format marker, got %q", res.Text)
	}

	if !strings.Contains(res.Text, "data.rar") {
		t.Fatalf(".rar entry must be listed, got %q", res.Text)
	}
	if !strings.Contains(res.Text, "[Unsupported nested archive format: .rar]") {
		t.Fatalf(".rar must have unsupported-format marker, got %q", res.Text)
	}

	if !strings.Contains(res.Text, "backup.7z") {
		t.Fatalf(".7z entry must be listed, got %q", res.Text)
	}
	if !strings.Contains(res.Text, "[Unsupported nested archive format: .7z]") {
		t.Fatalf(".7z must have unsupported-format marker, got %q", res.Text)
	}

	if !strings.Contains(res.Text, "inner.zip") {
		t.Fatalf("valid nested zip must be listed, got %q", res.Text)
	}
	if !strings.Contains(res.Text, "nested content") {
		t.Fatalf("valid nested zip content must be extracted, got %q", res.Text)
	}
}

func TestIssue1205_CorruptNestedZip_Marked(t *testing.T) {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)

	f1, _ := w.Create("readme.txt")
	f1.Write([]byte("Hello from readme"))

	f2, _ := w.Create("corrupt.zip")

	f2.Write([]byte{0x50, 0x4b, 0x03, 0x04})
	f2.Write(bytes.Repeat([]byte{0xff, 0xff, 0xff, 0xff}, 100))

	w.Close()

	res, err := Extract("outer.zip", buf.Bytes())
	if err != nil {
		t.Fatalf("archive extract: %v", err)
	}

	if !strings.Contains(res.Text, "corrupt.zip") {
		t.Fatalf("corrupt zip entry must be listed, got %q", res.Text)
	}
	if !strings.Contains(res.Text, "[Extraction failed:") {
		t.Fatalf("corrupt zip must have extraction-failed marker, got %q", res.Text)
	}
}

func TestIssue1205_MaxDepth_Unmarked(t *testing.T) {

	var buf bytes.Buffer
	w := zip.NewWriter(&buf)

	f, _ := w.Create("level1.tar.gz")
	f.Write([]byte("fake tar.gz data"))

	w.Close()

	res, err := Extract("test.zip", buf.Bytes())
	if err != nil {
		t.Fatalf("archive extract: %v", err)
	}

	if strings.Contains(res.Text, "depth") {
		t.Fatalf("depth guard must be silent, got %q", res.Text)
	}
}

// ---- from zz_issue2732_test.go ----

func TestIssue2732TruncatedContainerReportsParseError(t *testing.T) {
	epub := buildMinimalEPUB(t, map[string]string{
		"META-INF/container.xml": `<?xml version="1.0"?><container version="1.0"><rootfiles><ro`,
	})
	_, err := Extract("book.epub", epub)
	if err == nil {
		t.Fatalf("expected error, got nil")
	}
	if !strings.Contains(err.Error(), "container.xml") || !strings.Contains(err.Error(), "XML") {
		t.Fatalf("misleading error masks parse failure: %q", err.Error())
	}
}

func TestIssue2732CorruptOPFReportsParseError(t *testing.T) {
	epub := buildMinimalEPUB(t, map[string]string{
		"OEBPS/content.opf": `<?xml version="1.0"?>
<package xmlns="http://www.idpf.org/2007/opf" version="2.0">
  <manifest><item id="c1" href="chap1.xhtml" media-type="application/xhtml+xml"/><broken
  <spine><itemref idref="c1"/></spine>
</package>`,
		"OEBPS/chap1.xhtml": `<html><body><p>body</p></body></html>`,
	})
	_, err := Extract("book.epub", epub)
	if err == nil {
		t.Fatalf("expected error, got nil")
	}
	if strings.Contains(err.Error(), "empty spine") {
		t.Fatalf("misleading empty-spine verdict masks OPF parse failure: %q", err.Error())
	}
	if !strings.Contains(err.Error(), "XML") && !strings.Contains(err.Error(), "parse") {
		t.Fatalf("error lacks parse context: %q", err.Error())
	}
}

// ---- from zz_issue692_test.go ----

func buildOversizedTarGz(t *testing.T, totalBytes int64) []byte {
	t.Helper()
	var compressed bytes.Buffer
	gzw := gzip.NewWriter(&compressed)
	tw := tar.NewWriter(gzw)
	const nEntries = 3
	entrySize := (totalBytes + nEntries - 1) / nEntries
	chunk := make([]byte, 1024*1024)
	for entry := 0; entry < nEntries; entry++ {
		if err := tw.WriteHeader(&tar.Header{
			Name: "blob" + strings.Repeat("z", 20) + string(rune('a'+entry%26)),
			Mode: 0644, Size: entrySize,
		}); err != nil {
			t.Fatal(err)
		}
		var remaining = entrySize
		for remaining > 0 {
			n := remaining
			if n > int64(len(chunk)) {
				n = int64(len(chunk))
			}
			if _, err := tw.Write(chunk[:n]); err != nil {
				t.Fatal(err)
			}
			remaining -= n
		}
	}
	tw.Close()
	gzw.Close()
	return compressed.Bytes()
}

func TestIssue692_SizeLimitHit_NotLabeledCorrupt(t *testing.T) {

	if testing.Short() {
		t.Skip("streams 205MB through gzip")
	}
	data := buildOversizedTarGz(t, maxTarDecompressSize+5*1024*1024)

	res, err := Extract("big.tar.gz", data)
	if err != nil {
		t.Fatalf("healthy oversized tar.gz must yield a partial listing, not an error: %v", err)
	}
	if strings.Contains(res.Text, "Corrupt archive") {
		t.Fatalf("size-limit hit must not be mislabeled as corruption (#692): %q", firstLine(res.Text, 1))
	}
	if !strings.Contains(res.Text, "Truncated: archive exceeds extraction limits") &&
		!strings.Contains(res.Text, "[Showing first ") {
		t.Fatalf("size-limit hit must surface a truncation marker: %q", firstLine(res.Text, 1))
	}
}

func TestIssue692_CorruptGz_StillLabeledCorrupt(t *testing.T) {

	data := buildOversizedTarGz(t, 64*1024)

	mid := len(data) / 2
	for i := mid; i < mid+64 && i < len(data); i++ {
		data[i] ^= 0xff
	}

	res, err := Extract("broken.tar.gz", data)
	if err != nil {
		t.Fatalf("corrupt tar.gz must yield a partial listing, not an error: %v", err)
	}
	if strings.Contains(res.Text, "exceeds extraction limits") {
		t.Fatalf("corruption must not be mislabeled as a size limit: %q", firstLine(res.Text, 1))
	}
}

func TestIssue692_ListTarFromReader_LimitHitAttributesTruncated(t *testing.T) {

	if testing.Short() {
		t.Skip("streams 200MB through the reader")
	}
	data := buildOversizedTarGz(t, maxTarDecompressSize+1024*1024)

	_, total, truncated, corrupt, err := listTarGz(data)
	if err != nil {
		t.Fatalf("listTarGz: %v", err)
	}
	if corrupt {
		t.Fatal("healthy oversized stream must not be marked corrupt")
	}
	if !truncated {
		t.Fatalf("size-limit hit must set truncated (total=%d)", total)
	}
}

func TestIssue692_PlainTar_NoCapStillWorks(t *testing.T) {

	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for i := 0; i < 3; i++ {
		if err := tw.WriteHeader(&tar.Header{Name: "f" + string(rune('a'+i)) + ".txt", Mode: 0644, Size: 5}); err != nil {
			t.Fatal(err)
		}
		tw.Write([]byte("hello"))
	}
	tw.Close()

	files, total, truncated, corrupt, err := listTar(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if truncated || corrupt {
		t.Fatalf("clean small tar must be unmarked: truncated=%v corrupt=%v", truncated, corrupt)
	}
	if len(files) != 3 || total != 3 {
		t.Fatalf("expected 3 files / total 3, got %d/%d", len(files), total)
	}
}
