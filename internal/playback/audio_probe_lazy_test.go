package playback

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/goozakdev/obelo-server/internal/access"
	"github.com/goozakdev/obelo-server/internal/store"
)

// elevenAudioStreamsFile builds a multi-audio MKV matching the 11-audio-stream
// 2160p REMUX shape that stalled POST /titles/{id}/playback for the full 15 s
// keyframeProbeTimeout when every audio stream was probed synchronously.
func elevenAudioStreamsFile() store.File {
	streams := []store.Stream{
		{ID: "v0", Kind: "video", Index: 0, Codec: "hevc", Width: 3840, Height: 2160, IsDefault: true},
	}
	for i := 0; i < 11; i++ {
		streams = append(streams, store.Stream{
			ID:        fmt.Sprintf("a-%d", i),
			Kind:      "audio",
			Index:     i + 1,
			Codec:     "ac3",
			Channels:  6,
			Language:  "eng",
			IsDefault: i == 0,
		})
	}
	return store.File{
		ID:         "f-remux",
		Path:       "/Volumes/nas/movie.mkv",
		Container:  "mkv",
		VideoCodec: "hevc",
		AudioCodec: "ac3",
		Width:      3840,
		Height:     2160,
		Bitrate:    60_000_000,
		DurationMs: 16500,
		Present:    true,
		Streams:    streams,
	}
}

// negotiateDemuxedTranscode negotiates a demuxed multi-audio session on a
// re-encode tier (so Negotiate never touches the filesystem for video keyframes)
// and verifies it is demuxed.
func negotiateDemuxedTranscode(t *testing.T, svc *Service) (Decision, Session) {
	t.Helper()
	// Client decodes only h264 at 1080p → 4K HEVC MKV re-encodes video and
	// demuxes all 11 audio tracks as HLS renditions.
	dec, sess, unsup, busy, err := svc.Negotiate(Request{
		UserID: "u1", TitleID: "t1",
		Profile:     h264Profile(),
		Constraints: Constraints{MaxBitrate: 20_000_000, MaxResolution: "1080p"},
		Scope:       access.Scope{AllLibraries: true},
	})
	if err != nil || unsup != nil || busy != nil {
		t.Fatalf("Negotiate: err=%v unsup=%v busy=%v", err, unsup, busy)
	}
	if !IsDemuxed(dec) {
		t.Fatalf("expected demuxed decision, got tier=%q", dec.Tier)
	}
	return dec, sess
}

func newElevenAudioService(t *testing.T) *Service {
	t.Helper()
	f := elevenAudioStreamsFile()
	detail := store.TitleDetail{Editions: []store.Edition{{ID: "e1", Name: "2160p", Files: []store.File{f}}}}
	detail.Title.ID = "t1"
	return NewService(remuxSelStore{detail: detail}, &fakeRunner{}, t.TempDir(), Governance{})
}

// TestNegotiateDoesNotBlockOnAudioLengthProbe: regression test for obelo-server-goev.
// Negotiate must NOT probe audio stream lengths eagerly — even with 11 audio streams
// and a prober that blocks until its context is canceled, POST /titles/{id}/playback
// returns immediately with zero audio probes invoked.
func TestNegotiateDoesNotBlockOnAudioLengthProbe(t *testing.T) {
	t.Parallel()
	if audioDurationProbeTimeout >= keyframeProbeTimeout {
		t.Fatalf("audioDurationProbeTimeout (%v) must be shorter than keyframeProbeTimeout (%v)", audioDurationProbeTimeout, keyframeProbeTimeout)
	}

	svc := newElevenAudioService(t)
	var calls atomic.Int32
	svc.probeAudioStreamEnd = func(ctx context.Context, path string, streamIndex int, containerSec float64) (float64, error) {
		calls.Add(1)
		<-ctx.Done()
		return 0, ctx.Err()
	}

	start := time.Now()
	_, sess := negotiateDemuxedTranscode(t, svc)
	elapsed := time.Since(start)

	if calls.Load() != 0 {
		t.Errorf("Negotiate invoked audio length probe %d times, want 0", calls.Load())
	}
	if elapsed > 500*time.Millisecond {
		t.Errorf("Negotiate took %v, want immediate return without waiting on audio probes", elapsed)
	}
	svc.Sessions().End(sess.ID)
}

