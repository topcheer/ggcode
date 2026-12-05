//go:build darwin

package tool

import (
	"regexp"
)

var desktopRefLineRe = regexp.MustCompile(`(@d\d+)\s+\S+`)
