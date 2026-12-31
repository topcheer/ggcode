// escape regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package extract

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

// ---- from zz_1542c_test.go ----

func Test1542C_RTFInvalidHexOnlyConsumesEscape(t *testing.T) {

	got, err := Extract("t.rtf", []byte("{\\rtf1\\': x}"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Text, "x") {
		t.Fatalf("byte after an invalid hex escape must survive, got %q", got.Text)
	}
}

func Test1542C_SVGTextPathAndAnchorKept(t *testing.T) {
	src := `<svg xmlns="http://www.w3.org/2000/svg"><text><textPath href="#p">curved</textPath></text><a xlink:href="u">linktext</a></svg>`
	got, err := Extract("t.svg", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Text, "curved") {
		t.Fatalf("textPath text must be kept, got %q", got.Text)
	}
	if !strings.Contains(got.Text, "linktext") {
		t.Fatalf("anchor text must be kept, got %q", got.Text)
	}
}

// ---- from zz_issue2713_test.go ----

func buildPlusEPUB(t *testing.T, href, zipEntry string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	mustAdd := func(name, body string) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	mustAdd("mimetype", "application/epub+zip")
	mustAdd("META-INF/container.xml", `<?xml version="1.0"?>
<container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container">
  <rootfiles><rootfile full-path="OEBPS/content.opf" media-type="application/oebps-package+xml"/></rootfiles>
</container>`)
	mustAdd("OEBPS/content.opf", `<?xml version="1.0"?>
<package xmlns="http://www.idpf.org/2007/opf" version="2.0" unique-identifier="id">
  <manifest>
    <item id="c1" href="`+href+`" media-type="application/xhtml+xml"/>
  </manifest>
  <spine><itemref idref="c1"/></spine>
</package>`)
	mustAdd(zipEntry, `<html><body><p>C plus plus chapter body.</p></body></html>`)
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	return buf.Bytes()
}

func TestIssue2713LiteralPlusHrefExtracts(t *testing.T) {
	data := buildPlusEPUB(t, "C++_basics.xhtml", "OEBPS/C++_basics.xhtml")
	result, err := Extract("book.epub", data)
	if err != nil {
		t.Fatalf("Extract epub: %v", err)
	}
	if result.Pages == 0 {
		t.Fatalf("Pages = 0 - '+' href chapter silently lost")
	}
	if !strings.Contains(result.Text, "C plus plus chapter body") {
		t.Fatalf("text missing chapter content, got %q", result.Text)
	}
}

func TestIssue2713PercentEscapeStillDecodes(t *testing.T) {
	data := buildPlusEPUB(t, "C%2B%2B_basics.xhtml", "OEBPS/C++_basics.xhtml")
	result, err := Extract("book.epub", data)
	if err != nil {
		t.Fatalf("Extract epub: %v", err)
	}
	if !strings.Contains(result.Text, "C plus plus chapter body") {
		t.Fatalf("percent-escaped href failed to decode to the literal entry, got %q", result.Text)
	}
}
