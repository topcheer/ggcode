// entry regression pins, consolidated from the per-issue test files named in
// the section headers below. Issue numbers in comments are load-bearing.
package extract

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

// ---- from zz_issue1539_test.go ----

func TestTarUnreadableEntryMarked(t *testing.T) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	good := "good content"
	if err := tw.WriteHeader(&tar.Header{Name: "good.txt", Mode: 0o644, Size: int64(len(good))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte(good)); err != nil {
		t.Fatal(err)
	}

	if err := tw.WriteHeader(&tar.Header{Name: "bad.txt", Mode: 0o644, Size: 100}); err != nil {
		t.Fatal(err)
	}
	afterBadBodyStart := buf.Len()
	if _, err := tw.Write(bytes.Repeat([]byte("b"), 100)); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()[:afterBadBodyStart+10]

	result, err := Extract("x.tar", data)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(result.Text, "good.txt") || !strings.Contains(result.Text, good) {
		t.Fatalf("intact entry must extract normally; got %q", tailOf(result.Text, 120))
	}
	if !strings.Contains(result.Text, "bad.txt") {
		t.Fatalf("unreadable entry must stay in the inventory (name visible); got %q", tailOf(result.Text, 120))
	}
	if !strings.Contains(result.Text, "[unreadable:") {
		t.Fatalf("unreadable entry must carry a marker; got %q", tailOf(result.Text, 120))
	}
}

// ---- from zz_issue547_test.go ----

