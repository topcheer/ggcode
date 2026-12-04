//go:build windows

package image

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ReadClipboard returns the first image on the clipboard. New callers that
// want every image (several files copied in Explorer) use ReadClipboardImages.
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
// MaxClipboardImages: a bitmap paste is one image; a FileDropList (files
// copied in Explorer) yields every image file in the list. Non-image files in
// the list are skipped. Nothing usable -> ErrClipboardImageUnavailable.
func ReadClipboardImages() ([]Image, error) {
	tmpDir, err := os.MkdirTemp("", "ggcode-clipboard-*")
	if err != nil {
		return nil, fmt.Errorf("creating temp dir: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	names, err := writeWindowsClipboardImages(tmpDir)
	if err != nil {
		return nil, err
	}
	var images = make([]Image, 0, len(names))
	for _, name := range names {
		img, err := ReadFile(filepath.Join(tmpDir, name))
		if err != nil {
			return nil, fmt.Errorf("clipboard item %s: %w", name, err)
		}
		images = append(images, img)
	}
	if len(images) == 0 {
		return nil, ErrClipboardImageUnavailable
	}
	return images, nil
}

// writeWindowsClipboardImages materialises the clipboard's images into outDir
// and returns their file names in clipboard order.
//
// Exit codes: 0 ok, 3 nothing usable on the clipboard, 4 bitmap present but
// unreadable, 5 copying a dropped file failed.
func writeWindowsClipboardImages(outDir string) ([]string, error) {
	output, err := runPowerShell(windowsClipboardImageScript(outDir))
	if err == nil {
		var names []string
		sc := bufio.NewScanner(strings.NewReader(string(output)))
		for sc.Scan() {
			if name := strings.TrimSpace(sc.Text()); name != "" {
				names = append(names, name)
			}
		}
		return names, sc.Err()
	}
	var exitErr *exec.ExitError
	if ok := errors.As(err, &exitErr); ok {
		switch exitErr.ExitCode() {
		case 3:
			return nil, ErrClipboardImageUnavailable
		case 4:
			return nil, fmt.Errorf("clipboard contains an image in an unsupported format")
		case 5:
			return nil, commandOutputError("copying clipboard file drop", err, output)
		}
	}
	return nil, commandOutputError("reading clipboard image", err, output)
}

func windowsClipboardImageScript(outDir string) string {
	quotedOutDir := escapePowerShellSingleQuoted(outDir)
	return strings.Join([]string{
		"Add-Type -AssemblyName System.Windows.Forms",
		"Add-Type -AssemblyName System.Drawing",
		"if ([System.Windows.Forms.Clipboard]::ContainsImage()) {",
		"  $img = [System.Windows.Forms.Clipboard]::GetImage()",
		"  if ($null -eq $img) { exit 4 }",
		"  try {",
		fmt.Sprintf("    $img.Save((Join-Path '%s' 'item-0.png'), [System.Drawing.Imaging.ImageFormat]::Png)", quotedOutDir),
		"  } finally {",
		"    $img.Dispose()",
		"  }",
		"  Write-Output 'item-0.png'",
		"  exit 0",
		"}",
		// Files copied in Explorer: every image file in the drop list becomes
		// an attachment (the pre-multi-image script stopped after the first).
		"if ([System.Windows.Forms.Clipboard]::ContainsFileDropList()) {",
		"  $n = 0",
		"  foreach ($file in [System.Windows.Forms.Clipboard]::GetFileDropList()) {",
		"    if ([string]::IsNullOrWhiteSpace($file)) { continue }",
		"    $ext = [System.IO.Path]::GetExtension($file).ToLowerInvariant()",
		"    if (@('.png', '.jpg', '.jpeg', '.gif', '.webp') -contains $ext) {",
		"      try {",
		fmt.Sprintf("        $name = 'item-' + $n + $ext; Copy-Item -LiteralPath $file -Destination (Join-Path '%s' $name) -Force -ErrorAction Stop; Write-Output $name", quotedOutDir),
		"      } catch { exit 5 }",
		"      $n++",
		fmt.Sprintf("      if ($n -ge %d) { break }", MaxClipboardImages),
		"    }",
		"  }",
		"  if ($n -gt 0) { exit 0 }",
		"}",
		"exit 3",
	}, "; ")
}

func runPowerShell(script string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, name := range []string{"powershell", "pwsh"} {
		if !commandAvailable(name) {
			continue
		}
		cmd := exec.CommandContext(ctx, name, "-NoProfile", "-NonInteractive", "-STA", "-Command", script)
		output, err := cmd.CombinedOutput()
		if err == nil {
			return output, nil
		}
		return output, err
	}
	return nil, fmt.Errorf("PowerShell is not available")
}

func escapePowerShellSingleQuoted(value string) string {
	return strings.ReplaceAll(value, "'", "''")
}
