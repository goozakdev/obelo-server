//go:build windows

package playback

import (
	"errors"
	"syscall"
)

const (
	errorSharingViolation syscall.Errno = 32
	errorLockViolation    syscall.Errno = 33
)

// isTransientReadErr reports whether err is a read failure that clears by itself.
// On Windows a file being renamed into place, or held by a scanner, briefly fails
// to open with access-denied, sharing-violation or lock-violation (the class Go's
// own toolchain retries).
func isTransientReadErr(err error) bool {
	var errno syscall.Errno
	if !errors.As(err, &errno) {
		return false
	}
	switch errno {
	case syscall.ERROR_ACCESS_DENIED, errorSharingViolation, errorLockViolation:
		return true
	}
	return false
}