// TestLazyAudioProbeOnlyProbesRequestedRendition: only the audio rendition(s) the
// client actually requests are probed, each at most once, and the probed length
// sizes that rendition's playlist while untouched streams are never probed.
func TestLazyAudioProbeOnlyProbesRequestedRendition(t *testing.T) {
	t.Parallel()

	svc := newElevenAudioService(t)
	var mu sync.Mutex
	var probedIndices []int
	svc.probeAudioStreamEnd = func(ctx context.Context, path string, streamIndex int, containerSec float64) (float64, error) {
		mu.Lock()
		probedIndices = append(probedIndices, streamIndex)
		mu.Unlock()
		return 15.9, nil
	}

	_, sess := negotiateDemuxedTranscode(t, svc)
	defer svc.Sessions().End(sess.ID)

	mu.Lock()
	if len(probedIndices) != 0 {
		t.Fatalf("Negotiate probed %v, want none", probedIndices)
	}
	mu.Unlock()

	// Request stream a-3 (stream index 4): probed once, sized to 4 segments (15.9 s)
	// rather than the 16.5 s container's 5 segments.
	rt3, err := svc.Sessions().EnsureAudioRuntime(sess.ID, "a-3")
	if err != nil {
		t.Fatalf("EnsureAudioRuntime a-3: %v", err)
	}
	if rt3.segmentCount != 4 {
		t.Errorf("a-3 segmentCount = %d, want 4 (probed 15.9 s)", rt3.segmentCount)
	}
	// Repeat request reuses the cached runtime without re-probing.
	rt3Again, err := svc.Sessions().EnsureAudioRuntime(sess.ID, "a-3")
	if err != nil {
		t.Fatalf("EnsureAudioRuntime a-3 (second): %v", err)
	}
	if rt3Again != rt3 {
		t.Errorf("second EnsureAudioRuntime minted a different runtime")
	}

	mu.Lock()
	if len(probedIndices) != 1 || probedIndices[0] != 4 {
		t.Errorf("probed indices after a-3 = %v, want [4]", probedIndices)
	}
	mu.Unlock()

	// Switching to a-7 (stream index 8) probes only a-7; the other 9 tracks stay unprobed.
	rt7, err := svc.Sessions().EnsureAudioRuntime(sess.ID, "a-7")
	if err != nil {
		t.Fatalf("EnsureAudioRuntime a-7: %v", err)
	}
	if rt7.segmentCount != 4 {
		t.Errorf("a-7 segmentCount = %d, want 4", rt7.segmentCount)
	}
	mu.Lock()
	if len(probedIndices) != 2 || probedIndices[1] != 8 {
		t.Errorf("probed indices after a-7 = %v, want [4 8]", probedIndices)
	}
	mu.Unlock()
}

// TestLazyAudioProbeTimeoutFallsBackToContainerDuration: a stalled audio probe is
// bounded by the short audio probe timeout (not keyframeProbeTimeout), falls back
// cleanly to the container duration, and is cached so subsequent segment requests
// never pay the timeout again.
func TestLazyAudioProbeTimeoutFallsBackToContainerDuration(t *testing.T) {
	t.Parallel()

	svc := newElevenAudioService(t)
	svc.audioProbeTimeout = 60 * time.Millisecond
	var calls atomic.Int32
	svc.probeAudioStreamEnd = func(ctx context.Context, path string, streamIndex int, containerSec float64) (float64, error) {
		calls.Add(1)
		<-ctx.Done()
		return 0, ctx.Err()
	}

	_, sess := negotiateDemuxedTranscode(t, svc)
	defer svc.Sessions().End(sess.ID)

	start := time.Now()
	rt, err := svc.Sessions().EnsureAudioRuntime(sess.ID, "a-0")
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("EnsureAudioRuntime a-0: %v", err)
	}
	if elapsed > 1*time.Second {
		t.Errorf("timed-out lazy probe took %v, expected bounded ~60ms timeout", elapsed)
	}
	// Container is 16500 ms → 5 segments of 4 s.
	if rt.segmentCount != 5 {
		t.Errorf("fallback segmentCount = %d, want 5 (container duration)", rt.segmentCount)
	}
	// Subsequent calls must not re-probe.
	if _, err := svc.Sessions().EnsureAudioRuntime(sess.ID, "a-0"); err != nil {
		t.Fatalf("second EnsureAudioRuntime a-0: %v", err)
	}
	if calls.Load() != 1 {
		t.Errorf("probe called %d times, want 1", calls.Load())
	}
}

