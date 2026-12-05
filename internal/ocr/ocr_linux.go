//go:build linux

package ocr

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Linux has no system OCR API; tesseract is used when installed. Chinese
// needs the chi_sim traineddata, which is detected once per process.

var (
	tesseractOnce sync.Once
	tesseractPath string
	tesseractLang string
)

func available() bool {
	tesseractOnce.Do(probeTesseract)
	return tesseractPath != ""
}

func probeTesseract() {
	p, err := exec.LookPath("tesseract")
	if err != nil {
		return
	}
	tesseractPath = p
	tesseractLang = "eng"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, p, "--list-langs").CombinedOutput()
	if err == nil && strings.Contains(strings.ToLower(string(out)), "chi_sim") {
		tesseractLang = "chi_sim+eng"
	}
}

func recognizeFile(ctx context.Context, path string) ([]Line, error) {
	if !available() {
		return nil, fmt.Errorf("tesseract not installed (apt install tesseract-ocr tesseract-ocr-chi-sim)")
	}
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, tesseractPath, path, "stdout", "--psm", "11", "-l", tesseractLang, "tsv").CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("tesseract: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return GroupWordsByLine(parseTesseractTSV(string(out))), nil
}

// parseTesseractTSV reads the tab-separated output; words are the level-5
// rows (block/par/line/word indices are not needed because GroupWordsByLine
// regroups by geometry).
func parseTesseractTSV(tsv string) []Line {
	var words []Line
	inBody := false
	for _, row := range strings.Split(tsv, "\n") {
		f := strings.Split(strings.TrimRight(row, "\r"), "\t")
		if len(f) < 12 {
			continue
		}
		if !inBody {
			if f[0] == "level" {
				inBody = true
			}
			continue
		}
		if f[0] != "5" {
			continue
		}
		text := strings.TrimSpace(f[11])
		if text == "" || text == "-1" {
			continue
		}
		x, _ := strconv.Atoi(f[6])
		y, _ := strconv.Atoi(f[7])
		w, _ := strconv.Atoi(f[8])
		h, _ := strconv.Atoi(f[9])
		conf, _ := strconv.ParseFloat(f[10], 64)
		words = append(words, Line{Text: text, Confidence: conf / 100, X: float64(x), Y: float64(y), W: float64(w), H: float64(h)})
	}
	return words
}
