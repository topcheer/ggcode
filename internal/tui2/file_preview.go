package tui2

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

const filePreviewBytes = 48 * 1024
const filePreviewLines = 160

// fileDetailNode renders directory metadata or a syntax-highlighted preview
// of the selected file inside the right-hand workbench pane.
func (s *Shell) fileDetailNode(pl *listPanelState) *core.Node {
	root := core.NewNode("files.detail")
	root.Style.Direction = core.Column
	root.Style.Width = core.Percent(100)
	root.Style.Gap = 1
	th := s.theme
	item, ok := pl.selected()
	if !ok {
		add := widgets.NewText("files.detail.dir", widgets.TextOptions{
			Text: "Directory  " + s.fileDisplayDir(), Style: core.Style{Fg: th.Muted}, Wrap: textutil.WrapWord,
		})
		root.AddChild(add.Node)
		return root
	}
	switch {
	case strings.HasPrefix(item.ID, "dir:"):
		name := strings.TrimPrefix(item.ID, "dir:")
		label := "Directory"
		path := s.fileDisplayDir()
		if name == ".." {
			label = "Parent directory"
		} else {
			path = strings.TrimRight(path, "/") + "/" + name
		}
		title := widgets.NewText("files.detail.path", widgets.TextOptions{
			Text: path, Style: core.Style{Fg: th.Accent, Bold: true}, Wrap: textutil.WrapWord,
		})
		root.AddChild(title.Node)
		meta := widgets.NewText("files.detail.meta", widgets.TextOptions{
			Text: label, Style: core.Style{Fg: th.Muted}, Wrap: textutil.NoWrap,
		})
		root.AddChild(meta.Node)
	case strings.HasPrefix(item.ID, "file:"):
		name := strings.TrimPrefix(item.ID, "file:")
		rel := filepath.ToSlash(filepath.Join(s.fileDir, name))
		abs := filepath.Join(s.fileAbsPath(s.fileDir), name)
		sample, info, err := filePreviewSample(abs)
		if err != nil && !errors.Is(err, errNotPreviewable) {
			errText := widgets.NewText("files.detail.err", widgets.TextOptions{
				Text: "Cannot read file: " + err.Error(), Style: core.Style{Fg: th.Danger}, Wrap: textutil.WrapWord,
			})
			root.AddChild(errText.Node)
			return root
		}
		title := widgets.NewText("files.detail.path", widgets.TextOptions{
			Text: rel, Style: core.Style{Fg: th.Accent, Bold: true}, Wrap: textutil.WrapWord,
		})
		root.AddChild(title.Node)
		meta := widgets.NewText("files.detail.meta", widgets.TextOptions{
			Text:  fmt.Sprintf("%s · %s · modified %s", humanFileSize(info.Size()), fileKindLabel(name), info.ModTime().Format("2006-01-02 15:04")),
			Style: core.Style{Fg: th.Muted}, Wrap: textutil.NoWrap, Truncate: true,
		})
		root.AddChild(meta.Node)
		if err != nil {
			// Non-regular file (FIFO, socket, device, symlink): show what it
			// is instead of reading it. os.Open on a FIFO blocks until a writer
			// appears, which used to freeze the whole UI.
			hint := widgets.NewText("files.detail.kind", widgets.TextOptions{
				Text: fileTypeLabel(info.Mode()) + " — preview unavailable", Style: core.Style{Fg: th.Muted}, Wrap: textutil.NoWrap,
			})
			root.AddChild(hint.Node)
			return root
		}
		if len(sample) == 0 {
			empty := widgets.NewText("files.detail.empty", widgets.TextOptions{
				Text: "(empty file)", Style: core.Style{Fg: th.Muted}, Wrap: textutil.NoWrap,
			})
			root.AddChild(empty.Node)
			return root
		}
		binary := false
		for _, b := range sample {
			if b == 0 {
				binary = true
				break
			}
		}
		if !binary && !utf8.Valid(sample) {
			// Allow truncated multi-byte rune at the sample boundary.
			trimmed := sample
			for i := 0; i < 3 && len(trimmed) > 0 && !utf8.Valid(trimmed); i++ {
				trimmed = trimmed[:len(trimmed)-1]
			}
			if !utf8.Valid(trimmed) {
				binary = true
			} else {
				sample = trimmed
			}
		}
		if binary {
			bin := widgets.NewText("files.detail.binary", widgets.TextOptions{
				Text: "Binary file — preview unavailable", Style: core.Style{Fg: th.Muted}, Wrap: textutil.NoWrap,
			})
			root.AddChild(bin.Node)
			return root
		}
		content := string(sample)
		lines := strings.Split(content, "\n")
		truncated := false
		if len(lines) > filePreviewLines {
			lines = lines[:filePreviewLines]
			truncated = true
		}
		if info.Size() > int64(len(sample)) {
			truncated = true
		}
		code := strings.Join(lines, "\n")
		cb := widgets.NewCodeBlock("files.detail.code", widgets.CodeBlockOptions{
			Code:            code,
			Language:        previewLanguage(name),
			Style:           core.Style{Fg: th.Text},
			Background:      th.CodeBg,
			LabelStyle:      core.Style{Fg: th.Muted, Bold: true},
			LineNumberStyle: core.Style{Fg: th.Border},
			KeywordStyle:    core.Style{Fg: th.Thinking},
			StringStyle:     core.Style{Fg: th.Success},
			CommentStyle:    core.Style{Fg: th.Muted, Italic: true},
			NumberStyle:     core.Style{Fg: th.Warning},
			LineNumbers:     true,
			Padding:         core.Symmetric(0, 1),
		})
		cb.Node.Style.Width = core.Percent(100)
		root.AddChild(cb.Node)
		if truncated {
			note := widgets.NewText("files.detail.note", widgets.TextOptions{
				Text:  fmt.Sprintf("Preview truncated (%s shown)", humanFileSize(int64(len(sample)))),
				Style: core.Style{Fg: th.Muted}, Wrap: textutil.NoWrap,
			})
			root.AddChild(note.Node)
		}
	default:
		t := widgets.NewText("files.detail.item", widgets.TextOptions{
			Text: item.Label + "\n" + item.Description, Style: core.Style{Fg: th.Text}, Wrap: textutil.WrapWord,
		})
		root.AddChild(t.Node)
	}
	return root
}

