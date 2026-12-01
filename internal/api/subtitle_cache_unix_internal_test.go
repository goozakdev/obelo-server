//go:build !windows

package api

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestWholeSubtitleVTTCancelsWhenNoWaiterRemains: once every waiter has gone the
// ffmpeg extraction is killed rather than reading the whole file for nobody.
func TestWholeSubtitleVTTCancelsWhenNoWaiterRemains(t *testing.T) {
	sctx, dir := fakeSubtitleSession(t, "echo $$ > \"$(dirname \"$0\")/pid\"\nexec sleep 30\n")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		_, err := wholeSubtitleVTT(ctx, sctx, "s1")
		done <- err
	}()
	var pid int
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if b, err := os.ReadFile(filepath.Join(dir, "pid")); err == nil {
			if p, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
				pid = p
				break
			}
		}
	}
	if pid == 0 {
		t.Fatal("fake ffmpeg never started")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want Canceled", err)
	}
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if syscall.Kill(pid, 0) != nil {
			return
		}
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	t.Fatal("extraction still running after its last waiter left")
}
