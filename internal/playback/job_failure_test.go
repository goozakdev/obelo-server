package playback

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/goozakdev/obelo-server/internal/transcode"
)

// failureTestJob is a controllable fake transcode.Job whose exit (clean or error)
// can be triggered immediately or asynchronously while a segment/playlist call
// is waiting. Like ffmpegJob, a deliberate Kill unblocks Wait with nil.
type failureTestJob struct {
	mu      sync.Mutex
	done    chan struct{}
	closed  bool
	killed  bool
	exitErr error
}

func newFailureTestJob() *failureTestJob {
	return &failureTestJob{done: make(chan struct{})}
}

func (j *failureTestJob) finish(err error) {
	j.mu.Lock()
	if !j.closed {
		j.closed = true
		j.exitErr = err
		close(j.done)
	}
	j.mu.Unlock()
}

func (j *failureTestJob) Wait() error {
	<-j.done
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.killed {
		return nil
	}
	return j.exitErr
}

func (j *failureTestJob) Kill() error {
	j.mu.Lock()
	j.killed = true
	if !j.closed {
		j.closed = true
		close(j.done)
	}
	j.mu.Unlock()
	return nil
}

type failureTestRunner struct {
	mu      sync.Mutex
	starts  [][]string
	onStart func(n int, args []string) *failureTestJob
}

func (r *failureTestRunner) Start(_ context.Context, args []string) (transcode.Job, error) {
	r.mu.Lock()
	n := len(r.starts)
	cp := append([]string(nil), args...)
	r.starts = append(r.starts, cp)
	fn := r.onStart
	r.mu.Unlock()
	if fn != nil {
		return fn(n, cp), nil
	}
	j := newFailureTestJob()
	j.finish(errors.New("transcode: ffmpeg exited: exit status 183"))
	return j, nil
}

func (r *failureTestRunner) launchCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.starts)
}

func waitJobExited(t *testing.T, rt *hlsRuntime) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if rt.hasExited() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out waiting for runtime job to exit")
}

// TestAudioRenditionSegmentFailsFastAfterJobError verifies the reported bug:
// once an audio rendition's ffmpeg job has exited with an error (e.g. exit 183),
// segment requests — both near start and past the realign lookahead — fail fast
// with ErrJobFailed instead of waiting 15.75s, returning 404, and relaunching
// the failing job.
func TestAudioRenditionSegmentFailsFastAfterJobError(t *testing.T) {
	root := t.TempDir()
	exitErr := errors.New("transcode: ffmpeg exited: exit status 183")
	runner := &failureTestRunner{
		onStart: func(_ int, _ []string) *failureTestJob {
			j := newFailureTestJob()
			j.finish(exitErr)
			return j
		},
	}
	m := NewRemuxManager(runner, root)
	dec := demuxedDecision()
	dec.File.DurationMs = 60_000
	s := m.Create(CreateInput{
		UserID:  "u1",
		TitleID: "t1",
		BuildHLSArgs: func(dir string, seek transcode.SeekOffset) []string {
			return transcode.RemuxArgs(transcode.RemuxJob{SourcePath: dec.File.Path, OutputDir: dir, Seek: seek, VideoOnly: true})
		},
		BuildAudioRenditionArgs: func(streamID, dir string, seek transcode.SeekOffset) []string {
			return transcode.AudioRenditionArgs(transcode.AudioRenditionJob{
				SourcePath:     dec.File.Path,
				OutputDir:      dir,
				PlaylistName:   transcode.AudioRenditionPlaylist(streamID),
				SegmentPattern: transcode.AudioRenditionSegmentPattern(streamID),
				Seek:           seek,
			})
		},
	}, dec)
	t.Cleanup(func() { m.End(s.ID) })

	rt, err := m.EnsureAudioRuntime(s.ID, "a2")
	if err != nil {
		t.Fatalf("EnsureAudioRuntime: %v", err)
	}
	if err := rt.EnsureStarted(); err != nil {
		t.Fatalf("EnsureStarted: %v", err)
	}
	waitJobExited(t, rt)

	for _, name := range []string{"audio_a2_000.ts", "audio_a2_005.ts"} {
		start := time.Now()
		_, err := rt.segment(name)
		elapsed := time.Since(start)
		if !errors.Is(err, ErrJobFailed) {
			t.Errorf("segment(%q) err = %v, want ErrJobFailed", name, err)
		}
		if elapsed > 250*time.Millisecond {
			t.Errorf("segment(%q) took %v, want fast failure (<250ms)", name, elapsed)
		}
	}
	if got := runner.launchCount(); got != 1 {
		t.Errorf("launchCount = %d, want 1 (must not relaunch a failed job)", got)
	}
}

