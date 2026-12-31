package tui2

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	ggimage "github.com/topcheer/ggcode/internal/image"
	"github.com/topcheer/ggcode/internal/provider"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
)

// attachedImage is one image waiting to be sent with the next prompt.
type attachedImage struct {
	filename    string
	sourcePath  string
	placeholder string
	img         ggimage.Image
}

func (s *Shell) handleImageSlash(arg string) {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Usage: /image <path> | paste | list | remove | clear"}, true)
		return
	}
	fields := strings.Fields(arg)
	switch strings.ToLower(fields[0]) {
	case "list":
		if len(s.pendingImages) == 0 {
			s.appendEntry(&Entry{Kind: EntrySystem, Text: "No images attached."}, true)
			return
		}
		var b strings.Builder
		b.WriteString("Attached images:\n")
		for i, img := range s.pendingImages {
			fmt.Fprintf(&b, "  %d. %s\n", i+1, img.filename)
		}
		s.appendEntry(&Entry{Kind: EntrySystem, Text: strings.TrimRight(b.String(), "\n")}, true)
		s.SetStatus(fmt.Sprintf("Images · %d pending", len(s.pendingImages)))
		return
	case "remove", "rm", "del", "delete":
		if len(s.pendingImages) == 0 {
			s.appendEntry(&Entry{Kind: EntrySystem, Text: "No images attached."}, true)
			return
		}
		img := s.pendingImages[len(s.pendingImages)-1]
		s.removeLatestPendingImage()
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Removed: " + img.filename}, true)
		return
	case "clear", "reset":
		n := len(s.pendingImages)
		s.pendingImages = nil
		s.refreshComposerPlaceholder()
		if n == 0 {
			s.appendEntry(&Entry{Kind: EntrySystem, Text: "No images attached."}, true)
			return
		}
		s.appendEntry(&Entry{Kind: EntrySystem, Text: fmt.Sprintf("Cleared %d image(s).", n)}, true)
		s.SetStatus("Images cleared")
		return
	case "paste":
		imgs, err := s.clipboardImages()
		if err != nil {
			s.appendEntry(&Entry{Kind: EntryError, Text: "Clipboard image paste failed: " + err.Error()}, true)
			return
		}
		if len(imgs) == 0 {
			s.appendEntry(&Entry{Kind: EntrySystem, Text: "No image found in the clipboard."}, true)
			return
		}
		s.attachClipboardImages(imgs)
		s.appendEntry(&Entry{Kind: EntrySystem, Text: fmt.Sprintf("Attached %d clipboard image(s).", len(imgs))}, true)
		s.refreshComposerPlaceholder()
		s.SetStatus(fmt.Sprintf("Images attached · %d", len(s.pendingImages)))
		return
	}

	path := strings.Trim(arg, `"`)
	if path == "" {
		s.appendEntry(&Entry{Kind: EntrySystem, Text: "Usage: /image <path> | paste | list | remove | clear"}, true)
		return
	}
	img, err := ggimage.ReadFile(path)
	if err != nil {
		s.appendEntry(&Entry{Kind: EntryError, Text: "Reading image failed: " + err.Error()}, true)
		return
	}
	sourcePath, err := filepath.Abs(path)
	if err != nil {
		sourcePath = path
	}
	attached := attachedImage{
		filename:    filepath.Base(path),
		sourcePath:  sourcePath,
		placeholder: ggimage.Placeholder(path, img),
		img:         img,
	}
	s.pendingImages = append(s.pendingImages, attached)
	s.refreshComposerPlaceholder()
	s.appendEntry(&Entry{Kind: EntrySystem, Text: "Attached image: " + attached.placeholder}, true)
	s.SetStatus(fmt.Sprintf("Image attached · %d pending", len(s.pendingImages)))
}

// clipboardImages reads images from the OS clipboard, honoring the test hook.
func (s *Shell) clipboardImages() ([]ggimage.Image, error) {
	if s.opts.ClipboardImageProvider != nil {
		return s.opts.ClipboardImageProvider()
	}
	return ggimage.ReadClipboardImages()
}

// clipboardImageCacheDir is where clipboard images are written so the
// "[Attached image path(s)]" hint names a file tools can read (legacy
// parity, S1#29): it matters when the endpoint lacks vision or rejects
// image blocks and the model must inspect the path.
func clipboardImageCacheDir() string {
	return filepath.Join(os.TempDir(), "ggcode-images")
}

// persistClipboardImage writes one clipboard image to the cache dir and
// returns its path, or "" when that fails (the attachment then keeps a
// display-only filename).
func persistClipboardImage(img ggimage.Image) string {
	dir := clipboardImageCacheDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ""
	}
	var suffix [4]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return ""
	}
	path := filepath.Join(dir, "ggcode-image-"+hex.EncodeToString(suffix[:])+ggimage.ExtensionForMIME(img.MIME))
	if err := os.WriteFile(path, img.Data, 0o600); err != nil {
		return ""
	}
	return path
}

