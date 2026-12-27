package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/goozakdev/obelo-server/internal/access"
	"github.com/goozakdev/obelo-server/internal/playback"
	"github.com/goozakdev/obelo-server/internal/store"
	"github.com/goozakdev/obelo-server/internal/transcode"
)

type failingHLSJob struct{ err error }

func (j failingHLSJob) Wait() error { return j.err }
func (j failingHLSJob) Kill() error { return nil }

type failingHLSRunner struct {
	mu       sync.Mutex
	launches int
	err      error
}

func (r *failingHLSRunner) Start(_ context.Context, _ []string) (transcode.Job, error) {
	r.mu.Lock()
	r.launches++
	err := r.err
	r.mu.Unlock()
	return failingHLSJob{err: err}, nil
}

func (r *failingHLSRunner) launchCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.launches
}

// TestHLSSegmentReturns503FastWhenJobFailed verifies that both video and demuxed
// audio-rendition HLS handlers map a failed ffmpeg job to 503 TRANSCODE_FAILED
// promptly instead of stalling ~15.7s, returning 404, and relaunching the job.
func TestHLSSegmentReturns503FastWhenJobFailed(t *testing.T) {
	t.Parallel()
	f := store.File{
		ID:         "f1",
		Path:       "/movies/multi.mkv",
		Container:  "matroska,webm",
		VideoCodec: "h264",
		AudioCodec: "aac",
		Width:      1920,
		Height:     1080,
		DurationMs: 60_000,
		Bitrate:    5_000_000,
		Present:    true,
		Streams: []store.Stream{
			{ID: "v1", Kind: "video", Codec: "h264", Height: 1080, IsDefault: true},
			{ID: "a1", Kind: "audio", Codec: "aac", Channels: 2, Language: "en", IsDefault: true},
			{ID: "a2", Kind: "audio", Codec: "ac3", Channels: 6, Language: "ja"},
		},
	}
	td := store.TitleDetail{Editions: []store.Edition{{ID: "e1", Files: []store.File{f}}}}
	td.Title.ID = "t1"

	runner := &failingHLSRunner{err: errors.New("transcode: ffmpeg exited: exit status 183")}
	svc := playback.NewService(ceilingStore{td}, runner, t.TempDir(), playback.Governance{})
	svc.SetCanTranscode(true)

	// Force video transcode + demuxed multi-audio (mp4 only, vp9 only → transcode).
	dec, sess, unsup, busy, err := svc.Negotiate(playback.Request{
		UserID:  "u1",
		TitleID: "t1",
		Profile: playback.DeviceProfile{
			Containers:       []string{"mp4"},
			VideoCodecs:      []playback.VideoCodecSupport{{Codec: "vp9", MaxResolution: "1080p"}},
			AudioCodecs:      []string{"aac"},
			MaxAudioChannels: 2,
		},
		Constraints: playback.Constraints{MaxBitrate: 100_000_000, MaxResolution: "1080p"},
		Scope:       access.Scope{AllLibraries: true},
	})
	if err != nil || unsup != nil || busy != nil {
		t.Fatalf("negotiate err=%v unsup=%v busy=%v", err, unsup, busy)
	}
	if !playback.IsDemuxed(dec) {
		t.Fatalf("expected demuxed HLS session, got tier=%q", dec.Tier)
	}
	t.Cleanup(func() { svc.Sessions().End(sess.ID) })

	deps := Deps{Playback: svc}
	getHLS := func(file string) (*httptest.ResponseRecorder, time.Duration) {
		r := httptest.NewRequest(http.MethodGet, "/api/v1/sessions/"+sess.ID+"/hls/"+file, nil)
		r = r.WithContext(withIdentity(r.Context(), identity{User: store.User{ID: "u1"}}))
		w := httptest.NewRecorder()
		start := time.Now()
		hlsArtifactHandler(deps, sess.ID, file)(w, r)
		return w, time.Since(start)
	}

	assertFailed503 := func(file string) {
		t.Helper()
		w, d := getHLS(file)
		if w.Code != http.StatusServiceUnavailable {
			t.Fatalf("GET %s status = %d, want 503; body: %s", file, w.Code, w.Body.String())
		}
		if d > 500*time.Millisecond {
			t.Errorf("GET %s took %v, want <500ms", file, d)
		}
		var body errorBody
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("GET %s decode error body: %v (%s)", file, err, w.Body.String())
		}
		if body.Error.Code != codeTranscodeFailed {
			t.Errorf("GET %s error code = %q, want %q", file, body.Error.Code, codeTranscodeFailed)
		}
	}

	// Audio rendition: first segment launches and immediately fails (exit 183);
	// follow-up segment past lookahead must also return 503 fast with NO relaunch.
	assertFailed503("audio_a2_000.ts")
	assertFailed503("audio_a2_005.ts")
	if got := runner.launchCount(); got != 1 {
		t.Fatalf("launches after audio rendition failure = %d, want 1", got)
	}

	// Video variant: first segment launches and immediately fails; follow-up
	// segment past lookahead must also return 503 fast with NO relaunch.
	assertFailed503("segment000.ts")
	assertFailed503("segment008.ts")
	if got := runner.launchCount(); got != 2 {
		t.Fatalf("launches after audio + video failure = %d, want 2 (1 audio + 1 video)", got)
	}

	// An unrecognized segment name still returns 404 (not 503).
	w, _ := getHLS("notasegment.ts")
	if w.Code != http.StatusNotFound {
		t.Errorf("GET notasegment.ts status = %d, want 404", w.Code)
	}
}
