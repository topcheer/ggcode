//go:build windows

package sessionidx

import "path/filepath"

// NewTransport builds the platform-default leader transport rooted at
// baseDir. On Windows the endpoint is a loopback listener whose ephemeral
// port is published at baseDir/idxd.discovery; idxd.discovery.lock is the
// leader-election slot and idxd.discovery.token (0600) holds the per-run
// bearer token clients must present.
func NewTransport(baseDir string) Transport {
	disc := filepath.Join(baseDir, "idxd.discovery")
	return &LoopbackTransport{
		discPath:  disc,
		lockPath:  disc + ".lock",
		tokenPath: disc + ".token",
	}
}
