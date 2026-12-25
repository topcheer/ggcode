//go:build darwin && cgo

package screencap

import "github.com/topcheer/ggcode/internal/screen/mac"

// The helper copy is placed under the same boot-disk rule that keeps
// in-process ScreenCaptureKit safe (#6316): replayd's sandbox must be able
// to read the executable it reconnects to.
func init() { bootDiskFn = mac.BootDiskPath }
