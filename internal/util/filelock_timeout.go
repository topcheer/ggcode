package util

import (
	"errors"
	"time"
)

var fileLockTimeout = 10 * time.Second

const fileLockRetryInterval = 10 * time.Millisecond

var errFileLockTimeout = errors.New("file lock busy: holder did not release within timeout")

// ErrLockBusy is returned by TryFileLock when another process holds the
// lock right now. Exposed (unlike errFileLockTimeout) because callers use it
// as a signal, not a failure: the sessionidx loopback transport turns it into
// "a leader already exists, stay a client".
var ErrLockBusy = errors.New("file lock busy: held by another process")

func acquireWithRetry(try func() error) error {
	deadline := time.Now().Add(fileLockTimeout)
	for {
		err := try()
		if err == nil {
			return nil
		}
		if !isLockBusy(err) {
			return err
		}
		if time.Now().After(deadline) {
			return errFileLockTimeout
		}
		time.Sleep(fileLockRetryInterval)
	}
}