// cleanupOldTempImages drops clipboard images older than a day, as the
// legacy TUI did at startup.
func cleanupOldTempImages() {
	entries, err := os.ReadDir(clipboardImageCacheDir())
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-24 * time.Hour)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			os.Remove(filepath.Join(clipboardImageCacheDir(), e.Name()))
		}
	}
}

// attachClipboardImages appends decoded clipboard images as pending
// attachments, each written to the cache dir so its path can be hinted.
func (s *Shell) attachClipboardImages(imgs []ggimage.Image) {
	cleanupOldTempImages()
	for i, img := range imgs {
		ext := strings.TrimPrefix(img.MIME, "image/")
		if ext == "" || ext == img.MIME {
			ext = "png"
		}
		filename := fmt.Sprintf("clipboard-%d-%d.%s", time.Now().UnixNano(), i, ext)
		sourcePath := persistClipboardImage(img)
		if sourcePath != "" {
			filename = filepath.Base(sourcePath)
		}
		s.pendingImages = append(s.pendingImages, attachedImage{
			filename:    filename,
			sourcePath:  sourcePath,
			placeholder: ggimage.Placeholder(filename, img),
			img:         img,
		})
	}
}

// pasteClipboard handles Ctrl+V: when the composer is focused and the
// clipboard carries an image, attach it; otherwise fall back to text paste.
func (s *Shell) pasteClipboard() {
	if s.app == nil {
		return
	}
	if s.liveTopLayer() == nil && s.approval == nil && s.composer != nil && s.app.Focused() == s.composer.Node {
		if imgs, err := s.clipboardImages(); err == nil && len(imgs) > 0 {
			s.attachClipboardImages(imgs)
			s.appendEntry(&Entry{Kind: EntrySystem, Text: fmt.Sprintf("Attached %d clipboard image(s).", len(imgs))}, true)
			s.refreshComposerPlaceholder()
			s.SetStatus(fmt.Sprintf("Images attached · %d", len(s.pendingImages)))
			return
		}
	}
	s.app.RequestPaste()
}

func (s *Shell) removeLatestPendingImage() bool {
	if len(s.pendingImages) == 0 {
		return false
	}
	s.pendingImages = s.pendingImages[:len(s.pendingImages)-1]
	s.refreshComposerPlaceholder()
	s.SetStatus(fmt.Sprintf("Images · %d pending", len(s.pendingImages)))
	return true
}

func (s *Shell) refreshPendingPreview() {
	if s.composerPreview == nil {
		return
	}
	th := s.theme
	s.composerPreview.ClearChildren()
	s.composerPreviewText = nil
	s.composerPreviewImage = nil
	s.composerPreviewRemove = nil
	if len(s.pendingImages) == 0 {
		s.composerPreview.Visible = false
		s.composerPreview.Style.Height = core.Px(0)
		s.composerPreview.MarkDirty()
		return
	}
	img := s.pendingImages[len(s.pendingImages)-1]
	ref := ImageRef{Path: img.sourcePath, Label: img.filename, Source: "pending", Data: img.img.Data, MIME: img.img.MIME}
	header := fmt.Sprintf("PENDING \u00b7 %s \u00b7 %d pending \u00b7 click to preview", img.filename, len(s.pendingImages))
	s.composerPreviewText = widgets.NewText("tui2.composer.preview.header", widgets.TextOptions{
		Text:     header,
		Style:    core.Style{Fg: th.Warning, Bg: th.Surface, Bold: true},
		Wrap:     textutil.NoWrap,
		Truncate: true,
	})
	s.composerPreviewText.Node.Style.Height = core.Px(1)
	s.composerPreviewText.Node.Style.FlexShrink = 0
	s.composerPreview.AddChild(s.composerPreviewText.Node)

	cols, rows := s.thumbCellSize(ref, imageThumbRows)
	bodyH := rows
	if bodyH < 2 {
		bodyH = 2
	}
	body := core.NewNode("tui2.composer.preview.body")
	body.Style.Direction = core.Row
	body.Style.Height = core.Px(bodyH)
	body.Style.FlexShrink = 0
	body.Style.Padding = core.Insets{Left: 1}

	s.composerPreviewImage = s.imageEntryNode("tui2.composer.preview.image", ref, imageThumbRows)
	s.composerPreviewImage.Style.Width = core.Px(cols)
	s.composerPreviewImage.Style.FlexShrink = 0
	body.AddChild(s.composerPreviewImage)

	aside := core.NewNode("tui2.composer.preview.aside")
	aside.Style.Direction = core.Column
	aside.Style.FlexGrow = 1
	aside.Style.FlexShrink = 1
	aside.Style.Padding = core.Insets{Left: 2}

	info := widgets.NewText("tui2.composer.preview.info", widgets.TextOptions{
		Text:     "Attached \u00b7 sends with next message",
		Style:    core.Style{Fg: th.Muted, Bg: th.Surface},
		Wrap:     textutil.NoWrap,
		Truncate: true,
	})
	info.Node.Style.Height = core.Px(1)
	info.Node.Style.FlexShrink = 0
	aside.AddChild(info.Node)

	s.composerPreviewRemove = widgets.NewText("tui2.composer.preview.remove", widgets.TextOptions{
		Text:  "\u2715 remove (Del)",
		Style: core.Style{Fg: th.Danger, Bg: th.Surface, Bold: true},
		Wrap:  textutil.NoWrap,
	})
	s.composerPreviewRemove.Node.Style.Height = core.Px(1)
	s.composerPreviewRemove.Node.Style.FlexShrink = 0
	s.composerPreviewRemove.Node.AcceptsMouse = true
	s.composerPreviewRemove.Node.EventFunc = func(n *core.Node, ev *core.Event) bool {
		if ev.Type != core.EventMouse || ev.Mouse.Action != core.MouseClick {
			return false
		}
		return s.removeLatestPendingImage()
	}
	aside.AddChild(s.composerPreviewRemove.Node)
	body.AddChild(aside)
	s.composerPreview.AddChild(body)

	s.composerPreview.Visible = true
	s.composerPreview.Style.Height = core.Px(1 + bodyH)
	s.composerPreview.MarkDirty()
}

