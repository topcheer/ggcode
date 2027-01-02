package tui2

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/debug"
	ggimage "github.com/topcheer/ggcode/internal/image"
	"github.com/topcheer/go-opentui/core"
)

// Pasting an image in the Room (owner request 2027-01-02): Ctrl+V is the home
// panel's gesture - the clipboard's images become attachments of the next
// post instead of a turn of their own. They are saved under the Room's
// attachments directory (image.SaveAttachment, the same limits as every
// message attachment: 4 per message, 10 MB each, images only) and the post
// carries their paths (peers.Message.Images), so every seat it wakes reads
// them as image input on that turn. The strip names what is pending, the
// composer's placeholder counts it, and Backspace on an empty composer drops
// the newest one - the home composer's keys.

const (
	// roomImagesPendingLine is the strip line while images wait for the post.
	roomImagesPendingLine = "%d image(s) attached · Enter sends · Backspace removes"
	// roomImagesRemovedNotice names the image Backspace dropped.
	roomImagesRemovedNotice = "Removed %s"
	// roomImagesCapNotice says how many clipboard images did not fit.
	roomImagesCapNotice = "At most %d images per message · %d not attached"
	// roomImagesTooLargeNotice / roomImagesNotImageNotice /
	// roomImagesFailedNotice are the strip notices for an image that was not
	// attached, by the image package's reason.
	roomImagesTooLargeNotice = "Image not attached: larger than %d MB"
	roomImagesNotImageNotice = "Image not attached: not an image file"
	roomImagesFailedNotice   = "Image not attached: %v"
)

// imageKey handles the composer's image keys: Ctrl+V attaches the
// clipboard's images to the pending post and is consumed when it did (the
// home panel's pasteClipboard: no image, and the key goes on to the text
// paste); Backspace / Delete on an empty composer removes the newest pending
// image before touching any text (the home composer's rule).
func (v *RoomView) imageKey(ev *core.KeyEvent) bool {
	if v.composer == nil {
		return false
	}
	if ev.Key == core.KeyRune && ev.Mods&core.ModCtrl != 0 && ev.Mods&(core.ModAlt|core.ModShift) == 0 && (ev.Rune == 'v' || ev.Rune == 'V') {
		return v.pasteClipboard()
	}
	if (ev.Key == core.KeyBackspace || ev.Key == core.KeyDelete) && len(v.pendingImages) > 0 && strings.TrimSpace(v.composer.Value()) == "" {
		v.removeLatestImage()
		return true
	}
	return false
}

// clipboardImages reads the clipboard's images, honoring the test hook.
func (v *RoomView) clipboardImages() ([]ggimage.Image, error) {
	if v.opts.ClipboardImages != nil {
		return v.opts.ClipboardImages()
	}
	return ggimage.ReadClipboardImages()
}

// pasteClipboard attaches the clipboard's images to the pending post and
// reports whether the key is consumed: it is when the clipboard had images
// and the host gave the view a Room to keep them in (AttachmentsDir) - also
// when every one was refused, the strip then says why. Without an image, or
// without a Room, it reports false and Ctrl+V falls through to the text paste
// like the home panel's.
func (v *RoomView) pasteClipboard() bool {
	dir := ""
	if v.opts.AttachmentsDir != nil {
		dir = strings.TrimSpace(v.opts.AttachmentsDir())
	}
	if dir == "" {
		return false
	}
	imgs, err := v.clipboardImages()
	if err != nil || len(imgs) == 0 {
		if err != nil && !errors.Is(err, ggimage.ErrClipboardImageUnavailable) {
			debug.Log("tui2", "room paste: clipboard images: %v", err)
		}
		return false
	}
	var notice string
	for i, img := range imgs {
		if len(v.pendingImages) >= ggimage.MaxAttachmentsPerMessage {
			notice = v.trf(roomImagesCapNotice, ggimage.MaxAttachmentsPerMessage, len(imgs)-i)
			break
		}
		path, err := ggimage.SaveAttachment(dir, fmt.Sprintf("clipboard-%d%s", i, ggimage.ExtensionForMIME(img.MIME)), img.Data)
		if err != nil {
			if notice == "" {
				notice = v.imageRejectedNotice(err)
			}
			continue
		}
		v.pendingImages = append(v.pendingImages, path)
	}
	v.refreshComposerPlaceholder()
	v.refreshStrip()
	v.composer.Node.MarkDirty()
	if notice != "" {
		v.showNotice(notice)
	}
	return true
}

// imageRejectedNotice is the strip notice for an image the image package
// refused: the limit in MB, the non-image, or the error itself.
func (v *RoomView) imageRejectedNotice(err error) string {
	switch {
	case errors.Is(err, ggimage.ErrAttachmentTooLarge):
		return v.trf(roomImagesTooLargeNotice, ggimage.MaxAttachmentBytes>>20)
	case errors.Is(err, ggimage.ErrNotImage):
		return v.tr(roomImagesNotImageNotice)
	default:
		return v.trf(roomImagesFailedNotice, err)
	}
}

// removeLatestImage drops the newest pending image (Backspace on an empty
// composer) and names it in the strip.
func (v *RoomView) removeLatestImage() bool {
	if len(v.pendingImages) == 0 {
		return false
	}
	name := filepath.Base(v.pendingImages[len(v.pendingImages)-1])
	v.pendingImages = v.pendingImages[:len(v.pendingImages)-1]
	v.refreshComposerPlaceholder()
	v.showNotice(v.trf(roomImagesRemovedNotice, name))
	return true
}

// takePendingImages hands the pending images to the submit and clears them.
func (v *RoomView) takePendingImages() []string {
	out := v.pendingImages
	v.pendingImages = nil
	v.refreshComposerPlaceholder()
	v.refreshStrip()
	return out
}

// refreshComposerPlaceholder keeps the placeholder naming the pending images,
// as the home composer's does ("%s · %d image(s) attached").
func (v *RoomView) refreshComposerPlaceholder() {
	if v.composer == nil {
		return
	}
	base := v.tr(roomComposerPlaceholder)
	if n := len(v.pendingImages); n > 0 {
		base = fmt.Sprintf(v.tr("%s · %d image(s) attached"), base, n)
	}
	if v.composer.Placeholder != base {
		v.composer.Placeholder = base
		v.composer.Node.MarkDirty()
	}
}

// showNotice keeps text in the strip (warning colour) for roomCloseDoneTTL,
// replacing whatever notice shows; clearNotice drops it.
func (v *RoomView) showNotice(text string) {
	v.closedName, v.closedUntil, v.copiedURL = "", time.Time{}, ""
	v.stripNotice = text
	v.refreshStrip()
	v.armNotice(roomCloseDoneTTL)
}
