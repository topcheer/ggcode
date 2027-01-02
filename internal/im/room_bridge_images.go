package im

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strings"

	imagepkg "github.com/topcheer/ggcode/internal/image"
)

// Images over IM = Room (owner request 2027-01-02): a human's IM message with
// media becomes a Room post that carries the images the way the Room
// composer's paste does - the files saved under the Room's attachments
// directory (image.SaveAttachment, the same limits: 4 per message, 10 MB
// each, images only), their paths on the post (peers.Message.Images), so
// every seat the post wakes reads them as image input. The adapters that
// already fetch inbound media hand the relay the bytes (Telegram and QQ as a
// cached file plus data, Discord, Feishu, Slack and WeCom as data); one whose
// attachment names only a URL the relay cannot fetch stays text-only (its
// "[Attached … url: …]" hint line, as before), and the chat is told.

// roomImageMarker is what an IM line shows per image attachment of a Room
// post - peers.ImageMarker, kept identical (pinned by room_bridge_images_test).
const roomImageMarker = "[image]"

// RoomImageBridge is the optional RoomBridge surface for images: a host that
// implements it carries the images of the human's IM messages into the Room
// (AttachmentsDir is where the relay saves them - "" leaves IM text-only),
// posts them with HumanSayImages / HumanReplyImages like the composer's paste,
// and the seats the post wakes read them. A RoomBridge without it never sees
// an attachment from the relay.
type RoomImageBridge interface {
	RoomBridge
	// AttachmentsDir is the Room's attachments directory (image.SaveAttachment
	// writes there); "" = the host keeps IM text-only.
	AttachmentsDir() string
	// HumanSayImages posts text with image attachments as the human and
	// returns the message id (the composer's path).
	HumanSayImages(text string, images []string) (int64, error)
	// HumanReplyImages is HumanReply with image attachments.
	HumanReplyImages(text string, images []string, replyTo int64) (int64, error)
}

// imagesDir is the Room's attachments directory the relay may write to, ""
// when the host keeps IM text-only.
func (r *RoomRelay) imagesDir() string {
	ib, ok := r.bridge.(RoomImageBridge)
	if !ok || ib == nil {
		return ""
	}
	return strings.TrimSpace(ib.AttachmentsDir())
}

// roomAttachments is what the relay made of a message's attachments: the
// saved image paths (the post's Images), which attachments they are (index
// into InboundMessage.Attachments - their hint lines then leave the text),
// and the notice lines for the chat (what was attached, what was not and
// why).
type roomAttachments struct {
	images   []string
	attached map[int]bool
	notices  []string
}

// attachImages saves the message's image attachments under the Room's
// attachments directory, in order, at most image.MaxAttachmentsPerMessage.
// A non-image attachment (a file) is not attached - its path/url hint stays
// in the text - and the chat is told; an image that could not be read, is
// too large or not an image is refused with the reason. Nothing here fails
// the message: the post goes out with whatever attached, markers for the rest.
func (r *RoomRelay) attachImages(msg InboundMessage) roomAttachments {
	out := roomAttachments{attached: map[int]bool{}}
	if len(msg.Attachments) == 0 {
		return out
	}
	dir := r.imagesDir()
	if dir == "" {
		return out
	}
	lang := r.lang
	over := 0
	for i, a := range msg.Attachments {
		name := strings.TrimSpace(a.Name)
		if name == "" {
			name = string(a.Kind)
		}
		if a.Kind != AttachmentImage {
			if a.Kind == AttachmentFile {
				out.notices = append(out.notices, roomNotImageText(lang, name))
			}
			continue
		}
		data, err := attachmentBytes(a)
		if err == nil && len(out.images) >= imagepkg.MaxAttachmentsPerMessage {
			over++
			continue
		}
		if err == nil {
			var path string
			path, err = imagepkg.SaveAttachment(dir, name, data)
			if err == nil {
				out.images = append(out.images, path)
				out.attached[i] = true
				continue
			}
		}
		out.notices = append(out.notices, roomImageRejectedText(lang, name, attachmentRejectReason(err)))
	}
	if len(out.images) > 0 {
		out.notices = append([]string{roomImagesAttachedText(lang, len(out.images))}, out.notices...)
	}
	if over > 0 {
		out.notices = append(out.notices, roomImagesCapText(lang, over, imagepkg.MaxAttachmentsPerMessage))
	}
	return out
}

