package tui

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/topcheer/ggcode/internal/image"
	"github.com/topcheer/ggcode/internal/provider"
)

func loadClipboardImages() ([]imageAttachedMsg, error) {
	imgs, err := image.ReadClipboardImages()
	if err != nil {
		return nil, err
	}
	return persistClipboardImages(imgs)
}

// persistClipboardImages turns decoded clipboard images into attachments, one
// per image (a multi-select copy in Finder / Photos yields several).
func persistClipboardImages(imgs []image.Image) ([]imageAttachedMsg, error) {
	msgs := make([]imageAttachedMsg, 0, len(imgs))
	for _, img := range imgs {
		filename, err := newClipboardImageFilename(img.MIME)
		if err != nil {
			return nil, err
		}
		sourcePath, err := persistAttachedImage(filename, img)
		if err != nil {
			return nil, err
		}
		msgs = append(msgs, imageAttachedMsg{
			placeholder: image.Placeholder(filename, img),
			img:         img,
			filename:    filename,
			sourcePath:  sourcePath,
		})
	}
	return msgs, nil
}

// newClipboardImageFilename returns a fresh name for an attached image, with
// the extension of its actual format: the file is handed on by this name.
func newClipboardImageFilename(mime string) (string, error) {
	var suffix [4]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return "", fmt.Errorf("generating clipboard image filename: %w", err)
	}
	return "ggcode-image-" + hex.EncodeToString(suffix[:]) + image.ExtensionForMIME(mime), nil
}

func persistAttachedImage(filename string, img image.Image) (string, error) {
	cacheDir := filepath.Join(os.TempDir(), "ggcode-images")
	if err := os.MkdirAll(cacheDir, 0o700); err != nil {
		return "", fmt.Errorf("creating image cache dir: %w", err)
	}
	path := filepath.Join(cacheDir, filepath.Base(filename))
	if err := os.WriteFile(path, img.Data, 0o600); err != nil {
		return "", fmt.Errorf("writing attached image: %w", err)
	}
	return path, nil
}

func cleanupOldTempImages() {
	cacheDir := filepath.Join(os.TempDir(), "ggcode-images")
	entries, err := os.ReadDir(cacheDir)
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
			os.Remove(filepath.Join(cacheDir, e.Name()))
		}
	}
}

func buildWebchatImageAttachment(blk provider.ContentBlock) (imageAttachedMsg, error) {
	data, err := base64.StdEncoding.DecodeString(blk.ImageData)
	if err != nil {
		return imageAttachedMsg{}, fmt.Errorf("decoding image data: %w", err)
	}
	img, err := image.Decode(data)
	if err != nil {
		return imageAttachedMsg{}, fmt.Errorf("decoding image: %w", err)
	}
	filename, err := newClipboardImageFilename(img.MIME)
	if err != nil {
		return imageAttachedMsg{}, err
	}
	sourcePath, err := persistAttachedImage(filename, img)
	if err != nil {
		return imageAttachedMsg{}, err
	}
	return imageAttachedMsg{
		placeholder: image.Placeholder(filename, img),
		img:         img,
		filename:    filename,
		sourcePath:  sourcePath,
	}, nil
}
