package peers

import (
	"errors"
	"strings"

	"github.com/topcheer/ggcode/internal/debug"
	imagepkg "github.com/topcheer/ggcode/internal/image"
)

// Images on Room messages (owner request 2027-01-02): a post may carry image
// attachments by path - a pasted image in the Room composer, an IM photo the
// relay bridged - stored under the Room's attachments directory through the
// same image package the home panel's paste uses. The fleet posts them like
// text (HumanSayImages), persists them with the message and hands them to
// every seat the post wakes as that turn's image input (ImageRunner); every
// other reader sees one ImageMarker per attachment (MarkerText).

// ImageRunner is a Runner whose seat takes images with a turn: the fleet
// calls SubmitImages when the post that woke the seat carries attachments -
// the runner turns the paths into the same image input a pasted image gets on
// the home panel, and degrades an unreadable one to the marker with a notice.
// A Runner without it is woken with the text (the markers) only.
type ImageRunner interface {
	Runner
	SubmitImages(text string, images []string) error
}

// RoomDir is the fleet's Room data directory (room.jsonl, agents.json, the
// attachments): where the composer and the IM relay save a message's images.
func (f *Fleet) RoomDir() string {
	if f == nil {
		return ""
	}
	return f.roomDir
}

// HumanSayImages posts to the Room as the human with image attachments: the
// composer's path (the RoomView's paste) and the IM relay's. The paths are
// checked against the Room's attachments directory (image.ResolveAttachment:
// no "..", nothing outside it, a regular file) - a reference that fails is
// dropped with a debug line and never blocks the post; more than
// image.MaxAttachmentsPerMessage keeps the first ones and posts a notice
// row. An empty text is allowed when images ride along (every reader renders
// the message through MarkerText).
func (f *Fleet) HumanSayImages(text string, images []string) (Message, error) {
	text, images, dropped := f.vetImages(strings.TrimSpace(text), images)
	if text == "" && len(images) == 0 {
		return Message{}, errors.New("peers: a post needs text or an image")
	}
	m, err := f.room.PostImages(Human, text, images)
	if err != nil {
		return m, err
	}
	f.imagesNotice(dropped)
	return m, nil
}

// HumanReplyImages is HumanSayImages for the human's answer to question
// replyTo (the IM reply path): threaded under the question like Room.PostReply.
func (f *Fleet) HumanReplyImages(text string, images []string, replyTo int64) (Message, error) {
	text, images, dropped := f.vetImages(strings.TrimSpace(text), images)
	if text == "" && len(images) == 0 {
		return Message{}, errors.New("peers: a reply needs text or an image")
	}
	m, err := f.room.ReplyImages(Human, text, images, replyTo)
	if err != nil {
		return m, err
	}
	f.imagesNotice(dropped)
	return m, nil
}

// The system rows a post earns when it named images that did not ride along:
// more than a message carries, or a reference that is not a readable file
// under the attachments directory.
const (
	imagesCapNoticeRow = "%d image(s) were not attached: a message carries at most %d"
	imagesInvalidRow   = "%d image(s) were not attached: the file could not be read"
)

// droppedImages is how many image references a post lost, and why.
type droppedImages struct {
	capped  int // over image.MaxAttachmentsPerMessage
	invalid int // not a readable attachment under the Room's dir
}

func (d droppedImages) total() int { return d.capped + d.invalid }

// vetImages is the post-time check of a human post's image references: each
// must resolve under the Room's attachments directory (invalid otherwise),
// and the list is capped at image.MaxAttachmentsPerMessage. It returns the
// text, the kept paths and what was dropped.
func (f *Fleet) vetImages(text string, images []string) (string, []string, droppedImages) {
	if len(images) == 0 {
		return text, nil, droppedImages{}
	}
	dir := imagepkg.AttachmentsDir(f.roomDir)
	kept := make([]string, 0, min(len(images), imagepkg.MaxAttachmentsPerMessage))
	var dropped droppedImages
	seen := map[string]bool{}
	for _, p := range images {
		p = strings.TrimSpace(p)
		switch {
		case p == "" || seen[p]:
			// Nothing, or the same image named twice: not a lost image.
		case len(kept) == imagepkg.MaxAttachmentsPerMessage:
			dropped.capped++
			debug.Log("peers", "room post image %s dropped: a message carries at most %d", p, imagepkg.MaxAttachmentsPerMessage)
		default:
			resolved, err := imagepkg.ResolveAttachment(dir, p)
			if err != nil {
				dropped.invalid++
				debug.Log("peers", "room post image %s dropped: %v", p, err)
				continue
			}
			seen[p] = true
			kept = append(kept, resolved)
		}
	}
	return text, kept, dropped
}

// imagesNotice posts the rows for the images a post lost.
func (f *Fleet) imagesNotice(dropped droppedImages) {
	if dropped.capped > 0 {
		f.notice(f.trf(imagesCapNoticeRow, dropped.capped, imagepkg.MaxAttachmentsPerMessage))
	}
	if dropped.invalid > 0 {
		f.notice(f.trf(imagesInvalidRow, dropped.invalid))
	}
}

// ImagesFor is the image paths the woken seat receives with its turn: those
// of the post that woke it first, then those of every unread message that
// addresses it (a mention it has not consumed yet). The other unread
// messages are markers in the digest text. Capped at
// image.MaxAttachmentsPerMessage, deduplicated, in order.
func ImagesFor(member string, trigger Message, unread []Message, resolve func(string) (string, bool)) []string {
	seen := map[string]bool{}
	var out []string
	add := func(m Message) {
		for _, p := range m.Images {
			p = strings.TrimSpace(p)
			if p == "" || seen[p] || len(out) == imagepkg.MaxAttachmentsPerMessage {
				continue
			}
			seen[p] = true
			out = append(out, p)
		}
	}
	add(trigger)
	for _, m := range unread {
		if m.ID != trigger.ID && addressedBy(m, member, resolve) {
			add(m)
		}
	}
	return out
}

// submitRunner hands the turn to the runner: with images through ImageRunner
// when it has one (the same image input a pasted image gets on the home
// panel), otherwise - no images, or a runner that cannot take them - the text
// alone, which carries the markers.
func submitRunner(r Runner, text string, images []string) error {
	if len(images) > 0 {
		if ir, ok := r.(ImageRunner); ok {
			return ir.SubmitImages(text, images)
		}
	}
	return r.Submit(text)
}
