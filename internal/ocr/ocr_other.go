//go:build !darwin && !linux && !windows

package ocr

import (
	"context"
	"fmt"
)

func available() bool { return false }

func recognizeFile(context.Context, string) ([]Line, error) {
	return nil, fmt.Errorf("ocr is not available on this platform")
}
