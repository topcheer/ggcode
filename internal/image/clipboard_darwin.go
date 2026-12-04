//go:build darwin

package image

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// clipboardPasteboardEnv lets a test (or a user) point the reader at a named
// pasteboard instead of the general one, so a test never clobbers the real
// clipboard. Empty means the general pasteboard.
const clipboardPasteboardEnv = "GGCODE_CLIPBOARD_PASTEBOARD"

// darwinClipboardItemsScript enumerates every item on the pasteboard through
// the JXA ObjC bridge and writes one JSON line per item. AppleScript's
// `the clipboard` only ever exposes the FIRST pasteboard item, which is why a
// multi-select copy in Finder or Photos used to paste one image.
//
// Per item the first usable representation wins:
//   - kind=file  - public.file-url of an existing file (Finder multi-file copy)
//   - kind=png/jpg/gif - raw bitmap data written to <outDir>/item-<i>.<ext>
//   - kind=heic/tiff    - raw data; the caller converts it with sips
//   - skip        - nothing image-like on this item
//
// argv: <pasteboardName|general> <outDir>
const darwinClipboardItemsScript = `ObjC.import('AppKit');
ObjC.import('Foundation');
function run(argv) {
  var pbName = argv[0], outDir = argv[1];
  var pb = pbName === 'general' ? $.NSPasteboard.generalPasteboard
                                 : $.NSPasteboard.pasteboardWithName($(pbName));
  var items = pb.pasteboardItems;
  var lines = [];
  if (items.isNil()) return '';
  var reps = [['public.png', 'png'], ['public.jpeg', 'jpg'],
              ['com.compuserve.gif', 'gif'], ['public.gif', 'gif'],
              ['public.heic', 'heic'], ['public.tiff', 'tiff']];
  for (var i = 0; i < items.count; i++) {
    var item = items.objectAtIndex(i);
    var types = item.types, has = {};
    for (var j = 0; j < types.count; j++) has[ObjC.unwrap(types.objectAtIndex(j))] = true;
    var line = { i: i };
    if (has['public.file-url']) {
      var url = $.NSURL.URLWithString($(ObjC.unwrap(item.stringForType('public.file-url'))));
      if (!url.isNil()) {
        var p = ObjC.unwrap(url.path);
        if (p && $.NSFileManager.defaultManager.fileExistsAtPath($(p))) {
          line.kind = 'file'; line.path = p; lines.push(JSON.stringify(line)); continue;
        }
      }
    }
    var done = false;
    for (var k = 0; k < reps.length && !done; k++) {
      if (!has[reps[k][0]]) continue;
      var data = item.dataForType(reps[k][0]);
      if (data.isNil() || data.length == 0) continue;
      var out = outDir + '/item-' + i + '.' + reps[k][1];
      if (data.writeToFileAtomically($(out), true)) {
        line.kind = reps[k][1]; line.file = out; lines.push(JSON.stringify(line)); done = true;
      }
    }
    if (!done) { line.skip = true; lines.push(JSON.stringify(line)); }
  }
  return lines.join('\n');
}`

type darwinClipboardItem struct {
	I    int    `json:"i"`
	Kind string `json:"kind"`
	Path string `json:"path"`
	File string `json:"file"`
	Skip bool   `json:"skip"`
}

// ReadClipboard returns the first image on the clipboard. New callers that
// want every image (a multi-select copy) should use ReadClipboardImages.
func ReadClipboard() (Image, error) {
	imgs, err := ReadClipboardImages()
	if err != nil {
		return Image{}, err
	}
	if len(imgs) == 0 {
		return Image{}, ErrClipboardImageUnavailable
	}
	return imgs[0], nil
}

// ReadClipboardImages returns every image the clipboard carries, in pasteboard
// order, capped at MaxClipboardImages. Non-image items (a PDF among copied
// Finder files, plain text) are skipped. When nothing usable is found it
// returns ErrClipboardImageUnavailable so callers can fall back to text paste.
func ReadClipboardImages() ([]Image, error) {
	tmpDir, err := os.MkdirTemp("", "ggcode-clipboard-*")
	if err != nil {
		return nil, fmt.Errorf("creating temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	items, err := readDarwinClipboardItems(tmpDir)
	if err != nil {
		return nil, err
	}

	var (
		images []Image
		fails  []error
	)
	for _, it := range items {
		if len(images) >= MaxClipboardImages {
			break
		}
		if it.Skip {
			continue
		}
		img, err := loadDarwinClipboardItem(tmpDir, it)
		if err != nil {
			fails = append(fails, fmt.Errorf("clipboard item %d: %w", it.I, err))
			continue
		}
		images = append(images, img)
	}
	if len(images) > 0 {
		return images, nil
	}
	if len(fails) > 0 {
		return nil, fails[0]
	}
	return nil, ErrClipboardImageUnavailable
}

func readDarwinClipboardItems(outDir string) ([]darwinClipboardItem, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	pbName := os.Getenv(clipboardPasteboardEnv)
	if pbName == "" {
		pbName = "general"
	}
	cmd := exec.CommandContext(ctx, "osascript", "-l", "JavaScript", "-e", darwinClipboardItemsScript, "--", pbName, outDir)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, commandOutputError("reading clipboard items", err, stderr.Bytes())
	}

	var items []darwinClipboardItem
	sc := bufio.NewScanner(&stdout)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var it darwinClipboardItem
		if err := json.Unmarshal([]byte(line), &it); err != nil {
			return nil, fmt.Errorf("parsing clipboard item %q: %w", line, err)
		}
		items = append(items, it)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("reading clipboard items output: %w", err)
	}
	return items, nil
}

func loadDarwinClipboardItem(tmpDir string, it darwinClipboardItem) (Image, error) {
	switch it.Kind {
	case "file":
		img, err := ReadFile(it.Path)
		if err != nil {
			return Image{}, err
		}
		return img, nil
	case "png", "jpg", "gif":
		return ReadFile(it.File)
	case "heic", "tiff":
		pngPath := filepath.Join(tmpDir, fmt.Sprintf("item-%d.png", it.I))
		if err := convertToPNG(it.File, pngPath); err != nil {
			return Image{}, err
		}
		return ReadFile(pngPath)
	default:
		return Image{}, fmt.Errorf("unknown clipboard item kind %q", it.Kind)
	}
}

func convertToPNG(srcPath, dstPath string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sips", "-s", "format", "png", srcPath, "--out", dstPath)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return commandOutputError("converting clipboard image", err, output)
	}
	return nil
}
