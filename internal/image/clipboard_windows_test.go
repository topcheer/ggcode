//go:build windows

package image

import (
	"strings"
	"testing"
)

func TestWindowsClipboardScriptSupportsImageFileDropList(t *testing.T) {
	script := windowsClipboardImageScript(`C:\Temp\ggcode clip`)
	for _, want := range []string{
		"ContainsImage()",
		"ContainsFileDropList()",
		"Copy-Item -LiteralPath $file",
		".webp",
		// every image file in the drop list is attached, not just the first
		"$n++",
		"if ($n -ge 16) { break }",
		"Write-Output $name",
		`'C:\Temp\ggcode clip'`,
		"item-0.png",
	} {
		if !strings.Contains(script, want) {
			t.Fatalf("script missing %q: %s", want, script)
		}
	}
	// The old script exited 0 right after the first copy; the multi-image one
	// must only exit 0 after the loop saw at least one image.
	if i, j := strings.Index(script, "Copy-Item"), strings.Index(script, "exit 0"); j >= 0 && j < i {
		t.Fatalf("an 'exit 0' precedes the drop-list copy loop: %s", script)
	}
}
