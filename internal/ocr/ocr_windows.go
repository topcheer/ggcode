//go:build windows

package ocr

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// Windows: Windows.Media.Ocr through Windows PowerShell 5.1 (PowerShell 7
// cannot load WinRT). Zero cgo; needs the OCR language pack for the user's
// profile languages (Settings > Time & language > Language > Optical
// character recognition). Any failure is reported as "no OCR data".

const winOcrScript = `
$ErrorActionPreference = 'Stop'
try {
  Add-Type -AssemblyName System.Runtime.WindowsRuntime
  $null = [Windows.Storage.StorageFile, Windows.Storage, ContentType=WindowsRuntime]
  $null = [Windows.Media.Ocr.OcrEngine, Windows.Foundation, ContentType=WindowsRuntime]
  $null = [Windows.Graphics.Imaging.BitmapDecoder, Windows.Graphics, ContentType=WindowsRuntime]
  $null = [Windows.Graphics.Imaging.SoftwareBitmap, Windows.Graphics, ContentType=WindowsRuntime]
  $asTaskGeneric = ([System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object {
    $_.Name -eq 'AsTask' -and $_.GetParameters().Count -eq 1 -and $_.GetParameters()[0].ParameterType.Name -eq 'IAsyncOperation` + "`" + `1' })[0]
  function Await($op, $type) {
    $t = $asTaskGeneric.MakeGenericMethod($type).Invoke($null, @($op))
    $t.Wait(-1) | Out-Null
    $t.Result
  }
  $file = Await ([Windows.Storage.StorageFile]::GetFileFromPathAsync('__PATH__')) ([Windows.Storage.StorageFile])
  $stream = Await ($file.OpenAsync(0)) ([Windows.Storage.Streams.IRandomAccessStream])
  $decoder = Await ([Windows.Graphics.Imaging.BitmapDecoder]::CreateAsync($stream)) ([Windows.Graphics.Imaging.BitmapDecoder])
  $bitmap = Await ($decoder.GetSoftwareBitmapAsync()) ([Windows.Graphics.Imaging.SoftwareBitmap])
  $engine = [Windows.Media.Ocr.OcrEngine]::TryCreateFromUserProfileLanguages()
  if (-not $engine) { Write-Output '{"error":"no OCR language pack for the profile languages"}'; exit 0 }
  $result = Await ($engine.RecognizeAsync($bitmap)) ([Windows.Media.Ocr.OcrResult])
  $words = @()
  foreach ($line in $result.Lines) { foreach ($w in $line.Words) {
    $r = $w.BoundingRect
    $words += @{ text = $w.Text; x = $r.X; y = $r.Y; w = $r.Width; h = $r.Height }
  } }
  @{ words = $words } | ConvertTo-Json -Depth 4 -Compress
} catch { Write-Output ('{"error":"' + ($_.Exception.Message -replace '"','''') + '"}'); exit 0 }
`

func available() bool { return true }

func recognizeFile(ctx context.Context, path string) ([]Line, error) {
	script := strings.ReplaceAll(winOcrScript, "__PATH__", strings.ReplaceAll(path, "'", "''"))
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, "powershell", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("windows ocr: %w: %s", err, strings.TrimSpace(string(out)))
	}
	var res struct {
		Error string `json:"error"`
		Words []struct {
			Text string  `json:"text"`
			X    float64 `json:"x"`
			Y    float64 `json:"y"`
			W    float64 `json:"w"`
			H    float64 `json:"h"`
		} `json:"words"`
	}
	if err := json.Unmarshal(trimOutput(out), &res); err != nil {
		return nil, fmt.Errorf("windows ocr: decode: %w", err)
	}
	if res.Error != "" {
		return nil, fmt.Errorf("windows ocr: %s", res.Error)
	}
	words := make([]Line, 0, len(res.Words))
	for _, w := range res.Words {
		words = append(words, Line{Text: w.Text, X: w.X, Y: w.Y, W: w.W, H: w.H})
	}
	return GroupWordsByLine(words), nil
}