// TestAudioRenditionFMP4InitFailsFastAfterJobError verifies that an fMP4 audio
// rendition's init segment request fails fast when the job already died — even
// if ffmpeg left a 0-byte init file behind before crashing.
func TestAudioRenditionFMP4InitFailsFastAfterJobError(t *testing.T) {
	runner := &failureTestRunner{}
	dir := t.TempDir()
	rt := &hlsRuntime{
		runner:         runner,
		buildArgs:      func(seek transcode.SeekOffset) []string { return []string{filepath.Join(dir, "audio_a2.m3u8")} },
		scratchDir:     dir,
		ownsPlaylist:   true,
		realignable:    true,
		segNameFmt:     transcode.AudioRenditionSegmentPatternFMP4("a2"),
		initSegment:    transcode.AudioRenditionInit("a2"),
		segmentCount:   15,
		segmentSeconds: transcode.SegmentSeconds,
	}
	t.Cleanup(rt.teardown)

	if err := rt.EnsureStarted(); err != nil {
		t.Fatalf("EnsureStarted: %v", err)
	}
	waitJobExited(t, rt)
	// Simulate an empty init file opened right before ffmpeg died.
	if err := os.WriteFile(filepath.Join(dir, rt.initSegment), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	start := time.Now()
	_, err := rt.segment(rt.initSegment)
	elapsed := time.Since(start)
	if !errors.Is(err, ErrJobFailed) {
		t.Fatalf("init segment err = %v, want ErrJobFailed", err)
	}
	if elapsed > 250*time.Millisecond {
		t.Errorf("init segment took %v, want <250ms", elapsed)
	}
	if got := runner.launchCount(); got != 1 {
		t.Errorf("launchCount = %d, want 1", got)
	}
}

// TestVideoSegmentAndPlaylistFailFastAfterJobError covers all three video
// runtime shapes (re-encode, TS sequential-gated copy, fMP4 copy) plus both
// synthesized and ffmpeg-owned playlists after the job already failed.
func TestVideoSegmentAndPlaylistFailFastAfterJobError(t *testing.T) {
	boundaries := []float64{0, 4, 8, 12, 16, 20, 24, 28, 32, 36, 40, 44, 48, 52, 56, 60}
	cases := []struct {
		name  string
		make  func(dir string, r transcode.Runner) *hlsRuntime
		names []string
	}{
		{
			name: "reencode",
			make: func(dir string, r transcode.Runner) *hlsRuntime {
				return &hlsRuntime{
					runner:         r,
					buildArgs:      func(transcode.SeekOffset) []string { return []string{filepath.Join(dir, "index.m3u8")} },
					scratchDir:     dir,
					ownsPlaylist:   true,
					realignable:    true,
					segmentCount:   15,
					segmentSeconds: 4,
				}
			},
			names: []string{"segment000.ts", "segment010.ts"},
		},
		{
			name: "video_copy_ts_sequential",
			make: func(dir string, r transcode.Runner) *hlsRuntime {
				return &hlsRuntime{
					runner:         r,
					buildArgs:      func(transcode.SeekOffset) []string { return []string{filepath.Join(dir, "index.m3u8")} },
					scratchDir:     dir,
					ownsPlaylist:   true,
					realignable:    true,
					gateSequential: true,
					boundaries:     boundaries,
					segNameFmt:     transcode.SegmentPattern,
					segmentCount:   len(boundaries) - 1,
					segmentSeconds: 4,
				}
			},
			names: []string{"segment000.ts", "segment012.ts"},
		},
		{
			name: "video_copy_fmp4",
			make: func(dir string, r transcode.Runner) *hlsRuntime {
				return &hlsRuntime{
					runner:         r,
					buildArgs:      func(transcode.SeekOffset) []string { return []string{filepath.Join(dir, "index.m3u8")} },
					scratchDir:     dir,
					ownsPlaylist:   true,
					realignable:    true,
					boundaries:     boundaries,
					segNameFmt:     transcode.SegmentPatternFMP4,
					initSegment:    "init.mp4",
					segmentCount:   len(boundaries) - 1,
					segmentSeconds: 4,
				}
			},
			names: []string{"init.mp4", "segment000.m4s", "segment012.m4s"},
		},
		{
			name: "remux_own_playlist",
			make: func(dir string, r transcode.Runner) *hlsRuntime {
				return &hlsRuntime{
					runner:         r,
					buildArgs:      func(transcode.SeekOffset) []string { return []string{filepath.Join(dir, "index.m3u8")} },
					scratchDir:     dir,
					ownsPlaylist:   false,
					segmentSeconds: 4,
				}
			},
			names: []string{"segment000.ts"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runner := &failureTestRunner{}
			rt := tc.make(t.TempDir(), runner)
			t.Cleanup(rt.teardown)

			if err := rt.EnsureStarted(); err != nil {
				t.Fatalf("EnsureStarted: %v", err)
			}
			waitJobExited(t, rt)

			start := time.Now()
			if _, err := rt.playlist(); !errors.Is(err, ErrJobFailed) {
				t.Errorf("playlist() err = %v, want ErrJobFailed", err)
			} else if d := time.Since(start); d > 250*time.Millisecond {
				t.Errorf("playlist() took %v, want <250ms", d)
			}

			for _, name := range tc.names {
				start := time.Now()
				_, err := rt.segment(name)
				elapsed := time.Since(start)
				if !errors.Is(err, ErrJobFailed) {
					t.Errorf("segment(%q) err = %v, want ErrJobFailed", name, err)
				}
				if elapsed > 250*time.Millisecond {
					t.Errorf("segment(%q) took %v, want <250ms", name, elapsed)
				}
			}
			if got := runner.launchCount(); got != 1 {
				t.Errorf("launchCount = %d, want 1 (must not relaunch failed job)", got)
			}
		})
	}
}

// TestSegmentWaitAbortsPromptlyWhenJobFailsMidWait verifies that a request
// already blocked waiting for a segment or playlist wakes up and returns
// ErrJobFailed promptly when the running ffmpeg job dies mid-wait, instead of
// sleeping for the full 15s/30s timeout.
func TestSegmentWaitAbortsPromptlyWhenJobFailsMidWait(t *testing.T) {
	boundaries := []float64{0, 4, 8, 12, 16, 20}
	cases := []struct {
		name string
		make func(dir string, r transcode.Runner) *hlsRuntime
		call func(rt *hlsRuntime) ([]byte, error)
	}{
		{
			name: "audio_rendition",
			make: func(dir string, r transcode.Runner) *hlsRuntime {
				return &hlsRuntime{
					runner:         r,
					buildArgs:      func(transcode.SeekOffset) []string { return []string{filepath.Join(dir, "audio_a1.m3u8")} },
					scratchDir:     dir,
					ownsPlaylist:   true,
					realignable:    true,
					segNameFmt:     transcode.AudioRenditionSegmentPattern("a1"),
					segmentCount:   5,
					segmentSeconds: 4,
				}
			},
			call: func(rt *hlsRuntime) ([]byte, error) { return rt.segment("audio_a1_000.ts") },
		},
		{
			name: "video_reencode",
			make: func(dir string, r transcode.Runner) *hlsRuntime {
				return &hlsRuntime{
					runner:         r,
					buildArgs:      func(transcode.SeekOffset) []string { return []string{filepath.Join(dir, "index.m3u8")} },
					scratchDir:     dir,
					ownsPlaylist:   true,
					realignable:    true,
					segmentCount:   5,
					segmentSeconds: 4,
				}
			},
			call: func(rt *hlsRuntime) ([]byte, error) { return rt.segment("segment000.ts") },
		},
		{
			name: "video_copy_ts_sequential",
			make: func(dir string, r transcode.Runner) *hlsRuntime {
				return &hlsRuntime{
					runner:         r,
					buildArgs:      func(transcode.SeekOffset) []string { return []string{filepath.Join(dir, "index.m3u8")} },
					scratchDir:     dir,
					ownsPlaylist:   true,
					realignable:    true,
					gateSequential: true,
					boundaries:     boundaries,
					segNameFmt:     transcode.SegmentPattern,
					segmentCount:   len(boundaries) - 1,
					segmentSeconds: 4,
				}
			},
			call: func(rt *hlsRuntime) ([]byte, error) { return rt.segment("segment000.ts") },
		},
		{
			name: "video_copy_fmp4",
			make: func(dir string, r transcode.Runner) *hlsRuntime {
				return &hlsRuntime{
					runner:         r,
					buildArgs:      func(transcode.SeekOffset) []string { return []string{filepath.Join(dir, "index.m3u8")} },
					scratchDir:     dir,
					ownsPlaylist:   true,
					realignable:    true,
					boundaries:     boundaries,
					segNameFmt:     transcode.SegmentPatternFMP4,
					initSegment:    "init.mp4",
					segmentCount:   len(boundaries) - 1,
					segmentSeconds: 4,
				}
			},
			call: func(rt *hlsRuntime) ([]byte, error) { return rt.segment("segment000.m4s") },
		},
		{
			name: "remux_playlist",
			make: func(dir string, r transcode.Runner) *hlsRuntime {
				return &hlsRuntime{
					runner:         r,
					buildArgs:      func(transcode.SeekOffset) []string { return []string{filepath.Join(dir, "index.m3u8")} },
					scratchDir:     dir,
					ownsPlaylist:   false,
					segmentSeconds: 4,
				}
			},
			call: func(rt *hlsRuntime) ([]byte, error) { return rt.playlist() },
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			job := newFailureTestJob()
			runner := &failureTestRunner{
				onStart: func(_ int, _ []string) *failureTestJob { return job },
			}
			rt := tc.make(t.TempDir(), runner)
			t.Cleanup(rt.teardown)

			if err := rt.EnsureStarted(); err != nil {
				t.Fatalf("EnsureStarted: %v", err)
			}

			go func() {
				time.Sleep(40 * time.Millisecond)
				job.finish(errors.New("transcode: ffmpeg exited: exit status 183"))
			}()

			start := time.Now()
			_, err := tc.call(rt)
			elapsed := time.Since(start)
			if !errors.Is(err, ErrJobFailed) {
				t.Fatalf("err = %v, want ErrJobFailed", err)
			}
			if elapsed > 300*time.Millisecond {
				t.Errorf("wait took %v after mid-wait failure, want <300ms", elapsed)
			}
			if got := runner.launchCount(); got != 1 {
				t.Errorf("launchCount = %d, want 1", got)
			}
		})
	}
}