// attachedImageFromBlock decodes a remote image block (WebUI chat upload,
// mobile tunnel, IM attachment) into a pending attachment so the model sees it
// exactly like a pasted image.
func attachedImageFromBlock(blk provider.ContentBlock) (attachedImage, error) {
	data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(blk.ImageData))
	if err != nil {
		return attachedImage{}, fmt.Errorf("decoding image data: %w", err)
	}
	img, err := ggimage.Decode(data)
	if err != nil {
		return attachedImage{}, fmt.Errorf("decoding image: %w", err)
	}
	ext := strings.TrimPrefix(img.MIME, "image/")
	if ext == "" || ext == img.MIME {
		ext = "png"
	}
	filename := fmt.Sprintf("remote-%d.%s", time.Now().UnixNano(), ext)
	return attachedImage{
		filename:    filename,
		placeholder: ggimage.Placeholder(filename, img),
		img:         img,
	}, nil
}

func (s *Shell) takePendingImages() []attachedImage {
	imgs := s.pendingImages
	s.pendingImages = nil
	s.refreshPendingPreview()
	return imgs
}

// restorePendingImages puts images takePendingImages took for a turn back in
// front of the pending list - a turn that failed before the model saw them
// (an @mention that could not be expanded) leaves them attached so the human
// can retry (audit follow-up 6). Images pasted meanwhile stay behind them.
func (s *Shell) restorePendingImages(imgs []attachedImage) {
	if len(imgs) == 0 {
		return
	}
	s.pendingImages = append(append([]attachedImage(nil), imgs...), s.pendingImages...)
	s.refreshPendingPreview()
	s.refreshComposerPlaceholder()
}

func (s *Shell) refreshComposerPlaceholder() {
	if s.composer == nil {
		return
	}
	s.refreshPendingPreview()
	if s.composerMode != composerNormal {
		s.composer.Placeholder = s.composerModePlaceholder()
		s.composer.Node.MarkDirty()
		return
	}
	if s.running {
		s.composer.Placeholder = s.busyPlaceholderText()
		s.composer.Node.MarkDirty()
		return
	}
	base := s.trUI(composerIdlePlaceholder)
	if n := len(s.pendingImages); n > 0 {
		base = fmt.Sprintf(s.trUI("%s · %d image(s) attached"), base, n)
	}
	s.composer.Placeholder = base
	s.composer.Node.MarkDirty()
}

func displayPromptWithImages(text string, imgs []attachedImage) string {
	display := strings.TrimSpace(text)
	for _, img := range imgs {
		display = strings.TrimSpace(img.placeholder + " " + display)
	}
	return display
}

// buildTurnContent returns nil for a text-only turn. With images it returns
// the text block plus native image blocks; the path hints keep the turn
// useful if the endpoint rejects image blocks and the backend retries
// text-only.
func (s *Shell) buildTurnContent(prompt string, imgs []attachedImage) []provider.ContentBlock {
	if len(imgs) == 0 {
		return nil
	}
	text := strings.TrimSpace(prompt)
	var hints []string
	for _, img := range imgs {
		path := strings.TrimSpace(img.sourcePath)
		if path == "" {
			path = img.filename
		}
		if path != "" {
			hints = append(hints, path)
		}
	}
	if len(hints) > 0 {
		text = strings.TrimSpace(text + "\n\n[Attached image path(s): " + strings.Join(hints, ", ") + "]")
	}
	content := []provider.ContentBlock{provider.TextBlock(text)}
	for _, img := range imgs {
		fitted := ggimage.FitForModel(img.img)
		content = append(content, provider.ImageBlock(fitted.MIME, ggimage.EncodeBase64(fitted)))
	}
	return content
}

// takeFrameNativeImageRects returns the native image rectangles recorded by
// the most recent draw pass and resets the per-frame buffer.
func (s *Shell) takeFrameNativeImageRects() []core.Rect {
	if len(s.frameNativeRects) == 0 {
		return nil
	}
	out := append([]core.Rect(nil), s.frameNativeRects...)
	s.frameNativeRects = s.frameNativeRects[:0]
	return out
}