// attachmentBytes is the image data of an inbound attachment: the file the
// adapter cached (Telegram, QQ - at most image.MaxAttachmentBytes), else the
// data it decoded (Discord, Feishu, Slack, WeCom). An attachment that names
// only a URL has nothing the relay can fetch (the adapter's credentials are
// not here): the error says so.
func attachmentBytes(a Attachment) ([]byte, error) {
	if path := strings.TrimSpace(a.Path); path != "" {
		f, err := os.Open(path)
		if err != nil {
			return nil, fmt.Errorf("could not read %s: %w", path, err)
		}
		defer f.Close()
		if info, err := f.Stat(); err == nil && info.Size() > imagepkg.MaxAttachmentBytes {
			return nil, imagepkg.ErrAttachmentTooLarge
		}
		data, err := imagepkg.ReadLimited(f, int64(imagepkg.MaxAttachmentBytes))
		if err != nil {
			return nil, imagepkg.ErrAttachmentTooLarge
		}
		return data, nil
	}
	if b64 := strings.TrimSpace(a.DataBase64); b64 != "" {
		data, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			return nil, fmt.Errorf("could not decode the image data: %w", err)
		}
		return data, nil
	}
	return nil, errors.New("the adapter did not fetch the image")
}

// attachmentRejectReason is the chat's words for why an image was refused.
func attachmentRejectReason(err error) string {
	switch {
	case err == nil:
		return "unknown reason"
	case errors.Is(err, imagepkg.ErrAttachmentTooLarge):
		return fmt.Sprintf("larger than %d MB", imagepkg.MaxAttachmentBytes>>20)
	case errors.Is(err, imagepkg.ErrNotImage):
		return "not an image"
	default:
		return err.Error()
	}
}

// postText is the text of the human's IM message as the Room post carries
// it: BuildInboundText without the images that attached (the post's Images
// stand for them - one marker each) - their hint lines would otherwise name
// a temp file and a "remote IM" image the model now simply sees. The
// attachments that did not attach keep their lines.
func postText(msg InboundMessage, attached map[int]bool) string {
	if len(attached) == 0 {
		return BuildInboundText(msg)
	}
	rest := make([]Attachment, 0, len(msg.Attachments))
	for i, a := range msg.Attachments {
		if !attached[i] {
			rest = append(rest, a)
		}
	}
	msg.Attachments = rest
	return BuildInboundText(msg)
}

// markerText is text with one [image] marker per attached image (n) - the
// echo the other bound adapters see, an IM line of a Room post, and the text
// a host without the image bridge posts.
func markerText(text string, n int) string {
	for i := 0; i < n; i++ {
		text = strings.TrimSpace(text + " " + roomImageMarker)
	}
	return text
}

// The relay's image notices, in the chat's language (ToolLangZhCN or
// English), like its other lines.
func roomImagesAttachedText(lang ToolLanguage, n int) string {
	if lang == ToolLangZhCN {
		return fmt.Sprintf("📎 已附带 %d 张图片到你的 Room 消息", n)
	}
	return fmt.Sprintf("📎 %d image(s) attached to your Room post", n)
}

func roomImageRejectedText(lang ToolLanguage, name, reason string) string {
	if lang == ToolLangZhCN {
		return "⚠ 未附带 " + name + "：" + reason
	}
	return "⚠ " + name + " was not attached: " + reason
}

func roomImagesCapText(lang ToolLanguage, dropped, max int) string {
	if lang == ToolLangZhCN {
		return fmt.Sprintf("⚠ %d 张图片未附带：一条消息最多 %d 张", dropped, max)
	}
	return fmt.Sprintf("⚠ %d image(s) not attached: a message carries at most %d", dropped, max)
}

func roomNotImageText(lang ToolLanguage, name string) string {
	if lang == ToolLangZhCN {
		return "⚠ " + name + " 不是图片，未附带（Room 消息只附带图片；它的路径在消息里）"
	}
	return "⚠ " + name + " is not an image - not attached (a Room post carries images only; its path is in the message)"
}
