package image

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

// Message attachments: how an image that rides with a message by path - the
// Room composer's pasted image, an IM photo bridged into the Room - is stored
// under the Room's data dir and read back when a seat is woken with it. The
// bytes go through the same decode and limits as a pasted image on the home
// panel (Decode / FitForModel at turn time); this file is only the place the
// file lives and the rules a reference to it must satisfy, so no second image
// pipeline grows beside the home panel's.

const (
	// MaxAttachmentsPerMessage caps the images one message carries: a paste
	// of more keeps the first ones and the composer / relay says so.
	MaxAttachmentsPerMessage = 4
	// MaxAttachmentBytes is the largest image one attachment may hold.
	MaxAttachmentBytes = 10 << 20
	// AttachmentsDirName is the directory under a Room's data dir that holds
	// its attachments (<room dir>/attachments/<ts>-<name>).
	AttachmentsDirName = "attachments"
	// attachmentNameMax caps the kept part of a name so the file name stays
	// well under the usual 255-byte limit with the timestamp prefix.
	attachmentNameMax = 120
)

var (
	// ErrAttachmentTooLarge: the data is over MaxAttachmentBytes.
	ErrAttachmentTooLarge = errors.New("image is larger than the attachment limit")
	// ErrNotImage: the data is not an image type (by magic bytes) - only
	// images attach; a file, a voice note or an empty buffer does not.
	ErrNotImage = errors.New("not an image")
	// ErrUnsafeAttachmentPath: a reference that leaves the attachments
	// directory ("..", an absolute path elsewhere, a symlink, a directory).
	// The caller keeps the message and degrades the image to its marker.
	ErrUnsafeAttachmentPath = errors.New("attachment path is outside the attachments directory")
)

// AttachmentsDir is the attachments directory of a Room data dir.
func AttachmentsDir(roomDir string) string {
	return filepath.Join(roomDir, AttachmentsDirName)
}

// ValidateAttachment reports whether data may be stored as a message
// attachment: an image by magic bytes, at most MaxAttachmentBytes. A nil
// error does not decode pixels - the seat's turn does that (image.ReadFile,
// the home panel's path) and reports a corrupt file there.
func ValidateAttachment(data []byte) error {
	if len(data) == 0 {
		return ErrNotImage
	}
	if len(data) > MaxAttachmentBytes {
		return fmt.Errorf("%w: %d bytes (max %d)", ErrAttachmentTooLarge, len(data), MaxAttachmentBytes)
	}
	if DetectMIME(data) == "" {
		return ErrNotImage
	}
	return nil
}

// SaveAttachment writes data as a new attachment under dir - the attachments
// directory (AttachmentsDir), created when missing, 0700 - as
// "<unix-nanos>-<4 random bytes>-<name>", 0600, where name is sanitized to a
// bare file name with the extension the bytes say (a clipboard "image.png"
// that is a JPEG is saved as .jpg). It returns the absolute path, or
// ValidateAttachment's error for data that may not attach.
func SaveAttachment(dir, name string, data []byte) (string, error) {
	if err := ValidateAttachment(data); err != nil {
		return "", err
	}
	if strings.TrimSpace(dir) == "" {
		return "", errors.New("attachment directory is empty")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("attachment directory %s: %w", dir, err)
	}
	if err := os.MkdirAll(abs, 0o700); err != nil {
		return "", fmt.Errorf("creating attachments dir %s: %w", abs, err)
	}
	var suffix [4]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return "", fmt.Errorf("attachment name: %w", err)
	}
	file := fmt.Sprintf("%d-%s-%s", time.Now().UnixNano(), hex.EncodeToString(suffix[:]), SanitizeAttachmentName(name, DetectMIME(data)))
	path := filepath.Join(abs, file)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return "", fmt.Errorf("writing attachment %s: %w", path, err)
	}
	return path, nil
}

// SanitizeAttachmentName reduces a suggested name to a bare file name: both
// path separators are taken as boundaries (only the last element survives, so
// no ".." or directory part remains), control characters go, a leading or
// trailing dot is trimmed (no hidden file, no ".."), an empty result is
// "image", and the extension is the image type's - added when missing,
// replaced when it names another type. Long stems are cut so the timestamp
// prefix still fits a file name.
func SanitizeAttachmentName(name, mime string) string {
	name = strings.ReplaceAll(name, "\\", "/")
	name = name[strings.LastIndex(name, "/")+1:]
	name = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	name = strings.Trim(name, ".")
	if name == "" {
		name = "image"
	}
	ext := filepath.Ext(name)
	if want := ExtensionForMIME(mime); !strings.EqualFold(ext, want) {
		name = strings.TrimSuffix(name, ext) + want
	}
	if len(name) > attachmentNameMax {
		// Cut the stem at a rune boundary so the extension and the timestamp
		// prefix still fit a file name.
		ext := filepath.Ext(name)
		stem := name[:len(name)-len(ext)]
		for len(stem) > 0 && len(stem) > attachmentNameMax-len(ext) {
			_, size := utf8.DecodeLastRuneInString(stem)
			if size == 0 {
				break
			}
			stem = stem[:len(stem)-size]
		}
		name = stem + ext
	}
	return name
}

// ResolveAttachment is the readable path of an attachment reference under the
// attachments directory dir (AttachmentsDir): an absolute path inside dir (or
// a bare file name / relative path, taken as relative to it) with no ".."
// segment, naming a regular file - never a symlink or a directory - of at
// most MaxAttachmentBytes. Anything else is ErrUnsafeAttachmentPath,
// ErrAttachmentTooLarge or the read error: the caller keeps the message and
// degrades the image to its marker with a notice. Reading the bytes is the
// turn's job (image.ReadFile).
func ResolveAttachment(dir, path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", ErrUnsafeAttachmentPath
	}
	// Before any cleaning: a reference that names a parent at all is refused,
	// whichever way it would resolve.
	for _, part := range strings.FieldsFunc(path, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			return "", ErrUnsafeAttachmentPath
		}
	}
	root, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("attachments dir %s: %w", dir, err)
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(root, path)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", fmt.Errorf("%w: %s", ErrUnsafeAttachmentPath, path)
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: %s", ErrUnsafeAttachmentPath, path)
	}
	info, err := os.Lstat(abs)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%w: %s is not a regular file", ErrUnsafeAttachmentPath, abs)
	}
	if info.Size() > MaxAttachmentBytes {
		return "", fmt.Errorf("%w: %s is %d bytes (max %d)", ErrAttachmentTooLarge, abs, info.Size(), MaxAttachmentBytes)
	}
	return abs, nil
}
