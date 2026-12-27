package playback

import (
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/goozakdev/obelo-server/internal/access"
	"github.com/goozakdev/obelo-server/internal/store"
	"github.com/goozakdev/obelo-server/internal/transcode"
)

func requireFFmpeg(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not on PATH")
	}
}

func runFFmpegFixture(t *testing.T, args ...string) {
	t.Helper()
	cmd := exec.Command("ffmpeg", append([]string{"-nostdin", "-y", "-hide_banner", "-loglevel", "error"}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg %v failed: %v\n%s", args, err, out)
	}
}

type probeResult struct {
	Streams []struct {
		CodecType  string `json:"codec_type"`
		CodecName  string `json:"codec_name"`
		Width      int    `json:"width"`
		Height     int    `json:"height"`
		Channels   int    `json:"channels"`
		SampleRate string `json:"sample_rate"`
		StartTime  string `json:"start_time"`
	} `json:"streams"`
	Format struct {
		Duration string `json:"duration"`
	} `json:"format"`
}

func probeMedia(t *testing.T, path string) probeResult {
	t.Helper()
	cmd := exec.Command("ffprobe", "-v", "error", "-show_streams", "-show_format", "-of", "json", path)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("ffprobe %s failed: %v\n%s", path, err, out)
	}
	var res probeResult
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatalf("parse ffprobe JSON for %s: %v\n%s", path, err, out)
	}
	return res
}

func parsePlaylistSegments(playlist []byte) []string {
	var segs []string
	for _, line := range strings.Split(string(playlist), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		segs = append(segs, line)
	}
	return segs
}

