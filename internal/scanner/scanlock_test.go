package scanner

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// gateStore wraps statefulStore so a test can see exactly when the terminal
// status is written, hold it back, and count the running marks.
type gateStore struct {
	*statefulStore
	finished   chan struct{} // closed when MarkScanFinished is entered (after the gate)
	gate       chan struct{} // MarkScanFinished waits for this when non-nil
	runningN   atomic.Int32  // MarkScanRunning + MarkScanRunningScope calls
	finishOnce sync.Once
}

func newGateStore(root string) *gateStore {
	return &gateStore{statefulStore: newStatefulStore(root), finished: make(chan struct{})}
}

func (g *gateStore) MarkScanRunning(string) error {
	g.runningN.Add(1)
	return nil
}

func (g *gateStore) MarkScanRunningScope(string, string) error {
	g.runningN.Add(1)
	return nil
}

func (g *gateStore) MarkScanFinished(string, int, int) error {
	if g.gate != nil {
		<-g.gate
	}
	g.finishOnce.Do(func() { close(g.finished) })
	return nil
}

func waitClosed(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(10 * time.Second):
		t.Fatalf("timed out waiting for %s", what)
	}
}

// Once the stored status reads finished, a new scan must be accepted even while
// the previous scan's done callback is still running (R1, R4).
func TestStartScanAcceptedAfterStatusFinishedWhileDoneBlocks(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "A Movie (2001)", "A Movie (2001).mp4"))
	gs := newGateStore(root)
	svc := NewService(gs, &countingProber{})

	release := make(chan struct{})
	var doneCalls atomic.Int32
	done1 := make(chan struct{})
	if err := svc.StartScan(context.Background(), "lib1", ModeIncremental, nil, func(error) {
		doneCalls.Add(1)
		<-release
		close(done1)
	}); err != nil {
		t.Fatalf("first StartScan: %v", err)
	}
	waitClosed(t, gs.finished, "terminal status write")

	if err := svc.StartScan(context.Background(), "lib1", ModeIncremental, nil, nil); err != nil {
		t.Fatalf("StartScan after status finished (done still blocked) = %v, want nil", err)
	}
	close(release)
	waitClosed(t, done1, "first done callback")
	if n := doneCalls.Load(); n != 1 {
		t.Errorf("done ran %d times for the first scan, want 1", n)
	}
}

// Same rule for the targeted path.
func TestStartTargetedScanAcceptedAfterStatusFinishedWhileDoneBlocks(t *testing.T) {
	root := t.TempDir()
	folder := filepath.Join(root, "A Movie (2001)")
	writeFile(t, filepath.Join(folder, "A Movie (2001).mp4"))
	gs := newGateStore(root)
	svc := NewService(gs, &countingProber{})
	scope := TargetedScope{Folders: []string{folder}, Label: "A Movie"}

	release := make(chan struct{})
	if err := svc.StartTargetedScan(context.Background(), "lib1", scope, nil, func(error) { <-release }); err != nil {
		t.Fatalf("first StartTargetedScan: %v", err)
	}
	defer close(release)
	waitClosed(t, gs.finished, "terminal status write")

	if err := svc.StartTargetedScan(context.Background(), "lib1", scope, nil, nil); err != nil {
		t.Fatalf("StartTargetedScan after status finished (done still blocked) = %v, want nil", err)
	}
}

// While a scan is genuinely running (terminal write not yet made), another
// request is rejected and does not re-mark the row running (R2).
func TestStartScanRejectedWhileRunningDoesNotResetStatus(t *testing.T) {
	root := t.TempDir()
	writeFile(t, filepath.Join(root, "A Movie (2001)", "A Movie (2001).mp4"))
	gs := newGateStore(root)
	gs.gate = make(chan struct{})
	svc := NewService(gs, &countingProber{})

	if err := svc.StartScan(context.Background(), "lib1", ModeIncremental, nil, nil); err != nil {
		t.Fatalf("first StartScan: %v", err)
	}
	if err := svc.StartScan(context.Background(), "lib1", ModeIncremental, nil, nil); !errors.Is(err, ErrScanInProgress) {
		t.Fatalf("StartScan during a running scan = %v, want ErrScanInProgress", err)
	}
	if err := svc.StartTargetedScan(context.Background(), "lib1", TargetedScope{Label: "x"}, nil, nil); !errors.Is(err, ErrScanInProgress) {
		t.Fatalf("StartTargetedScan during a running scan = %v, want ErrScanInProgress", err)
	}
	if n := gs.runningN.Load(); n != 1 {
		t.Errorf("MarkScanRunning calls = %d, want 1 (rejected requests must not reset counters)", n)
	}
	close(gs.gate)
	waitClosed(t, gs.finished, "terminal status write")
}