// TestCleanExitFailsFastPastEOFButAllowsBackwardSeek distinguishes a clean exit
// (jobExitErr == nil) from a failure: an absent segment at/past startNumber
// returns os.ErrNotExist promptly without relaunching, while a backward seek
// before startNumber still realigns and serves the segment.
func TestCleanExitFailsFastPastEOFButAllowsBackwardSeek(t *testing.T) {
	dir := t.TempDir()
	runner := &failureTestRunner{
		onStart: func(n int, args []string) *failureTestJob {
			j := newFailureTestJob()
			if n == 0 {
				_ = os.WriteFile(filepath.Join(dir, "segment000.ts"), []byte("seg0"), 0o644)
				_ = os.WriteFile(filepath.Join(dir, "segment001.ts"), []byte("seg1"), 0o644)
			} else if sn, ok := startNumberOf(args); ok {
				name := fmt.Sprintf("segment%03d.ts", sn)
				_ = os.WriteFile(filepath.Join(dir, name), []byte("seg-"+name), 0o644)
			}
			j.finish(nil) // clean exit
			return j
		},
	}
	rt := &hlsRuntime{
		runner: runner,
		buildArgs: func(seek transcode.SeekOffset) []string {
			return transcode.TranscodeArgs(transcode.TranscodeJob{
				SourcePath: "/movies/x.mkv",
				OutputDir:  dir,
				Seek:       seek,
			})
		},
		scratchDir:     dir,
		ownsPlaylist:   true,
		realignable:    true,
		segmentCount:   10,
		segmentSeconds: 4,
	}
	t.Cleanup(rt.teardown)

	if err := rt.EnsureStarted(); err != nil {
		t.Fatalf("EnsureStarted: %v", err)
	}
	waitJobExited(t, rt)

	// Existing segment is served.
	if b, err := rt.segment("segment000.ts"); err != nil || string(b) != "seg0" {
		t.Fatalf("segment000.ts = %q, %v; want seg0, nil", b, err)
	}
	// Missing segment past EOF (and past lookahead) returns NotExist fast with no relaunch.
	start := time.Now()
	_, err := rt.segment("segment005.ts")
	elapsed := time.Since(start)
	if !os.IsNotExist(err) {
		t.Fatalf("past-EOF segment005.ts err = %v, want os.ErrNotExist", err)
	}
	if errors.Is(err, ErrJobFailed) {
		t.Errorf("clean exit must not report ErrJobFailed: %v", err)
	}
	if elapsed > 250*time.Millisecond {
		t.Errorf("past-EOF segment took %v, want <250ms", elapsed)
	}
	if got := runner.launchCount(); got != 1 {
		t.Fatalf("launchCount after clean-exit past-EOF = %d, want 1", got)
	}

	// Simulate a previous realigned job that ran cleanly from startNumber=6 to EOF,
	// then seek BACKWARD to segment 2 (< 6): backward seek must still realign.
	rt.mu.Lock()
	rt.startNumber = 6
	rt.mu.Unlock()
	b, err := rt.segment("segment002.ts")
	if err != nil {
		t.Fatalf("backward seek segment002.ts: %v", err)
	}
	if string(b) != "seg-segment002.ts" {
		t.Errorf("backward seek body = %q, want seg-segment002.ts", b)
	}
	if got := runner.launchCount(); got != 2 {
		t.Errorf("launchCount after backward seek = %d, want 2", got)
	}
}