// obelo-server-woxh: Multi-part transcode where part 1 is V+A and part 2 is V+V+A
// must produce ALL segments cleanly across both parts without stalling or 404ing.
func TestMultiPartMismatchedLayoutRealFFmpeg(t *testing.T) {
	requireFFmpeg(t)
	tmp := t.TempDir()
	p1Path := filepath.Join(tmp, "Movie - part1.mkv")
	p2Path := filepath.Join(tmp, "Movie - part2.mkv")

	// Part 1: 6s, 640x360 H.264 + AAC 44100 stereo (V + A).
	runFFmpegFixture(t,
		"-f", "lavfi", "-i", "testsrc=duration=6:size=640x360:rate=25",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=6:sample_rate=44100",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-ac", "2",
		p1Path,
	)
	// Part 2: 6s, V0 = 1280x720 H.264 (above 480p ceiling), V1 = 640x360 H.264, A0 = AAC 48000 stereo (V + V + A).
	runFFmpegFixture(t,
		"-f", "lavfi", "-i", "testsrc2=duration=6:size=1280x720:rate=30",
		"-f", "lavfi", "-i", "smptebars=duration=6:size=640x360:rate=25",
		"-f", "lavfi", "-i", "sine=frequency=880:duration=6:sample_rate=48000",
		"-map", "0:v", "-map", "1:v", "-map", "2:a",
		"-c:v:0", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-c:v:1", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-ac", "2",
		p2Path,
	)

	p1 := store.File{
		ID: "f1", Path: p1Path, Container: "matroska,webm",
		VideoCodec: "h264", AudioCodec: "aac", Width: 640, Height: 360,
		DurationMs: 6000, Present: true, PartOrdinal: 1,
		Streams: []store.Stream{
			{ID: "f1v0", Index: 0, Kind: "video", Codec: "h264", Width: 640, Height: 360, IsDefault: true},
			{ID: "f1a0", Index: 1, Kind: "audio", Codec: "aac", Channels: 2, Language: "eng", IsDefault: true},
		},
	}
	p2 := store.File{
		ID: "f2", Path: p2Path, Container: "matroska,webm",
		VideoCodec: "h264", AudioCodec: "aac", Width: 1280, Height: 720,
		DurationMs: 6000, Present: true, PartOrdinal: 2,
		Streams: []store.Stream{
			{ID: "f2v0", Index: 0, Kind: "video", Codec: "h264", Width: 1280, Height: 720},
			{ID: "f2v1", Index: 1, Kind: "video", Codec: "h264", Width: 640, Height: 360, IsDefault: true},
			{ID: "f2a0", Index: 2, Kind: "audio", Codec: "aac", Channels: 2, Language: "eng", IsDefault: true},
		},
	}

	svc := NewService(
		ceilingStore{detail: titleWith(store.Edition{ID: "e1", Files: []store.File{p1, p2}})},
		transcode.FFmpeg{},
		filepath.Join(tmp, "scratch"),
		Governance{},
	)
	svc.SetCanTranscode(true)
	t.Cleanup(func() { svc.EndAllSessions() })

	req := Request{
		UserID: "u1", TitleID: "t1",
		Profile: DeviceProfile{
			Containers:       []string{"mkv", "mp4"},
			VideoCodecs:      []VideoCodecSupport{{Codec: "h264", MaxResolution: "2160p"}},
			AudioCodecs:      []string{"aac"},
			MaxAudioChannels: 8,
		},
		Scope: access.Scope{LibraryIDs: []string{""}, MaxResolution: "480p"},
	}
	dec, sess, unsup, busy, err := svc.Negotiate(req)
	if err != nil || unsup != nil || busy != nil {
		t.Fatalf("Negotiate failed: err=%v unsup=%+v busy=%+v", err, unsup, busy)
	}
	if dec.Tier != TierTranscode || dec.VideoCopy {
		t.Fatalf("tier=%s videoCopy=%v, want video-encoding transcode", dec.Tier, dec.VideoCopy)
	}

	pl, err := svc.HLSPlaylist("u1", sess.ID)
	if err != nil {
		t.Fatalf("HLSPlaylist: %v", err)
	}
	segs := parsePlaylistSegments(pl)
	if len(segs) != 3 {
		t.Fatalf("got %d segments (%v), want 3 covering 12s across both parts", len(segs), segs)
	}

	for _, name := range segs {
		data, err := svc.HLSSegment("u1", sess.ID, name)
		if err != nil {
			t.Fatalf("HLSSegment(%s) failed: %v", name, err)
		}
		if len(data) == 0 {
			t.Fatalf("HLSSegment(%s) returned 0 bytes", name)
		}
		pr := probeMedia(t, filepath.Join(sess.ScratchDir, name))
		var gotVideo, gotAudio bool
		for _, st := range pr.Streams {
			switch st.CodecType {
			case "video":
				gotVideo = true
				if st.CodecName != "h264" || st.Width != 640 || st.Height != 360 {
					t.Errorf("%s video = %s %dx%d, want h264 640x360", name, st.CodecName, st.Width, st.Height)
				}
			case "audio":
				gotAudio = true
				if st.CodecName != "aac" || st.Channels != 2 {
					t.Errorf("%s audio = %s %dch, want aac 2ch", name, st.CodecName, st.Channels)
				}
			}
		}
		if !gotVideo || !gotAudio {
			t.Errorf("%s missing stream (video=%v audio=%v)", name, gotVideo, gotAudio)
		}
		if dur, _ := strconv.ParseFloat(pr.Format.Duration, 64); dur < 1.0 {
			t.Errorf("%s duration = %q, want >= 1s", name, pr.Format.Duration)
		}
	}
}

