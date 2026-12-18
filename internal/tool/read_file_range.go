package tool

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strings"
	"unicode/utf8"
)

const maxOutputLines = 2000

// maxRangeLineBytes caps how much of one line a streaming range read keeps.
// A longer line is cut here and its tail reported as omitted. (A bufio.Scanner
// with this as its token limit used to fail the whole read instead.)
const maxRangeLineBytes = 1024 * 1024

type readFileRangeOptions struct {
	defaultLimit int
	moreHint     string
}

func readFileRangeWithOptions(content string, offset, limit int, opts readFileRangeOptions) string {
	lines := strings.Split(content, "\n")

	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	totalLines := len(lines)
	if opts.defaultLimit <= 0 {
		opts.defaultLimit = maxOutputLines
	}
	if opts.moreHint == "" {
		opts.moreHint = "Use read_file with offset/limit for more."
	}

	startIdx := offset - 1
	if startIdx < 0 {
		startIdx = 0
	}
	if startIdx >= totalLines {
		return fmt.Sprintf("[File has %d lines. Offset %d is beyond end.]", totalLines, offset)
	}

	endIdx := totalLines
	if limit > 0 {
		endIdx = startIdx + limit
		if endIdx > totalLines {
			endIdx = totalLines
		}
	} else {

		endIdx = startIdx + opts.defaultLimit
		if endIdx > totalLines {
			endIdx = totalLines
		}
	}

	var buf strings.Builder
	for i := startIdx; i < endIdx; i++ {
		fmt.Fprintf(&buf, "%6d\t%s\n", i+1, lines[i])
	}

	if endIdx < totalLines {
		fmt.Fprintf(&buf, "[File truncated: showing lines %d-%d of %d. %s]\n",
			startIdx+1, endIdx, totalLines, opts.moreHint)
	}

	return buf.String()
}

func readFileRangeStreaming(path string, offset, limit int, opts readFileRangeOptions) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("error opening file: %w", err)
	}
	defer f.Close()

	if opts.defaultLimit <= 0 {
		opts.defaultLimit = maxOutputLines
	}
	if opts.moreHint == "" {
		opts.moreHint = "Use read_file with offset/limit for more."
	}

	startIdx := offset - 1
	if startIdx < 0 {
		startIdx = 0
	}

	effectiveLimit := limit
	if effectiveLimit <= 0 {
		effectiveLimit = opts.defaultLimit
	}

	reader := bufio.NewReaderSize(f, 64*1024)

	var buf strings.Builder
	lineNum := 0
	readCount := 0
	hitLimit := false
	sawConflict := false
	conflictOpen := false
	for {
		raw, omitted, err := readBoundedLine(reader, maxRangeLineBytes)
		if err != nil && err != io.EOF {
			return "", fmt.Errorf("error reading file: %w", err)
		}
		if err == io.EOF && raw == "" && omitted == 0 {
			break
		}
		if lineNum < startIdx {
			lineNum++
			if err == io.EOF {
				break
			}
			continue
		}
		if readCount >= effectiveLimit {
			hitLimit = true
			break
		}
		if omitted > 0 {
			fmt.Fprintf(&buf, "%6d\t%s[line truncated: %d bytes omitted]\n", lineNum+1, raw, omitted)
		} else {
			fmt.Fprintf(&buf, "%6d\t%s\n", lineNum+1, raw)
		}

		if strings.HasPrefix(raw, "<<<<<<<") {
			sawConflict = true
			conflictOpen = true
		} else if conflictOpen && raw == "=======" {

		} else if conflictOpen && strings.HasPrefix(raw, ">>>>>>>") {
			conflictOpen = false
		}
		readCount++
		lineNum++
		if err == io.EOF {
			break
		}
	}

	totalLines := lineNum

	if buf.Len() == 0 {
		if startIdx > 0 && totalLines > 0 {
			return fmt.Sprintf("[File has ~%d lines. Offset %d is beyond end.]", totalLines, offset), nil
		}
		return "[Empty file or no lines in range.]", nil
	}

	if hitLimit {

		fmt.Fprintf(&buf, "[Showing lines %d-%d. More lines exist below - %s]\n",
			startIdx+1, startIdx+readCount, opts.moreHint)
	}

	if sawConflict {
		buf.WriteString("\n[WARNING] File contains merge conflict markers in this range. Resolve conflicts before editing.\n")
	}

	return buf.String(), nil
}

// readBoundedLine reads the next '\n'-terminated line from r. A line longer
// than max bytes is cut at max bytes and drained; omitted reports how many of
// its bytes were dropped. err is nil when the line ended with '\n' and io.EOF
// at end of input. Unlike bufio.Scanner it never fails on a long line.
func readBoundedLine(r *bufio.Reader, max int) (line string, omitted int64, err error) {
	var buf []byte
	for {
		frag, readErr := r.ReadSlice('\n')
		if n := len(frag); n > 0 && frag[n-1] == '\n' {
			frag = frag[:n-1]
		}
		room := max - len(buf)
		if room < 0 {
			room = 0
		}
		if len(frag) > room {
			omitted += int64(len(frag) - room)
			frag = frag[:room]
		}
		buf = append(buf, frag...)
		if readErr == bufio.ErrBufferFull {
			continue
		}
		if omitted > 0 {
			shown := cutIncompleteRune(buf)
			omitted += int64(len(buf) - len(shown))
			buf = shown
		}
		return strings.TrimSuffix(string(buf), "\r"), omitted, readErr
	}
}

// cutIncompleteRune drops a trailing UTF-8 sequence that a byte cut left
// incomplete, so a truncated line never ends in U+FFFD.
func cutIncompleteRune(b []byte) []byte {
	for len(b) > 0 && b[len(b)-1]&0xC0 == 0x80 {
		b = b[:len(b)-1]
	}
	if len(b) > 0 && b[len(b)-1] >= 0x80 {
		if _, size := utf8.DecodeLastRune(b); size == 1 {
			b = b[:len(b)-1]
		}
	}
	return b
}

// countFileLines counts '\n' separators (plus a trailing unterminated line)
// with a fixed buffer, so a single line of any length is still one line.
func countFileLines(path string) int {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()

	count := 0
	last := byte('\n')
	buf := make([]byte, 64*1024)
	for {
		n, err := f.Read(buf)
		for i := 0; i < n; i++ {
			if buf[i] == '\n' {
				count++
			}
		}
		if n > 0 {
			last = buf[n-1]
		}
		if err != nil {
			break
		}
	}
	if last != '\n' {
		count++
	}
	return count
}