// TestLazyAudioProbeDeduplicatesAndCancelsOnEnd: concurrent callers for the same
// rendition share one in-flight probe without holding Manager.mu, and ending a
// session cancels an in-flight probe and refuses to resurrect the runtime.
func TestLazyAudioProbeDeduplicatesAndCancelsOnEnd(t *testing.T) {
	t.Parallel()

	t.Run("deduplicates concurrent callers without holding manager lock", func(t *testing.T) {
		t.Parallel()
		svc := newElevenAudioService(t)
		entered := make(chan struct{})
		release := make(chan struct{})
		var calls atomic.Int32
		svc.probeAudioStreamEnd = func(ctx context.Context, path string, streamIndex int, containerSec float64) (float64, error) {
			if calls.Add(1) == 1 {
				close(entered)
			}
			<-release
			return 15.9, nil
		}

		_, sess := negotiateDemuxedTranscode(t, svc)
		defer svc.Sessions().End(sess.ID)

		var (
			rt1, rt2   *hlsRuntime
			err1, err2 error
			wg         sync.WaitGroup
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			rt1, err1 = svc.Sessions().EnsureAudioRuntime(sess.ID, "a-0")
		}()
		<-entered

		// Manager.mu must NOT be held while the probe runs.
		if _, ok := svc.Sessions().Get(sess.ID); !ok {
			t.Fatalf("Sessions().Get failed while probe in flight")
		}

		// Launch a second concurrent caller for the same stream; give it a moment to
		// park on the in-flight probe, then release.
		go func() {
			defer wg.Done()
			rt2, err2 = svc.Sessions().EnsureAudioRuntime(sess.ID, "a-0")
		}()
		time.Sleep(20 * time.Millisecond)
		close(release)
		wg.Wait()

		if err1 != nil || err2 != nil {
			t.Fatalf("EnsureAudioRuntime errors: %v, %v", err1, err2)
		}
		if rt1 != rt2 {
			t.Errorf("concurrent callers got distinct runtimes")
		}
		if rt1.segmentCount != 4 {
			t.Errorf("segmentCount = %d, want 4", rt1.segmentCount)
		}
		if calls.Load() != 1 {
			t.Errorf("probe called %d times for concurrent callers, want 1", calls.Load())
		}
	})

	t.Run("cancels in-flight probe when session ends", func(t *testing.T) {
		t.Parallel()
		svc := newElevenAudioService(t)
		svc.audioProbeTimeout = 10 * time.Second
		entered := make(chan struct{})
		canceled := make(chan struct{})
		svc.probeAudioStreamEnd = func(ctx context.Context, path string, streamIndex int, containerSec float64) (float64, error) {
			close(entered)
			<-ctx.Done()
			close(canceled)
			return 0, ctx.Err()
		}

		_, sess := negotiateDemuxedTranscode(t, svc)

		errCh := make(chan error, 1)
		go func() {
			_, err := svc.Sessions().EnsureAudioRuntime(sess.ID, "a-0")
			errCh <- err
		}()
		<-entered

		if !svc.Sessions().End(sess.ID) {
			t.Fatalf("End returned false")
		}

		select {
		case <-canceled:
		case <-time.After(1 * time.Second):
			t.Fatalf("in-flight probe context was not canceled on session End")
		}

		select {
		case err := <-errCh:
			if !errors.Is(err, ErrNoAudioRendition) {
				t.Errorf("EnsureAudioRuntime err after End = %v, want ErrNoAudioRendition", err)
			}
		case <-time.After(1 * time.Second):
			t.Fatalf("EnsureAudioRuntime did not return after End")
		}
	})
}
