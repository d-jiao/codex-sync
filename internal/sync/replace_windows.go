package sync

import (
	"errors"
	"os"
	"syscall"
	"time"
)

const (
	errorSharingViolation = syscall.Errno(32)
	errorLockViolation    = syscall.Errno(33)
)

// replaceFile moves src over dst. Windows refuses while another process holds
// either file open, which virus scanners and indexers do for a moment right
// after a file is written, so those errors are retried for about a second.
func replaceFile(src, dst string) error {
	delay := 20 * time.Millisecond
	for attempt := 0; ; attempt++ {
		err := os.Rename(src, dst)
		if err == nil || attempt == 6 || !isTransientLock(err) {
			return err
		}
		time.Sleep(delay)
		delay *= 2
	}
}

func isTransientLock(err error) bool {
	return errors.Is(err, errorSharingViolation) || errors.Is(err, errorLockViolation) ||
		errors.Is(err, syscall.ERROR_ACCESS_DENIED)
}
