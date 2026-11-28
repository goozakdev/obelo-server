package playback

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/goozakdev/obelo-server/internal/transcode"
)

type progressFakeJob struct {
	fakeJob
	p transcode.Progress
}

func (j *progressFakeJob) Progress() transcode.Progress { return j.p }

func startupRuntime(t *testing.T) *hlsRuntime {
	t.Helper()
	return &hlsRuntime{scratchDir: t.TempDir(), segmentCount: 10, segmentSeconds: 4, ownsPlaylist: true}
}

func touchSegments(t *testing.T, rt *hlsRuntime, idx ...int) {
	t.Helper()
	for _, i := range idx {
		if err := os.WriteFile(filepath.Join(rt.scratchDir, fmt.Sprintf(segmentNameFmt, i)), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStartupStatusStates(t *testing.T) {
	rt := startupRuntime(t)

	if got := rt.startupStatus(); got.State != StartupPending || got.TargetSeconds != 8 {
		t.Fatalf("no job = %+v, want pending with 8s target", got)
	}

	job := &progressFakeJob{}
	rt.job = job
	if got := rt.startupStatus(); got.State != StartupStarting || got.Progress != 0 {
		t.Fatalf("launched, silent = %+v, want starting", got)
	}

	job.p = transcode.Progress{Seen: true, OutTime: 2 * time.Second, Speed: 1.5}
	got := rt.startupStatus()
	if got.State != StartupEncoding || got.Progress != 0.25 || got.EncodedSeconds != 2 || got.Speed != 1.5 {
		t.Fatalf("2s of 8s = %+v, want encoding at 0.25, speed 1.5", got)
	}

	// Past the target the bar clamps at 1 but stays encoding until the files land.
	job.p.OutTime = 30 * time.Second
	if got := rt.startupStatus(); got.State != StartupEncoding || got.Progress != 1 {
		t.Fatalf("over target = %+v, want encoding clamped to 1", got)
	}

	// One segment is not enough; two are ready.
	touchSegments(t, rt, 0)
	if got := rt.startupStatus(); got.State != StartupEncoding {
		t.Fatalf("1 segment = %+v, want still encoding", got)
	}
	touchSegments(t, rt, 1)
	if got := rt.startupStatus(); got.State != StartupReady || got.Progress != 1 {
		t.Fatalf("2 segments = %+v, want ready", got)
	}
}

func TestStartupStatusFailedWhenJobDiesBeforeReady(t *testing.T) {
	rt := startupRuntime(t)
	rt.job = &progressFakeJob{}
	rt.jobExited = true
	rt.jobExitErr = errors.New("ffmpeg: exit status 1")
	if got := rt.startupStatus(); got.State != StartupFailed {
		t.Fatalf("non-zero exit, no segments = %+v, want failed", got)
	}
	// A job that finished a short clip has its files, so it is ready, not failed.
	touchSegments(t, rt, 0, 1)
	if got := rt.startupStatus(); got.State != StartupReady {
		t.Fatalf("exited with segments = %+v, want ready", got)
	}
}

// A remux with no probed boundaries (segmentCount 0) or a 3s clip exits cleanly
// having written only segment 0: that is finished, not failed.
func TestStartupStatusCleanExitWithOneSegmentIsReady(t *testing.T) {
	rt := startupRuntime(t)
	rt.segmentCount = 0
	rt.job = &progressFakeJob{}
	touchSegments(t, rt, 0)
	if got := rt.startupStatus(); got.State != StartupEncoding && got.State != StartupStarting {
		t.Fatalf("running with one segment = %+v, want not ready", got)
	}
	rt.jobExited = true
	if got := rt.startupStatus(); got.State != StartupReady || got.Progress != 1 {
		t.Fatalf("clean exit, one segment = %+v, want ready", got)
	}
}

// When the runtime serves ffmpeg's own playlist, ready means that playlist exists
// (the client waits on it), whatever the segments are named: an fMP4 copy without
// probed boundaries writes .m4s files that the .ts rule would never find.
func TestStartupOwnPlaylistReadyWhenPlaylistAppears(t *testing.T) {
	rt := startupRuntime(t)
	rt.segmentCount = 0
	rt.segNameFmt = "segment%03d.m4s"
	rt.initSegment = "init.mp4"
	job := &progressFakeJob{p: transcode.Progress{Seen: true, OutTime: 30 * time.Second}}
	rt.job = job
	for _, f := range []string{"init.mp4", "segment000.m4s", "segment001.m4s"} {
		os.WriteFile(filepath.Join(rt.scratchDir, f), []byte("x"), 0o644)
	}
	got := rt.startupStatus()
	if got.State != StartupEncoding || got.Progress > 0.99 || got.Progress < 0.99 {
		t.Fatalf("no playlist yet = %+v, want encoding capped at 0.99", got)
	}
	os.WriteFile(rt.playlistPath(), nil, 0o644)
	if got := rt.startupStatus(); got.State == StartupReady {
		t.Fatal("an empty playlist must not be ready")
	}
	os.WriteFile(rt.playlistPath(), []byte("#EXTM3U\n"), 0o644)
	if got := rt.startupStatus(); got.State != StartupReady || got.Progress != 1 {
		t.Fatalf("playlist present = %+v, want ready", got)
	}
}

// A muxer that writes in place needs the successor segment before the last
// required one is complete — until the job has exited.
func TestStartupSequentialGateNeedsSuccessor(t *testing.T) {
	rt := startupRuntime(t)
	rt.gateSequential = true
	rt.job = &progressFakeJob{}
	touchSegments(t, rt, 0, 1)
	if got := rt.startupStatus(); got.State == StartupReady {
		t.Fatalf("2 segments, sequential gate = %+v, want not ready (segment 1 still being written)", got)
	}
	touchSegments(t, rt, 2)
	if got := rt.startupStatus(); got.State != StartupReady {
		t.Fatalf("with successor = %+v, want ready", got)
	}
}

// A seek-realign relaunch moves the start index: readiness is judged from the new
// start (old segments do not count) and progress restarts with the new job.
func TestStartupStatusResetsOnRealign(t *testing.T) {
	rt := startupRuntime(t)
	touchSegments(t, rt, 0, 1)
	rt.job = &progressFakeJob{}
	if got := rt.startupStatus(); got.State != StartupReady {
		t.Fatalf("before realign = %+v, want ready", got)
	}
	rt.startNumber = 5
	rt.job = &progressFakeJob{}
	if got := rt.startupStatus(); got.State != StartupStarting || got.EncodedSeconds != 0 {
		t.Fatalf("after realign = %+v, want starting from zero", got)
	}
	touchSegments(t, rt, 5, 6)
	if got := rt.startupStatus(); got.State != StartupReady {
		t.Fatalf("realigned segments = %+v, want ready", got)
	}
}

func TestStartupTargetShrinksNearTheEnd(t *testing.T) {
	rt := startupRuntime(t)
	rt.tailSeconds = 1.5
	if need, secs := rt.startupTarget(9); need != 1 || secs != 1.5 {
		t.Fatalf("last segment = %d/%vs, want 1 segment of 1.5s", need, secs)
	}
	if need, secs := rt.startupTarget(8); need != 2 || secs != 5.5 {
		t.Fatalf("last two = %d/%vs, want 2 segments of 5.5s", need, secs)
	}
	rt.boundaries = []float64{0, 3, 7, 12}
	if need, secs := rt.startupTarget(1); need != 2 || secs != 9 {
		t.Fatalf("boundaries = %d/%vs, want 2 segments of 9s", need, secs)
	}
}

// An fMP4 session is not ready until its init segment exists too.
func TestStartupNeedsFMP4InitSegment(t *testing.T) {
	rt := startupRuntime(t)
	rt.segNameFmt = "segment%03d.m4s"
	rt.initSegment = "init.mp4"
	for _, i := range []int{0, 1} {
		os.WriteFile(filepath.Join(rt.scratchDir, fmt.Sprintf(rt.segNameFmt, i)), []byte("x"), 0o644)
	}
	rt.job = &progressFakeJob{}
	if got := rt.startupStatus(); got.State == StartupReady {
		t.Fatal("ready without the init segment")
	}
	os.WriteFile(filepath.Join(rt.scratchDir, "init.mp4"), []byte("x"), 0o644)
	if got := rt.startupStatus(); got.State != StartupReady {
		t.Fatalf("with init = %+v, want ready", got)
	}
}

// A realign kills the job and the relaunch fails to start: no job, and Wait
// reported nil for the deliberate kill. That is not a finished clip.
func TestStartupStatusFailedWhenKilledAndNotReplaced(t *testing.T) {
	rt := startupRuntime(t)
	rt.jobExited = true // job nil, jobExitErr nil
	if got := rt.startupStatus(); got.State != StartupFailed {
		t.Fatalf("killed, no replacement = %+v, want failed", got)
	}
}

// While the initial launch is in progress (HW probe, CPU fallback) a dead job is
// not final: never failed.
func TestStartupStatusNeverFailedWhileLaunching(t *testing.T) {
	rt := startupRuntime(t)
	rt.launching = true
	rt.job = &progressFakeJob{}
	rt.jobExited = true
	rt.jobExitErr = errors.New("ffmpeg: hw init failed")
	if got := rt.startupStatus(); got.State == StartupFailed {
		t.Fatalf("dead HW job mid-launch = %+v, want not failed", got)
	}
	rt.job = nil
	if got := rt.startupStatus(); got.State == StartupFailed {
		t.Fatalf("no job mid-launch = %+v, want not failed", got)
	}
	rt.launching = false
	if got := rt.startupStatus(); got.State != StartupFailed {
		t.Fatalf("launch over, job gone = %+v, want failed", got)
	}
}

// Once the job has exited the last segment has no successor to wait for: a job
// that wrote its segments and then died with an error still reads ready.
func TestStartupSequentialGateIgnoredAfterExit(t *testing.T) {
	rt := startupRuntime(t)
	rt.gateSequential = true
	rt.job = &progressFakeJob{}
	rt.jobExited = true
	rt.jobExitErr = errors.New("ffmpeg: exit status 1")
	touchSegments(t, rt, 0, 1)
	if got := rt.startupStatus(); got.State != StartupReady {
		t.Fatalf("exited, sequential, 2 segments = %+v, want ready", got)
	}
}
