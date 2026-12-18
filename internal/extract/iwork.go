package extract

import (
	"archive/zip"
	"bytes"
	"fmt"
	"github.com/topcheer/ggcode/internal/util"
	"strings"
)

type iworkExtractor struct {
	subFormat string
}

// Zip-bomb guard for iWork archives: every .xml part is decompressed and
// appended, so a small archive can expand to gigabytes of "text". Per-part
// reads are already capped by util.ReadLimitGeneral; these bound the sum.
const (
	iworkMaxXMLBytes int64 = 64 * 1024 * 1024
	iworkMaxXMLParts       = 2048
)

func iworkTooLarge(subFormat string) error {
	return fmt.Errorf("%s archive exceeds the extraction limit (%d MB of .xml content or %d parts); refusing to decompress further",
		subFormat, iworkMaxXMLBytes>>20, iworkMaxXMLParts)
}

func (e *iworkExtractor) Format() string { return e.subFormat }

func (e *iworkExtractor) Extract(data []byte) (TextResult, error) {
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return TextResult{}, fmt.Errorf("open %s archive: %w", e.subFormat, err)
	}

	var buf strings.Builder
	xmlEntries := 0
	var total int64
	for _, f := range r.File {
		if f.FileInfo().IsDir() {
			continue
		}

		if !strings.HasSuffix(f.Name, ".xml") {
			continue
		}
		xmlEntries++
		if xmlEntries > iworkMaxXMLParts {
			return TextResult{}, iworkTooLarge(e.subFormat)
		}

		rc, err := f.Open()
		if err != nil {
			continue
		}
		content, err := util.ReadAll(rc, util.ReadLimitGeneral)
		rc.Close()
		if err != nil {
			continue
		}
		total += int64(len(content))
		if total > iworkMaxXMLBytes {
			return TextResult{}, iworkTooLarge(e.subFormat)
		}

		text := extractXMLText(string(content))
		text = strings.TrimSpace(text)
		if text == "" {
			continue
		}
		if buf.Len() > 0 {
			buf.WriteString("\n\n")
		}
		buf.WriteString(text)
	}

	if buf.Len() == 0 {
		if xmlEntries == 0 {
			return TextResult{}, fmt.Errorf("%s archive contains no .xml parts (iWork 2013+ stores content in binary .iwa protobuf, which is unsupported)", e.subFormat)
		}
		return TextResult{}, fmt.Errorf("%s archive .xml parts contained no extractable text", e.subFormat)
	}

	return TextResult{
		Text:   strings.TrimSpace(buf.String()),
		Format: e.subFormat,
	}, nil
}
