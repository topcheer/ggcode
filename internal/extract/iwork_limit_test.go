package extract

import (
	"archive/zip"
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func buildIworkZip(t *testing.T, parts int, partSize int) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	entry := "<text:p>" + strings.Repeat("A", partSize) + "</text:p>"
	for i := 0; i < parts; i++ {
		w, err := zw.Create(fmt.Sprintf("part%d/Index/Document.xml", i))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(entry)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// Every .xml part is decompressed and appended; the sum was unbounded, so a
// small archive of highly compressible parts expanded into memory (zip bomb).
func TestIworkExtractorRejectsZipBombByTotalSize(t *testing.T) {
	// 7 parts of ~9.5MB: each under the per-part 10MB read limit, together
	// past the 64MB archive limit.
	data := buildIworkZip(t, 7, 9*1024*1024+512*1024)
	res, err := (&iworkExtractor{subFormat: "pages"}).Extract(data)
	if err == nil {
		t.Fatalf("zip bomb accepted: %d chars of text extracted", len(res.Text))
	}
	if !strings.Contains(err.Error(), "extraction limit") {
		t.Fatalf("expected the archive extraction-limit error, got: %v", err)
	}
}

func TestIworkExtractorRejectsTooManyParts(t *testing.T) {
	data := buildIworkZip(t, iworkMaxXMLParts+1, 64)
	_, err := (&iworkExtractor{subFormat: "numbers"}).Extract(data)
	if err == nil || !strings.Contains(err.Error(), "extraction limit") {
		t.Fatalf("expected the part-count limit error, got: %v", err)
	}
}

func TestIworkExtractorStillExtractsNormalArchive(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for i, text := range []string{"<text:p>hello</text:p>", "<text:p>world</text:p>"} {
		w, _ := zw.Create(fmt.Sprintf("part%d/Index/Document.xml", i))
		_, _ = w.Write([]byte(text))
	}
	// non-xml parts and directories are ignored
	_, _ = zw.Create("Index/Document.iwa")
	_, _ = zw.Create("Data/")
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	res, err := (&iworkExtractor{subFormat: "pages"}).Extract(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != "hello\n\nworld" {
		t.Fatalf("unexpected text: %q", res.Text)
	}
}