// TestCompleteSegmentOnDiskServedAfterLaterJobFailure ensures segments that
// were completely written before a later crash remain servable, while missing
// (or, for sequential-gated muxers, unfinalized) segments fail fast.
func TestCompleteSegmentOnDiskServedAfterLaterJobFailure(t *testing.T) {
	boundaries := []float64{0, 4, 8, 12, 16}
	dir := t.TempDir()
	runner := &failureTestRunner{
		onStart: func(_ int, _ []string) *failureTestJob {
			_ = os.WriteFile(filepath.Join(dir, "segment000.ts"), []byte("seg0"), 0o644)
			_ = os.WriteFile(filepath.Join(dir, "segment001.ts"), []byte("partial-seg1"), 0o644)
			j := newFailureTestJob()
			j.finish(errors.New("transcode: ffmpeg exited: exit status 183"))
			return j
		},
	}
	rt := &hlsRuntime{
		runner:         runner,
		buildArgs:      func(transcode.SeekOffset) []string { return []string{filepath.Join(dir, "index.m3u8")} },
		scratchDir:     dir,
		ownsPlaylist:   true,
		realignable:    true,
		gateSequential: true,
		boundaries:     boundaries,
		segNameFmt:     transcode.SegmentPattern,
		segmentCount:   len(boundaries) - 1,
		segmentSeconds: 4,
	}
	t.Cleanup(rt.teardown)

	if err := rt.EnsureStarted(); err != nil {
		t.Fatalf("EnsureStarted: %v", err)
	}
	waitJobExited(t, rt)

	// segment000 has successor segment001 on disk → complete and served.
	if b, err := rt.segment("segment000.ts"); err != nil || string(b) != "seg0" {
		t.Fatalf("complete segment000.ts = %q, %v; want seg0, nil", b, err)
	}
	// segment001 has NO successor segment002 (job crashed mid-write) → ErrJobFailed fast.
	start := time.Now()
	if _, err := rt.segment("segment001.ts"); !errors.Is(err, ErrJobFailed) {
		t.Errorf("unfinalized segment001.ts err = %v, want ErrJobFailed", err)
	} else if d := time.Since(start); d > 250*time.Millisecond {
		t.Errorf("segment001.ts took %v, want <250ms", d)
	}
	// segment003 (missing, past frontier) → ErrJobFailed fast, no relaunch.
	start = time.Now()
	if _, err := rt.segment("segment003.ts"); !errors.Is(err, ErrJobFailed) {
		t.Errorf("missing segment003.ts err = %v, want ErrJobFailed", err)
	} else if d := time.Since(start); d > 250*time.Millisecond {
		t.Errorf("segment003.ts took %v, want <250ms", d)
	}
	if got := runner.launchCount(); got != 1 {
		t.Errorf("launchCount = %d, want 1", got)
	}
}