// errNotPreviewable reports that the selected path is not a regular file, so
// its contents must not be read.
var errNotPreviewable = errors.New("not a regular file")

// isPreviewable reports whether a file of the given mode may be read for the
// preview pane. Only regular files qualify: opening a FIFO blocks until a
// writer appears, and devices/sockets have no useful byte stream.
func isPreviewable(mode os.FileMode) bool { return mode.IsRegular() }

// fileTypeLabel names a non-regular file for the preview pane.
func fileTypeLabel(mode os.FileMode) string {
	switch {
	case mode.IsDir():
		return "Directory"
	case mode&os.ModeSymlink != 0:
		return "Symbolic link"
	case mode&os.ModeNamedPipe != 0:
		return "Named pipe (FIFO)"
	case mode&os.ModeSocket != 0:
		return "Socket"
	case mode&os.ModeDevice != 0:
		return "Device"
	default:
		return "Special file"
	}
}

// filePreviewSample stats path with os.Lstat and reads at most
// filePreviewBytes from it. Non-regular files are reported through
// errNotPreviewable without ever being opened.
func filePreviewSample(path string) (sample []byte, info os.FileInfo, err error) {
	info, err = os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !isPreviewable(info.Mode()) {
		return nil, info, errNotPreviewable
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, info, err
	}
	defer f.Close()
	buf := make([]byte, filePreviewBytes)
	n, err := f.Read(buf)
	if err != nil && err != io.EOF {
		return nil, info, err
	}
	return buf[:n], info, nil
}

func fileKindLabel(name string) string {
	ext := strings.ToLower(filepath.Ext(name))
	if ext == "" {
		return "text"
	}
	return strings.TrimPrefix(ext, ".") + " file"
}

func previewLanguage(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".go":
		return "go"
	case ".py":
		return "python"
	case ".js", ".jsx":
		return "javascript"
	case ".ts", ".tsx":
		return "typescript"
	case ".rs":
		return "rust"
	case ".json":
		return "json"
	case ".yaml", ".yml":
		return "yaml"
	case ".md":
		return "markdown"
	case ".sh", ".bash", ".zsh":
		return "bash"
	case ".sql":
		return "sql"
	case ".c", ".h", ".cpp", ".hpp":
		return "c"
	case ".java":
		return "java"
	case ".rb":
		return "ruby"
	case ".toml":
		return "toml"
	case ".xml", ".html", ".htm":
		return "html"
	case ".css", ".scss":
		return "css"
	default:
		return "text"
	}
}
