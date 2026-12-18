//go:build !unix && !windows

package util

func TryFileLock(lockPath string) (func(), error) { return func() {}, nil }

func FileLock(lockPath string) (func(), error) {
	return func() {}, nil
}
