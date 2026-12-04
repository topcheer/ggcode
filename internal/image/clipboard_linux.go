//go:build linux

package image

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"
)

// ReadClipboard returns the first image on the clipboard. New callers that
// want every image (several files copied in a file manager) use
// ReadClipboardImages.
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

// ReadClipboardImages returns every image the clipboard carries, capped at
// MaxClipboardImages. Wayland / X11 selections have a single item, so a
// bitmap paste is one image; several files copied in a file manager arrive
// as a text/uri-list and every image file in it is attached.
func ReadClipboardImages() ([]Image, error) {
	wlPasteAvailable := commandAvailable("wl-paste")
	xclipAvailable := commandAvailable("xclip")

	if wlPasteAvailable {
		if img, err := readClipboardWithMIMEProbe("wl-paste", []string{"--type"}); err == nil {
			return []Image{img}, nil
		} else if err != nil && err != ErrClipboardImageUnavailable {
			return nil, err
		}
	}

	if xclipAvailable {
		if img, err := readClipboardWithMIMEProbe("xclip", []string{"-selection", "clipboard", "-t"}); err == nil {
			return []Image{img}, nil
		} else if err != nil && err != ErrClipboardImageUnavailable {
			return nil, err
		}
	}

	if imgs, err := readClipboardURIListImages(wlPasteAvailable, xclipAvailable); err != nil {
		return nil, err
	} else if len(imgs) > 0 {
		return imgs, nil
	}

	if !wlPasteAvailable && !xclipAvailable {
		return nil, linuxClipboardToolsMissingError()
	}
	return nil, linuxClipboardImageUnavailableError(wlPasteAvailable, xclipAvailable)
}

// clipboardURIListTypes are the selections a file manager publishes for
// "copy N files"; text/uri-list is the freedesktop one and carries one
// file:// URL per line, x-special/gnome-copied-files prefixes it with a
// "copy" action line.
var clipboardURIListTypes = []string{"text/uri-list", "x-special/gnome-copied-files"}

func readClipboardURIListImages(wlPasteAvailable, xclipAvailable bool) ([]Image, error) {
	for _, typ := range clipboardURIListTypes {
		var (
			data []byte
			err  error
		)
		if wlPasteAvailable {
			data, err = runClipboardCommand("wl-paste", "--type", typ)
		}
		if err != nil && xclipAvailable {
			data, err = runClipboardCommand("xclip", "-selection", "clipboard", "-t", typ, "-o")
		}
		if err != nil {
			continue
		}
		paths := parseClipboardURIList(string(data))
		if len(paths) == 0 {
			continue
		}
		var images = make([]Image, 0, len(paths))
		for _, p := range paths {
			if len(images) >= MaxClipboardImages {
				break
			}
			// A copied folder / PDF / whatever among the files is not an
			// image: skip it rather than fail the whole paste.
			if img, err := ReadFile(p); err == nil {
				images = append(images, img)
			}
		}
		if len(images) > 0 {
			return images, nil
		}
	}
	return nil, nil
}

// parseClipboardURIList extracts local file paths from a text/uri-list (or the
// gnome "copy\nfile://..." variant), percent-decoding each path and dropping
// non-file URLs and comment lines.
func parseClipboardURIList(raw string) []string {
	var paths []string
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || line == "copy" || line == "cut" {
			continue
		}
		if !strings.HasPrefix(line, "file://") {
			continue
		}
		p, err := url.PathUnescape(strings.TrimPrefix(line, "file://"))
		if err != nil || p == "" {
			continue
		}
		paths = append(paths, p)
	}
	return paths
}

func linuxClipboardToolsMissingError() error {
	sessionType := strings.ToLower(strings.TrimSpace(os.Getenv("XDG_SESSION_TYPE")))
	switch sessionType {
	case "wayland":
		return fmt.Errorf("clipboard image paste on Wayland requires the wl-clipboard package (wl-paste). Install wl-clipboard, then try again")
	case "x11":
		return fmt.Errorf("clipboard image paste on X11 requires xclip. Install xclip, then try again")
	default:
		return fmt.Errorf("clipboard image paste on Linux requires the wl-clipboard package (Wayland) or xclip (X11). Install wl-clipboard or xclip, then try again")
	}
}

func linuxClipboardImageUnavailableError(wlPasteAvailable, xclipAvailable bool) error {
	availableTypes := linuxClipboardTypes(wlPasteAvailable, xclipAvailable)
	if len(availableTypes) == 0 {
		return fmt.Errorf("clipboard does not contain a supported image. Copy a PNG, JPEG, GIF, or WebP image and try again")
	}
	return fmt.Errorf("clipboard does not contain a supported image. Available clipboard types: %s. Supported image types: %s", strings.Join(availableTypes, ", "), strings.Join(clipboardImageMIMEs, ", "))
}

func linuxClipboardTypes(wlPasteAvailable, xclipAvailable bool) []string {
	if wlPasteAvailable {
		if types := listClipboardTypes("wl-paste", "--list-types"); len(types) > 0 {
			return types
		}
	}
	if xclipAvailable {
		if types := listClipboardTypes("xclip", "-selection", "clipboard", "-t", "TARGETS", "-o"); len(types) > 0 {
			return types
		}
	}
	return nil
}

func listClipboardTypes(name string, args ...string) []string {
	out, err := runClipboardCommand(name, args...)
	if err != nil {
		return nil
	}
	return parseClipboardTypes(string(out))
}

func parseClipboardTypes(raw string) []string {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(fields))
	types := make([]string, 0, len(fields))
	for _, field := range fields {
		field = strings.TrimSpace(field)
		if field == "" || seen[field] {
			continue
		}
		seen[field] = true
		types = append(types, field)
	}
	return types
}

func readClipboardWithMIMEProbe(command string, argsPrefix []string) (Image, error) {
	if !commandAvailable(command) {
		return Image{}, ErrClipboardImageUnavailable
	}

	for _, mime := range clipboardImageMIMEs {
		args := append(append([]string{}, argsPrefix...), mime)
		args = append(args, clipboardOutputArgs(command)...)
		data, err := runClipboardCommand(command, args...)
		if err != nil {
			continue
		}
		img, err := decodeClipboardImageData(data)
		if err == nil {
			return img, nil
		}
	}
	return Image{}, ErrClipboardImageUnavailable
}

func clipboardOutputArgs(command string) []string {
	switch command {
	case "wl-paste":
		return nil
	default:
		return []string{"-o"}
	}
}

func runClipboardCommand(name string, args ...string) ([]byte, error) {

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, commandOutputError("reading clipboard image", err, stderr.Bytes())
	}
	if err := cmd.Start(); err != nil {
		return nil, commandOutputError("reading clipboard image", err, stderr.Bytes())
	}
	const clipHardCap = 64 << 20
	capped := io.LimitReader(stdout, clipHardCap+1)
	data, rerr := io.ReadAll(capped)
	werr := cmd.Wait()
	if rerr != nil {
		return nil, commandOutputError("reading clipboard image", rerr, stderr.Bytes())
	}
	if int64(len(data)) > clipHardCap {
		return nil, fmt.Errorf("clipboard image exceeds %d bytes", clipHardCap)
	}
	if werr != nil {
		return nil, commandOutputError("reading clipboard image", werr, stderr.Bytes())
	}
	return data, nil
}