// TestCPUFallbackThenCPUFailureFailsFast verifies that HW→CPU fallback during
// EnsureStarted still recovers when the HW job dies early, and if the CPU
// fallback job subsequently crashes, segment requests fail fast with
// ErrJobFailed without launching a third job.
func TestCPUFallbackThenCPUFailureFailsFast(t *testing.T) {
	root := t.TempDir()
	cpuJob := newFailureTestJob()
	runner := &failureTestRunner{
		onStart: func(n int, _ []string) *failureTestJob {
			if n == 0 {
				hw := newFailureTestJob()
				hw.finish(errors.New("h264_videotoolbox: init failed"))
				return hw
			}
			return cpuJob
		},
	}
	m := NewRemuxManager(runner, root)
	dec := hwTranscodeDecision("a")
	hw, cpu := hwArgsBuilders(dec.File.Path)
	s := m.Create(CreateInput{
		UserID: "u1", TitleID: "t1", BuildHLSArgs: hw, BuildHLSArgsCPU: cpu,
	}, dec)
	t.Cleanup(func() { m.End(s.ID) })

	rt, _ := m.remuxRuntimeFor(s.ID)
	if err := rt.EnsureStarted(); err != nil {
		t.Fatalf("EnsureStarted after HW failure: %v (CPU fallback should have succeeded)", err)
	}
	if got := runner.launchCount(); got != 2 {
		t.Fatalf("launchCount after fallback = %d, want 2", got)
	}

	// Now the CPU fallback job fails mid-wait.
	go func() {
		time.Sleep(30 * time.Millisecond)
		cpuJob.finish(errors.New("libx264: exit status 183"))
	}()

	start := time.Now()
	if _, err := rt.segment(segmentName(0)); !errors.Is(err, ErrJobFailed) {
		t.Fatalf("segment(0) err = %v, want ErrJobFailed", err)
	} else if d := time.Since(start); d > 300*time.Millisecond {
		t.Errorf("segment(0) took %v, want <300ms", d)
	}

	// A follow-up request past lookahead must also fail fast and NOT spawn a 3rd job.
	start = time.Now()
	if _, err := rt.segment(segmentName(10)); !errors.Is(err, ErrJobFailed) {
		t.Fatalf("segment(10) err = %v, want ErrJobFailed", err)
	} else if d := time.Since(start); d > 250*time.Millisecond {
		t.Errorf("segment(10) took %v, want <250ms", d)
	}
	if got := runner.launchCount(); got != 2 {
		t.Errorf("launchCount = %d, want 2 (no 3rd launch after CPU failure)", got)
	}
}
