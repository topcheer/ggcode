package agent

import (
	"sync"
)

var (
	goModVersionMu    sync.Mutex
	goMod122PlusCache = make(map[string]bool)
)

type loopCaptureInstance struct {
	posStr   string
	varName  string
	loopType string
	kind     string
	funcName string
}
