//go:build windows

package playback

import (
	"errors"
	"fmt"
	"io/fs"
	"syscall"
	"testing"
)

func TestIsTransientReadErrClassifiesWindowsErrnos(t *testing.T) {
	pathErr := func(e error) error { return &fs.PathError{Op: "open", Path: "segment000.ts", Err: e} }
	for _, tc := range []struct {
		name string
		err  error
		want bool
	}{
		{"access denied", pathErr(syscall.Errno(5)), true},
		{"sharing violation", pathErr(syscall.Errno(32)), true},
		{"lock violation", pathErr(syscall.Errno(33)), true},
		{"wrapped access denied", fmt.Errorf("read: %w", pathErr(syscall.Errno(5))), true},
		{"file not found", pathErr(syscall.Errno(2)), false},
		{"plain error", errors.New("boom"), false},
		{"nil", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := isTransientReadErr(tc.err); got != tc.want {
				t.Fatalf("isTransientReadErr(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}