func TestIssue547_EpubParentDirHrefExtractsText(t *testing.T) {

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
    <item id="c1" href="../text/chap1.xhtml" media-type="application/xhtml+xml"/>
  </manifest>
  <spine><itemref idref="c1"/></spine>
</package>`)
	mustAdd("text/chap1.xhtml", `<html><body><p>Chapter One, the sharp bruiser.</p></body></html>`)

	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}

	result, err := Extract("book.epub", buf.Bytes())
	if err != nil {
		t.Fatalf("Extract epub: %v", err)
	}
	if result.Pages == 0 {
		t.Errorf("Pages = 0, want >= 1 — ../ href failed to resolve, chapter silently skipped")
	}
	if !strings.Contains(result.Text, "Chapter One") {
		t.Errorf("text missing chapter content, got %q", result.Text)
	}
}

func TestIssue547_ResolvePathNormalization(t *testing.T) {
	cases := []struct{ base, rel, want string }{
		{"OEBPS/", "../text/chap1.xhtml", "text/chap1.xhtml"},
		{"OEBPS/", "chap1.xhtml", "OEBPS/chap1.xhtml"},
		{"", "chap1.xhtml", "chap1.xhtml"},
		{"OEBPS/", "/abs.xhtml", "abs.xhtml"},
		{"OEBPS/", "./chap1.xhtml", "OEBPS/chap1.xhtml"},
	}
	for _, tc := range cases {
		if got := resolvePath(tc.base, tc.rel); got != tc.want {
			t.Errorf("resolvePath(%q, %q) = %q, want %q", tc.base, tc.rel, got, tc.want)
		}
	}
}

func TestIssue547_RtfHexEscapeValidUTF8(t *testing.T) {

	src := `{\rtf1\ansi\ansicpg1252 caf\'e9}`
	result, err := Extract("doc.rtf", []byte(src))
	if err != nil {
		t.Fatalf("Extract rtf: %v", err)
	}
	if !utf8.ValidString(result.Text) {
		t.Errorf("output is invalid UTF-8: %q", result.Text)
	}
	if !strings.Contains(result.Text, "caf\u00e9") {
		t.Errorf("want \"caf\u00e9\" (e9 -> U+00E9), got %q", result.Text)
	}
}

func TestIssue547_RtfHexEscapeDefaultCodePage(t *testing.T) {

	src := `{\rtf1\ansi r\'e9sum\'e9}`
	result, err := Extract("doc.rtf", []byte(src))
	if err != nil {
		t.Fatalf("Extract rtf: %v", err)
	}
	if !strings.Contains(result.Text, "r\u00e9sum\u00e9") {
		t.Errorf("want \"r\u00e9sum\u00e9\" with 1252 default, got %q", result.Text)
	}
	if !utf8.ValidString(result.Text) {
		t.Errorf("output is invalid UTF-8: %q", result.Text)
	}
}

func TestIssue547_RtfHexEscapeRespectsAnsicpg1251(t *testing.T) {

	src := `{\rtf1\ansi\ansicpg1251 \'e9}`
	result, err := Extract("doc.rtf", []byte(src))
	if err != nil {
		t.Fatalf("Extract rtf: %v", err)
	}
	if !strings.Contains(result.Text, "\u0439") {
		t.Errorf("cp1251 e9 should decode to U+0439 (й), got %q", result.Text)
	}
}

func TestIssue547_RtfUnicodeEscapeUnchanged(t *testing.T) {

	src := `{\rtf1\ansi caf\u233}`
	result, err := Extract("doc.rtf", []byte(src))
	if err != nil {
		t.Fatalf("Extract rtf: %v", err)
	}
	if !strings.Contains(result.Text, "caf\u00e9") {
		t.Errorf("want \"caf\u00e9\" via \\uN, got %q", result.Text)
	}
}

func TestIssue547_ArchiveEntryTruncationKeepsRuneBoundary(t *testing.T) {

	fill := strings.Repeat("汉", 400000)
	contentXML := "<t>" + fill + "</t>"

	var odt bytes.Buffer
	izw := zip.NewWriter(&odt)
	w, err := izw.Create("content.xml")
	if err != nil {
		t.Fatalf("create content.xml: %v", err)
	}
	if _, err := w.Write([]byte(contentXML)); err != nil {
		t.Fatalf("write content.xml: %v", err)
	}
	if err := izw.Close(); err != nil {
		t.Fatalf("close odt zip: %v", err)
	}
	if odt.Len() > maxArchiveEntrySize {
		t.Fatalf("test setup: odt payload (%d bytes) must stay under the entry data cap", odt.Len())
	}

	var outer bytes.Buffer
	ozw := zip.NewWriter(&outer)
	ow, err := ozw.Create("doc.odt")
	if err != nil {
		t.Fatalf("create doc.odt: %v", err)
	}
	if _, err := ow.Write(odt.Bytes()); err != nil {
		t.Fatalf("write doc.odt: %v", err)
	}
	if err := ozw.Close(); err != nil {
		t.Fatalf("close outer zip: %v", err)
	}

	result, err := Extract("bundle.zip", outer.Bytes())
	if err != nil {
		t.Fatalf("Extract zip: %v", err)
	}
	if !strings.Contains(result.Text, "(truncated)") {
		t.Fatalf("expected truncation to fire (text len %d), tail %q", len(result.Text), tailOf(result.Text, 60))
	}
	if !utf8.ValidString(result.Text) {

		bad := -1
		for i, r := range result.Text {
			if r == utf8.RuneError {
				bad = i
				break
			}
		}
		t.Errorf("extracted text contains invalid UTF-8 near byte %d (mid-rune truncation)", bad)
	}
}

func TestIssue547_TarXzNotRegistered(t *testing.T) {
	if IsDocumentFile("archive.tar.xz") {
		t.Error("IsDocumentFile(.tar.xz) = true, want false — extractor cannot decode xz, registration contradicted IsDocumentFile")
	}
	if defaultRegistry.Get(".tar.xz") != nil {
		t.Error("registry still contains .tar.xz extractor")
	}

	if _, err := Extract("archive.tar.xz", []byte("stub")); err == nil {
		t.Error("Extract(.tar.xz) should return unsupported-format error")
	}
}

// ---- from zz_issue566_test.go ----

func TestIssue566_ZipEntryReadBudget(t *testing.T) {

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("big.txt")
	if err != nil {
		t.Fatal(err)
	}
	chunk := []byte(strings.Repeat("a", 4096))
	for i := 0; i < 128; i++ {
		if _, err := w.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}

	files, err := listZip(buf.Bytes())
	if err != nil {
		t.Fatalf("listZip: %v", err)
	}
	if len(files) != 1 {
		t.Fatalf("files = %d, want 1", len(files))
	}
	if len(files[0].data) > maxZipEntryRead+1 {
		t.Errorf("plain entry buffered %d bytes, budget is %d", len(files[0].data), maxZipEntryRead)
	}
}

func TestIssue566_ZipStructuredEntryFullRead(t *testing.T) {

	var inner bytes.Buffer
	izw := zip.NewWriter(&inner)
	iw, _ := izw.Create("note.txt")
	iw.Write([]byte("nested hello"))
	izw.Close()

	var outer bytes.Buffer
	ozw := zip.NewWriter(&outer)
	ow, _ := ozw.Create("inner.zip")
	ow.Write(inner.Bytes())
	if f, _ := ozw.Create("plain.txt"); true {
		f.Write([]byte("plain text entry"))
	}
	ozw.Close()

	files, err := listZip(outer.Bytes())
	if err != nil {
		t.Fatalf("listZip: %v", err)
	}
	var nested *archiveFile
	for i := range files {
		if files[i].name == "inner.zip" {
			nested = &files[i]
		}
	}
	if nested == nil {
		t.Fatal("nested zip entry missing from listing")
	}
	if len(nested.data) != inner.Len() {
		t.Errorf("nested entry buffered %d bytes, want full %d", len(nested.data), inner.Len())
	}

	result, err := Extract("test.zip", outer.Bytes())
	if err != nil {
		t.Fatalf("Extract zip: %v", err)
	}
	if !strings.Contains(result.Text, "nested hello") {
		t.Errorf("nested zip content lost; text=%q", result.Text)
	}
}

func TestIssue566_ZipCumulativeBudget(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a larger zip")
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	big := bytes.Repeat([]byte("z"), 512*1024)
	for i := 0; i < 200; i++ {
		name := "doc" + string(rune('a'+i%26)) + string(rune('0'+i/26)) + ".epub"
		w, _ := zw.Create(name)
		w.Write(big)
	}
	zw.Close()

	var total int64
	r, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	files, err := listZip(buf.Bytes())
	if err != nil {
		t.Fatalf("listZip: %v", err)
	}
	for _, f := range files {
		total += int64(len(f.data))
	}

	if total > maxZipTotalRead+maxArchiveEntrySize {
		t.Errorf("cumulative buffered %d bytes exceeds budget %d", total, maxZipTotalRead)
	}
	_ = r
}

func rtfExtract(t *testing.T, src string) TextResult {
	t.Helper()
	res, err := Extract("test.rtf", []byte(src))
	if err != nil {
		t.Fatalf("rtf extract: %v", err)
	}
	return res
}

func TestIssue566_RTF_SkipsFontTable(t *testing.T) {
	res := rtfExtract(t, `{\rtf1\ansi{\fonttbl{\f0 Arial;}{\f1 Symbol;}}\f0\fs24 Real body text}`)
	if strings.Contains(res.Text, "Arial") || strings.Contains(res.Text, "Symbol") {
		t.Errorf("font table leaked into body: %q", res.Text)
	}
	if !strings.Contains(res.Text, "Real body text") {
		t.Errorf("body text lost: %q", res.Text)
	}
}

func TestIssue566_RTF_SkipsColorTableAndInfo(t *testing.T) {
	res := rtfExtract(t, `{\rtf1{\colortbl;\red255\green0\blue0;}{\info{\author John Doe;\company Acme}}Hello document}`)
	for _, leak := range []string{"red255", "John Doe", "Acme"} {
		if strings.Contains(res.Text, leak) {
			t.Errorf("destination content %q leaked: %q", leak, res.Text)
		}
	}
	if !strings.Contains(res.Text, "Hello document") {
		t.Errorf("body text lost: %q", res.Text)
	}
}

func TestIssue566_RTF_BinarySkipped(t *testing.T) {

	res := rtfExtract(t, `{\rtf1 before \bin4`+"\x00\x01\xFF\x10"+` after}`)
	if strings.Contains(res.Text, "\x00") || strings.Contains(res.Text, "\xFF\x10") {
		t.Errorf("binary leaked into text: %q", res.Text)
	}
	if !strings.Contains(res.Text, "before") || !strings.Contains(res.Text, "after") {
		t.Errorf("text around \\bin lost: %q", res.Text)
	}
}

func TestIssue566_RTF_SurrogatePair(t *testing.T) {

	res := rtfExtract(t, `{\rtf1 grin \u55357\u56832!}`)
	if !strings.Contains(res.Text, "\U0001F600") {
		t.Errorf("surrogate pair not combined: %q", res.Text)
	}
	if strings.Count(res.Text, "\uFFFD") != 0 {
		t.Errorf("replacement chars in output: %q", res.Text)
	}
}

func TestIssue566_RTF_UCFallbackSubstituteDropped(t *testing.T) {

	res := rtfExtract(t, `{\rtf1 \uc1\u233 ?est}`)
	if !strings.Contains(res.Text, "\u00E9est") {
		t.Errorf("expected 'éest', got %q", res.Text)
	}
	if strings.Contains(res.Text, "?est") {
		t.Errorf("substitute '?' leaked after \\uN: %q", res.Text)
	}
}

func TestIssue566_RTF_UCFallbackHexDropped(t *testing.T) {

	res := rtfExtract(t, "{\\rtf1 \\uc2\\u233 \\'e9\\'e9end}")
	if !strings.Contains(res.Text, "\u00E9end") {
		t.Errorf("expected 'éend', got %q", res.Text)
	}
	if strings.Count(res.Text, "\u00E9") != 1 {
		t.Errorf("fallback bytes duplicated: %q", res.Text)
	}
}

func TestIssue566_RTF_UnpairedSurrogateFlushed(t *testing.T) {

	res := rtfExtract(t, `{\rtf1 \u55357 end}`)
	if strings.Count(res.Text, "\uFFFD") != 1 {
		t.Errorf("unpaired surrogate should yield exactly one U+FFFD, got %q", res.Text)
	}
	if !strings.Contains(res.Text, "end") {
		t.Errorf("text after unpaired surrogate lost: %q", res.Text)
	}
}

func buildEPUB(t *testing.T, spineHrefMode string, entryName string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	mustAdd := func(name, content string) {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	mustAdd("mimetype", "application/epub+zip")
	mustAdd("META-INF/container.xml", `<?xml version="1.0"?><container><rootfiles><rootfile full-path="OEBPS/content.opf"/></rootfiles></container>`)
	href := "chapter1.xhtml"
	if spineHrefMode == "backslash" {
		href = `text\chapter1.xhtml`
	}
	mustAdd("OEBPS/content.opf", `<?xml version="1.0"?><package xmlns="http://www.idpf.org/2007/opf" version="2.0"><manifest><item id="c1" href="`+href+`" media-type="application/xhtml+xml"/></manifest><spine><itemref idref="c1"/></spine></package>`)
	mustAdd(entryName, `<html><body><p>chapter text here</p></body></html>`)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestIssue566_EPUBBackslashSpineIsError(t *testing.T) {

	data := buildEPUB(t, "backslash", "OEBPS/text/chapter1.xhtml")
	_, err := Extract("book.epub", data)
	if err == nil {
		t.Fatal("backslash-spine EPUB must return an error, not empty success")
	}
	if !strings.Contains(err.Error(), "spine") {
		t.Errorf("error should mention the spine: %v", err)
	}
}

func TestIssue566_EPUBGoodSpineStillWorks(t *testing.T) {
	data := buildEPUB(t, "normal", "OEBPS/chapter1.xhtml")
	res, err := Extract("book.epub", data)
	if err != nil {
		t.Fatalf("good EPUB failed: %v", err)
	}
	if !strings.Contains(res.Text, "chapter text here") {
		t.Errorf("text missing: %q", res.Text)
	}
	if res.Pages != 1 {
		t.Errorf("chapters = %d, want 1", res.Pages)
	}
}

func TestIssue566_EPUBEmptySpineIsError(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("mimetype")
	w.Write([]byte("application/epub+zip"))
	w, _ = zw.Create("META-INF/container.xml")
	w.Write([]byte(`<?xml version="1.0"?><container><rootfiles><rootfile full-path="content.opf"/></rootfiles></container>`))
	w, _ = zw.Create("content.opf")
	w.Write([]byte(`<?xml version="1.0"?><package><manifest></manifest><spine></spine></package>`))
	zw.Close()

	_, err := Extract("empty.epub", buf.Bytes())
	if err == nil {
		t.Fatal("empty-spine EPUB must return an error")
	}
}

func TestIssue566_IWorkIWAOnlyIsError(t *testing.T) {

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("Index.zip.iwa")
	w.Write([]byte{0x00, 0x01, 0x02, 0xFF})
	w, _ = zw.Create("Metadata/Properties.plist")
	w.Write([]byte("bplist00"))
	zw.Close()

	_, err := Extract("doc.pages", buf.Bytes())
	if err == nil {
		t.Fatal(".iwa-only iWork archive must return an error, not empty success")
	}
	if !strings.Contains(err.Error(), "iwa") && !strings.Contains(err.Error(), "xml") {
		t.Errorf("error should explain the unsupported .iwa content: %v", err)
	}
}

func TestIssue566_ODTPageCountFromBreaks(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, err := zw.Create("content.xml")
	if err != nil {
		t.Fatal(err)
	}

	content := `<?xml version="1.0"?><office:document-content><office:body><office:text>` +
		`<text:p>page one</text:p><text:p><style:style/></text:p>` +
		`<text:p><text:page-break/>page two</text:p>` +
		`<text:p><text:page-break/>page three</text:p>` +
		`</office:text></office:body></office:document-content>`
	w.Write([]byte(content))
	zw.Close()

	res, err := Extract("doc.odt", buf.Bytes())
	if err != nil {
		t.Fatalf("ODT extract: %v", err)
	}
	if res.Pages != 3 {
		t.Errorf("pages = %d, want 3 (text=%q)", res.Pages, res.Text)
	}
	if !strings.Contains(res.Text, "page three") {
		t.Errorf("text missing page three: %q", res.Text)
	}
}

// ---- from zz_issue682_test.go ----

func buildTar(t *testing.T, entries [][2]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range entries {
		if err := tw.WriteHeader(&tar.Header{
			Name: e[0], Mode: 0o644, Size: int64(len(e[1])),
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(e[1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestZZ682_TarEntryCapMarksTruncation(t *testing.T) {
	var entries [][2]string
	for i := 0; i < 520; i++ {
		entries = append(entries, [2]string{fmt.Sprintf("f%03d.txt", i), "x"})
	}
	e := &archiveExtractor{subFormat: "tar"}
	res, err := e.Extract(buildTar(t, entries))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, "[Showing first 500 of 520 files]") {
		t.Errorf("missing truncation marker; head: %q", firstLine(res.Text, 3))
	}
	if !strings.Contains(res.Text, "[Archive: tar format, 500 files]") {
		t.Errorf("header should report 500 listed files: %q", firstLine(res.Text, 1))
	}

}

func TestZZ682_TarGzEntryCapMarksTruncation(t *testing.T) {
	var entries [][2]string
	for i := 0; i < 505; i++ {
		entries = append(entries, [2]string{fmt.Sprintf("f%03d.txt", i), "x"})
	}
	var gzBuf bytes.Buffer
	zw := gzip.NewWriter(&gzBuf)
	tw := tar.NewWriter(zw)
	for _, e := range entries {
		if err := tw.WriteHeader(&tar.Header{Name: e[0], Mode: 0o644, Size: int64(len(e[1]))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(e[1])); err != nil {
			t.Fatal(err)
		}
	}
	tw.Close()
	zw.Close()

	e := &archiveExtractor{subFormat: "tar.gz"}
	res, err := e.Extract(gzBuf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, "[Showing first 500 of 505 files]") {
		t.Errorf("tar.gz missing truncation marker; head: %q", firstLine(res.Text, 3))
	}
}

func TestZZ682_TarNoFalseTruncationMarker(t *testing.T) {
	e := &archiveExtractor{subFormat: "tar"}
	res, err := e.Extract(buildTar(t, [][2]string{{"a.txt", "hello"}, {"b.txt", "world"}}))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(res.Text, "[Showing first") || strings.Contains(res.Text, "[Truncated") {
		t.Errorf("false truncation marker on complete archive: %q", firstLine(res.Text, 3))
	}
	if !strings.Contains(res.Text, "[Archive: tar format, 2 files]") {
		t.Errorf("header should report 2 files: %q", firstLine(res.Text, 1))
	}
}

func TestZZ682_SVGDecodeErrorPropagates(t *testing.T) {
	bad := `<svg xmlns="http://www.w3.org/2000/svg"><text>good part</text> bad &entity <text>more</text></svg>`
	res, err := Extract("t.svg", []byte(bad))
	if err != nil {
		t.Fatalf("#686: decode errors must yield flagged partial text, not a hard error: %v", err)
	}
	if !strings.Contains(res.Text, "good part") {
		t.Errorf("partial text before the decode error must be kept: %q", res.Text)
	}
	if !strings.Contains(res.Text, "SVG decode error") {
		t.Errorf("partial text must be explicitly flagged, not silent success: %q", res.Text)
	}
}

func TestZZ682_SVGScriptStyleExcluded(t *testing.T) {
	svg := `<svg xmlns="http://www.w3.org/2000/svg">` +
		`<script>alert("evil()");</script>` +
		`<style>.a { fill: red; }</style>` +
		`<text>Hello SVG</text><title>Doc Title</title></svg>`
	res, err := Extract("t.svg", []byte(svg))
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"alert", "evil", "fill", "red"} {
		if strings.Contains(res.Text, leak) {
			t.Errorf("script/style content leaked into text: %q", res.Text)
		}
	}
	if !strings.Contains(res.Text, "Hello SVG") || !strings.Contains(res.Text, "Doc Title") {
		t.Errorf("expected visible text preserved, got: %q", res.Text)
	}
}

func TestZZ682_SVGAriaLabelStillWorks(t *testing.T) {
	svg := `<svg xmlns="http://www.w3.org/2000/svg"><text aria-label="labeled">x</text></svg>`
	res, err := Extract("t.svg", []byte(svg))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, "labeled") {
		t.Errorf("aria-label lost: %q", res.Text)
	}
}

func firstLine(s string, n int) string {
	lines := strings.SplitN(s, "\n", n+1)
	return strings.Join(lines[:n], " | ")
}

// ---- from zz_issue686_test.go ----

func TestIssue686_SVGDecodeError_PartialTextFlagged(t *testing.T) {

	svg := `<svg><text>KEEP ME</text><path d="bad & raw"/></svg>`

	res, err := Extract("x.svg", []byte(svg))
	if err != nil {
		t.Fatalf("decode errors must surface as flagged text, not error: %v", err)
	}
	if !strings.Contains(res.Text, "KEEP ME") {
		t.Fatalf("partial text before decode error must be kept, got %q", res.Text)
	}
	if !strings.Contains(res.Text, "SVG decode error") {
		t.Fatalf("partial text must be flagged, got %q", res.Text)
	}
}

func TestIssue686_SVGValid_Unchanged(t *testing.T) {
	svg := `<svg><text>hello</text><title>t</title></svg>`
	res, err := Extract("ok.svg", []byte(svg))
	if err != nil {
		t.Fatalf("valid svg: %v", err)
	}
	if !strings.Contains(res.Text, "hello") {
		t.Fatalf("valid svg text missing: %q", res.Text)
	}
	if strings.Contains(res.Text, "decode error") {
		t.Fatalf("valid svg must not carry error flag: %q", res.Text)
	}
}

func TestIssue686_ArchiveSVG_DecodeFailure_VisibleNotSilent(t *testing.T) {

	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	brokenSVG := `<svg><text>VISIBILITY</text><path d="bad & bare"/></svg>`
	if err := tw.WriteHeader(&tar.Header{Name: "broken.svg", Mode: 0644, Size: int64(len(brokenSVG))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte(brokenSVG)); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	gw.Write(tarBuf.Bytes())
	gw.Close()

	res, err := Extract("arch.tar.gz", gzBuf.Bytes())
	if err != nil {
		t.Fatalf("archive extract: %v", err)
	}

	if !strings.Contains(res.Text, "broken.svg") {
		t.Fatalf("archive must list broken.svg entry, got %q", res.Text)
	}
	if !strings.Contains(res.Text, "VISIBILITY") {
		t.Fatalf("partial SVG text must surface in archive listing, got %q", res.Text)
	}
}

func TestIssue686_ArchiveHardErrorEntry_Marked(t *testing.T) {

	inner := bytes.Repeat([]byte{0x50, 0x4b, 0x03, 0x04, 0x00, 0xff, 0xff}, 4)
	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	if err := tw.WriteHeader(&tar.Header{Name: "inner.docx", Mode: 0644, Size: int64(len(inner))}); err != nil {
		t.Fatal(err)
	}
	tw.Write(inner)
	tw.Close()

	res, err := Extract("outer.tar", tarBuf.Bytes())
	if err != nil {
		t.Fatalf("outer archive: %v", err)
	}
	if !strings.Contains(res.Text, "inner.docx") || !strings.Contains(res.Text, "Extraction failed") {
		t.Fatalf("failing inner entry must be visibly marked, got %q", res.Text)
	}
}

// ---- from zz_issue687_test.go ----

func TestIssue687_CorruptTar_MarkedCorruptNotTruncated(t *testing.T) {

	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for i := 0; i < 5; i++ {
		name := strings.Repeat("f", 20) + string(rune('a'+i))
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0644, Size: 4}); err != nil {
			t.Fatal(err)
		}
		tw.Write([]byte("data"))
	}
	tw.Close()

	data := buf.Bytes()

	if len(data) > 1040 {
		for i := 1040; i < 1056 && i < len(data); i++ {
			if data[i] != 0 {
				data[i] = 0xff
			}
		}
	}

	res, err := Extract("corrupt.tar", data)
	if err != nil {
		t.Fatalf("corrupt tar must yield a partial listing, not a hard error: %v", err)
	}
	if strings.Contains(res.Text, "exceeds extraction limits") {
		t.Fatalf("corruption must not be mislabeled as a size-limit truncation: %q", res.Text)
	}
	if !strings.Contains(res.Text, "Corrupt archive") {
		t.Fatalf("corrupt stream must be explicitly marked: %q", res.Text)
	}
}

func TestIssue687_TruncatedTar_StillShowsEntryCapMarker(t *testing.T) {

	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for i := 0; i < 520; i++ {
		if err := tw.WriteHeader(&tar.Header{Name: strings.Repeat("n", 30) + string(rune('a'+i%26)) + string(rune('0'+i%10)), Mode: 0644, Size: 3}); err != nil {
			t.Fatal(err)
		}
		tw.Write([]byte("abc"))
	}
	tw.Close()

	res, err := Extract("big.tar", buf.Bytes())
	if err != nil {
		t.Fatalf("big tar: %v", err)
	}
	if !strings.Contains(res.Text, "Showing first 500 of 520") {
		t.Fatalf("entry-cap truncation marker missing/wrong: %q", res.Text)
	}
	if strings.Contains(res.Text, "Corrupt archive") {
		t.Fatalf("clean big tar must not be marked corrupt: %q", res.Text)
	}
}
