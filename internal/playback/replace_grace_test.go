package playback

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/goozakdev/obelo-server/internal/transcode"
)

// peakRunner counts the encodes that are running right now (Start minus Kill) and the
// most that ever ran at once, so a test can state the bound a cap is meant to hold.
type peakRunner struct {
	mu        sync.Mutex
	live, max int
}

type peakJob struct {
	r    *peakRunner
	once sync.Once
	done chan struct{}
}

func (r *peakRunner) Start(ctx context.Context, _ []string) (transcode.Job, error) {
	r.mu.Lock()
	r.live++
	if r.live > r.max {
		r.max = r.live
	}
	r.mu.Unlock()
	j := &peakJob{r: r, done: make(chan struct{})}
	go func() { <-ctx.Done(); _ = j.Kill() }()
	return j, nil
}

func (j *peakJob) Wait() error { <-j.done; return nil }

func (j *peakJob) Kill() error {
	j.once.Do(func() {
		j.r.mu.Lock()
		j.r.live--
		j.r.mu.Unlock()
		close(j.done)
	})
	return nil
}

func (r *peakRunner) peak() int { r.mu.Lock(); defer r.mu.Unlock(); return r.max }

func peakArgs(dir string, _ transcode.SeekOffset) []string {
	return []string{"-i", "/m/x.mkv", "-c:v", "libx264", dir + "/index.m3u8"}
}

// TestReplaceChainNeverExceedsCapPlusOneBridge: a User who keeps negotiating with
// replacesSessionId set to the session they just got must not accumulate encodes the
// cap no longer counts. At cap 1 the live encodes never exceed the cap plus the one
// session still bridging the latest swap (ADR-0071 §5).
func TestReplaceChainNeverExceedsCapPlusOneBridge(t *testing.T) {
	r := &peakRunner{}
	m := NewRemuxManager(r, t.TempDir())
	m.SetTranscodeCap(1)
	t.Cleanup(func() { m.EndAll() })

	prev := ""
	for i := 0; i < 12; i++ {
		s, err := m.CreateGoverned(CreateInput{UserID: "u", DeviceID: "d", TitleID: "t", ReplacesSessionID: prev, BuildHLSArgs: peakArgs}, transcodeDecision("a"))
		if err != nil {
			if !errors.Is(err, ErrTranscodeCapFull) {
				t.Fatalf("step %d: %v", i, err)
			}
			continue
		}
		rt, _ := m.remuxRuntimeFor(s.ID)
		if err := rt.EnsureStarted(); err != nil {
			t.Fatalf("start %d: %v", i, err)
		}
		prev = s.ID
	}
	if got := r.peak(); got > 2 {
		t.Errorf("peak live encodes = %d, want at most cap+1 = 2", got)
	}
}

// TestOnlyOneSessionBridgesPerDevice: once a Device has a session replaced and still in
// its grace, a further replace by that Device is not a swap — it is a plain new
// session, counted against the User's own streams like any other.
func TestOnlyOneSessionBridgesPerDevice(t *testing.T) {
	m := NewRemuxManager(&peakRunner{}, t.TempDir())
	t.Cleanup(func() { m.EndAll() })
	mk := func(replaces string) Session {
		t.Helper()
		s, err := m.CreateGoverned(CreateInput{UserID: "u", DeviceID: "d", ReplacesSessionID: replaces, BuildHLSArgs: peakArgs}, transcodeDecision("a"))
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	a := mk("")
	b := mk(a.ID)
	if _, ok := m.ReplaceableSession("u", "d", b.ID); ok {
		t.Error("b is replaceable while a still bridges, want one bridge per Device")
	}
	if err := m.CheckStreamLimitReplacing("u", "d", 1, b.ID); err == nil {
		t.Error("a second swap bypassed maxStreams while a still bridges")
	}
	// Once the bridge is gone the Device may swap again.
	m.End(a.ID)
	if _, ok := m.ReplaceableSession("u", "d", b.ID); !ok {
		t.Error("b is not replaceable after the bridge ended")
	}
}

// TestReplacedSessionCannotStartANewEncode: a session that was replaced before its
// first HLS request must not launch ffmpeg from then on — its slot is already freed,
// so a launch would be an encode outside the cap. One already running keeps serving
// through its grace.
func TestReplacedSessionCannotStartANewEncode(t *testing.T) {
	r := &peakRunner{}
	m := NewRemuxManager(r, t.TempDir())
	t.Cleanup(func() { m.EndAll() })

	a, err := m.CreateGoverned(CreateInput{UserID: "u", DeviceID: "d", BuildHLSArgs: peakArgs}, transcodeDecision("a"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateGoverned(CreateInput{UserID: "u", DeviceID: "d", ReplacesSessionID: a.ID, BuildHLSArgs: peakArgs}, transcodeDecision("b")); err != nil {
		t.Fatal(err)
	}
	rt, ok := m.remuxRuntimeFor(a.ID)
	if !ok {
		t.Fatal("replaced session lost its runtime during grace")
	}
	if err := rt.EnsureStarted(); !errors.Is(err, ErrSessionNotFound) {
		t.Errorf("EnsureStarted on a never-started replaced session = %v, want ErrSessionNotFound", err)
	}
	if got := r.peak(); got != 0 {
		t.Errorf("ffmpeg launched %d times for a replaced session, want 0", got)
	}
}

// TestSegmentRefusesNamesThatEscapeScratch: the runtime joins a URL-supplied name onto
// its scratch dir, so a name that is not a single local element must be a not-found
// BEFORE any read — here a file planted where a traversal would land.
func TestSegmentRefusesNamesThatEscapeScratch(t *testing.T) {
	root := t.TempDir()
	scratch := filepath.Join(root, "scratch")
	if err := os.MkdirAll(scratch, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "secret.ts"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	rt := &hlsRuntime{scratchDir: scratch}
	for _, name := range []string{"../secret.ts", `..\secret.ts`, "..", ".", "", "a/b", `a\b`, "x\x00y", "C:x"} {
		if got := rt.segmentPath(name); got != "" {
			t.Errorf("segmentPath(%q) = %q, want it refused", name, got)
		}
		if b, err := rt.segment(name); !os.IsNotExist(err) {
			t.Errorf("segment(%q) = %q, %v; want a not-exist error", name, b, err)
		}
	}
	if got := rt.segmentPath("segment000.ts"); got != filepath.Join(scratch, "segment000.ts") {
		t.Errorf("segmentPath(segment000.ts) = %q", got)
	}
}

// TestSegmentValidatesTheNameBeforeReading: a name that is not a segment of this
// runtime (and not its init segment) is a not-found without touching the disk, even
// when a file of that name exists in scratch.
func TestSegmentValidatesTheNameBeforeReading(t *testing.T) {
	scratch := t.TempDir()
	if err := os.WriteFile(filepath.Join(scratch, "notes.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	rt := &hlsRuntime{scratchDir: scratch}
	if b, err := rt.segment("notes.txt"); !os.IsNotExist(err) {
		t.Errorf("segment(notes.txt) = %q, %v; want a not-exist error", b, err)
	}
	if err := os.WriteFile(filepath.Join(scratch, "segment000.ts"), []byte("ts"), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, err := rt.segment("segment000.ts"); err != nil || string(b) != "ts" {
		t.Errorf("segment(segment000.ts) = %q, %v; want the bytes", b, err)
	}
}