// obelo-server-kcgc & obelo-server-9hug: Multi-part transcode where part 1 is
// H.264 640x360 + AAC stereo and part 2 is HEVC 320x240 + AC3 5.1 (on a client that
// decodes both) must produce ALL valid, probeable segments across both parts, and
// seeking directly into part 2 must also produce a valid segment with correct PTS.
func TestMultiPartMixedCodecsAndResolutionsRealFFmpeg(t *testing.T) {
	requireFFmpeg(t)
	tmp := t.TempDir()
	p1Path := filepath.Join(tmp, "Film - part1.mkv")
	p2Path := filepath.Join(tmp, "Film - part2.mkv")

	// Part 1: 6s, 640x360 (16:9) H.264 + AAC 44100 stereo.
	runFFmpegFixture(t,
		"-f", "lavfi", "-i", "testsrc=duration=6:size=640x360:rate=25",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=6:sample_rate=44100",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-c:a", "aac", "-ac", "2",
		p1Path,
	)
	// Part 2: 6s, 320x240 (4:3) HEVC + AC3 48000 5.1.
	runFFmpegFixture(t,
		"-f", "lavfi", "-i", "testsrc2=duration=6:size=320x240:rate=30",
		"-f", "lavfi", "-i", "sine=frequency=880:duration=6:sample_rate=48000",
		"-c:v", "libx265", "-preset", "ultrafast", "-x265-params", "log-level=error", "-pix_fmt", "yuv420p",
		"-c:a", "ac3", "-ac", "6",
		p2Path,
	)

	p1 := store.File{
		ID: "f1", Path: p1Path, Container: "matroska,webm",
		VideoCodec: "h264", AudioCodec: "aac", Width: 640, Height: 360,
		DurationMs: 6000, Present: true, PartOrdinal: 1,
		Streams: []store.Stream{
			{ID: "f1v0", Index: 0, Kind: "video", Codec: "h264", Width: 640, Height: 360, IsDefault: true},
			{ID: "f1a0", Index: 1, Kind: "audio", Codec: "aac", Channels: 2, Language: "eng", IsDefault: true},
		},
	}
	p2 := store.File{
		ID: "f2", Path: p2Path, Container: "matroska,webm",
		VideoCodec: "hevc", AudioCodec: "ac3", Width: 320, Height: 240,
		DurationMs: 6000, Present: true, PartOrdinal: 2,
		Streams: []store.Stream{
			{ID: "f2v0", Index: 0, Kind: "video", Codec: "hevc", Width: 320, Height: 240, IsDefault: true},
			{ID: "f2a0", Index: 1, Kind: "audio", Codec: "ac3", Channels: 6, Language: "eng", IsDefault: true},
		},
	}

	svc := NewService(
		ceilingStore{detail: titleWith(store.Edition{ID: "e1", Files: []store.File{p1, p2}})},
		transcode.FFmpeg{},
		filepath.Join(tmp, "scratch"),
		Governance{},
	)
	svc.SetCanTranscode(true)
	t.Cleanup(func() { svc.EndAllSessions() })

	req := Request{
		UserID: "u1", TitleID: "t1",
		Profile: DeviceProfile{
			Containers: []string{"mkv", "mp4"},
			VideoCodecs: []VideoCodecSupport{
				{Codec: "h264", MaxResolution: "2160p"},
				{Codec: "hevc", MaxResolution: "2160p"},
			},
			AudioCodecs:      []string{"aac", "ac3"},
			MaxAudioChannels: 8,
		},
		Scope: access.Scope{LibraryIDs: []string{""}},
	}
	dec, sess, unsup, busy, err := svc.Negotiate(req)
	if err != nil || unsup != nil || busy != nil {
		t.Fatalf("Negotiate failed: err=%v unsup=%+v busy=%+v", err, unsup, busy)
	}
	if dec.Tier != TierTranscode || dec.VideoCopy {
		t.Fatalf("tier=%s videoCopy=%v, want transcode for mixed H.264+AAC / HEVC+AC3", dec.Tier, dec.VideoCopy)
	}

	pl, err := svc.HLSPlaylist("u1", sess.ID)
	if err != nil {
		t.Fatalf("HLSPlaylist: %v", err)
	}
	segs := parsePlaylistSegments(pl)
	if len(segs) != 3 {
		t.Fatalf("got %d segments (%v), want 3", len(segs), segs)
	}
	for _, name := range segs {
		if _, err := svc.HLSSegment("u1", sess.ID, name); err != nil {
			t.Fatalf("HLSSegment(%s) failed: %v", name, err)
		}
		pr := probeMedia(t, filepath.Join(sess.ScratchDir, name))
		var gotVideo, gotAudio bool
		for _, st := range pr.Streams {
			switch st.CodecType {
			case "video":
				gotVideo = true
				if st.CodecName != "h264" || st.Width != 640 || st.Height != 360 {
					t.Errorf("%s video = %s %dx%d, want h264 640x360", name, st.CodecName, st.Width, st.Height)
				}
			case "audio":
				gotAudio = true
				if st.CodecName != "aac" || st.Channels != 2 {
					t.Errorf("%s audio = %s %dch, want aac 2ch", name, st.CodecName, st.Channels)
				}
			}
		}
		if !gotVideo || !gotAudio {
			t.Errorf("%s missing stream (video=%v audio=%v)", name, gotVideo, gotAudio)
		}
	}

	// Verify seek realignment directly into part 2 (StartSeconds=8 -> skips 6s part 1,
	// seeks 2s into part 2, emits segment002.ts with output_ts_offset=8).
	seekDir := filepath.Join(tmp, "seek-out")
	if err := exec.Command("mkdir", "-p", seekDir).Run(); err != nil {
		t.Fatalf("mkdir seekDir: %v", err)
	}
	primary, _, _ := svc.hlsArgsBuilders(req.Profile, req.Constraints, dec, nil)
	seekArgs := primary(seekDir, transcode.SeekOffset{StartNumber: 2, StartSeconds: 8})
	job, err := (transcode.FFmpeg{}).Start(context.Background(), seekArgs)
	if err != nil {
		t.Fatalf("start seek job: %v", err)
	}
	if err := job.Wait(); err != nil {
		t.Fatalf("seek job failed: %v\nargs: %v", err, seekArgs)
	}
	pr := probeMedia(t, filepath.Join(seekDir, "segment002.ts"))
	var gotVideo, gotAudio bool
	for _, st := range pr.Streams {
		if st.CodecType == "video" {
			gotVideo = true
			if st.CodecName != "h264" || st.Width != 640 || st.Height != 360 {
				t.Errorf("seeked segment002.ts video = %s %dx%d, want h264 640x360", st.CodecName, st.Width, st.Height)
			}
			if stTime, _ := strconv.ParseFloat(st.StartTime, 64); stTime < 8.0 {
				t.Errorf("seeked segment002.ts video start_time = %q, want >= 8.0", st.StartTime)
			}
		}
		if st.CodecType == "audio" {
			gotAudio = true
			if st.CodecName != "aac" || st.Channels != 2 {
				t.Errorf("seeked segment002.ts audio = %s %dch, want aac 2ch", st.CodecName, st.Channels)
			}
		}
	}
	if !gotVideo || !gotAudio {
		t.Errorf("seeked segment002.ts missing stream (video=%v audio=%v)", gotVideo, gotAudio)
	}
}

// Multi-part DEMUXED session (2 audio tracks) with mismatched layouts and mixed
// audio codecs across parts: both the video-only variant and every in-band audio
// rendition must deliver all segments cleanly across both parts.
func TestMultiPartDemuxedAudioRenditionsRealFFmpeg(t *testing.T) {
	requireFFmpeg(t)
	tmp := t.TempDir()
	p1Path := filepath.Join(tmp, "Show - part1.mkv")
	p2Path := filepath.Join(tmp, "Show - part2.mkv")

	// Part 1: 6s, V0 (h264 320x240) + A0 (eng aac 2ch) + A1 (fra ac3 2ch).
	runFFmpegFixture(t,
		"-f", "lavfi", "-i", "testsrc=duration=6:size=320x240:rate=25",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=6:sample_rate=44100",
		"-f", "lavfi", "-i", "sine=frequency=660:duration=6:sample_rate=48000",
		"-map", "0:v", "-map", "1:a", "-map", "2:a",
		"-c:v", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-c:a:0", "aac", "-ac:a:0", "2",
		"-c:a:1", "ac3", "-ac:a:1", "2",
		p1Path,
	)
	// Part 2: 6s, V0 (h264 640x360) + V1 (h264 320x240) + A0 (eng ac3 2ch) + A1 (fra aac 2ch).
	runFFmpegFixture(t,
		"-f", "lavfi", "-i", "testsrc2=duration=6:size=640x360:rate=25",
		"-f", "lavfi", "-i", "smptebars=duration=6:size=320x240:rate=25",
		"-f", "lavfi", "-i", "sine=frequency=550:duration=6:sample_rate=48000",
		"-f", "lavfi", "-i", "sine=frequency=770:duration=6:sample_rate=44100",
		"-map", "0:v", "-map", "1:v", "-map", "2:a", "-map", "3:a",
		"-c:v:0", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-c:v:1", "libx264", "-preset", "ultrafast", "-pix_fmt", "yuv420p",
		"-c:a:0", "ac3", "-ac:a:0", "2",
		"-c:a:1", "aac", "-ac:a:1", "2",
		p2Path,
	)

	p1 := store.File{
		ID: "f1", Path: p1Path, Container: "matroska,webm",
		VideoCodec: "h264", AudioCodec: "aac", Width: 320, Height: 240,
		DurationMs: 6000, Present: true, PartOrdinal: 1,
		Streams: []store.Stream{
			{ID: "f1v0", Index: 0, Kind: "video", Codec: "h264", Width: 320, Height: 240, IsDefault: true},
			{ID: "f1a0", Index: 1, Kind: "audio", Codec: "aac", Channels: 2, Language: "eng", IsDefault: true},
			{ID: "f1a1", Index: 2, Kind: "audio", Codec: "ac3", Channels: 2, Language: "fra"},
		},
	}
	p2 := store.File{
		ID: "f2", Path: p2Path, Container: "matroska,webm",
		VideoCodec: "h264", AudioCodec: "ac3", Width: 640, Height: 360,
		DurationMs: 6000, Present: true, PartOrdinal: 2,
		Streams: []store.Stream{
			{ID: "f2v0", Index: 0, Kind: "video", Codec: "h264", Width: 640, Height: 360},
			{ID: "f2v1", Index: 1, Kind: "video", Codec: "h264", Width: 320, Height: 240, IsDefault: true},
			{ID: "f2a0", Index: 2, Kind: "audio", Codec: "ac3", Channels: 2, Language: "eng", IsDefault: true},
			{ID: "f2a1", Index: 3, Kind: "audio", Codec: "aac", Channels: 2, Language: "fra"},
		},
	}

	svc := NewService(
		ceilingStore{detail: titleWith(store.Edition{ID: "e1", Files: []store.File{p1, p2}})},
		transcode.FFmpeg{},
		filepath.Join(tmp, "scratch"),
		Governance{},
	)
	svc.SetCanTranscode(true)
	t.Cleanup(func() { svc.EndAllSessions() })

	req := Request{
		UserID: "u1", TitleID: "t1",
		Profile: DeviceProfile{
			Containers:       []string{"mkv", "mp4"},
			VideoCodecs:      []VideoCodecSupport{{Codec: "h264", MaxResolution: "2160p"}},
			AudioCodecs:      []string{"aac", "ac3"},
			MaxAudioChannels: 8,
		},
		Scope: access.Scope{LibraryIDs: []string{""}},
	}
	dec, sess, unsup, busy, err := svc.Negotiate(req)
	if err != nil || unsup != nil || busy != nil {
		t.Fatalf("Negotiate failed: err=%v unsup=%+v busy=%+v", err, unsup, busy)
	}
	if !IsDemuxed(dec) || dec.Tier != TierTranscode || dec.VideoCopy {
		t.Fatalf("demuxed=%v tier=%s videoCopy=%v, want demuxed video-encoding transcode", IsDemuxed(dec), dec.Tier, dec.VideoCopy)
	}

	// Verify all video segments.
	vpl, err := svc.HLSPlaylist("u1", sess.ID)
	if err != nil {
		t.Fatalf("HLSPlaylist: %v", err)
	}
	for _, name := range parsePlaylistSegments(vpl) {
		if _, err := svc.HLSSegment("u1", sess.ID, name); err != nil {
			t.Fatalf("HLSSegment(%s): %v", name, err)
		}
		pr := probeMedia(t, filepath.Join(sess.ScratchDir, name))
		if len(pr.Streams) != 1 || pr.Streams[0].CodecName != "h264" || pr.Streams[0].Width != 320 || pr.Streams[0].Height != 240 {
			t.Errorf("%s streams = %+v, want single h264 320x240 video", name, pr.Streams)
		}
	}

	// Verify all segments of BOTH audio renditions.
	for _, streamID := range []string{"f1a0", "f1a1"} {
		apl, err := svc.HLSAudioRendition("u1", sess.ID, streamID)
		if err != nil {
			t.Fatalf("HLSAudioRendition(%s): %v", streamID, err)
		}
		aSegs := parsePlaylistSegments(apl)
		if len(aSegs) != 3 {
			t.Fatalf("rendition %s got %d segments (%v), want 3", streamID, len(aSegs), aSegs)
		}
		for _, name := range aSegs {
			if _, err := svc.HLSAudioSegment("u1", sess.ID, streamID, name); err != nil {
				t.Fatalf("HLSAudioSegment(%s, %s): %v", streamID, name, err)
			}
			pr := probeMedia(t, filepath.Join(sess.ScratchDir, name))
			if len(pr.Streams) != 1 || pr.Streams[0].CodecName != "aac" || pr.Streams[0].Channels != 2 {
				t.Errorf("%s streams = %+v, want single aac 2ch audio", name, pr.Streams)
			}
		}
	}
}
