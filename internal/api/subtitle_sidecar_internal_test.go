package api

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goozakdev/obelo-server/internal/playback"
	"github.com/goozakdev/obelo-server/internal/store"
)

const srtCue = "1\n00:00:00,000 --> 00:00:01,000\nhello\n"

func sidecarDetail(path string) store.TitleDetail {
	return store.TitleDetail{Subtitles: []store.Subtitle{
		{ID: "sub1", Source: "sidecar", Kind: "text", Codec: "srt", Path: path},
	}}
}

// TestSidecarSubtitleWithinCapIsServed pins the happy path the cap must not break.
func TestSidecarSubtitleWithinCapIsServed(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.srt")
	if err := os.WriteFile(p, []byte(srtCue), 0o644); err != nil {
		t.Fatal(err)
	}
	d := sidecarDetail(p)
	if got, err := subtitleVTT(context.Background(), d, "sub1"); err != nil || !strings.Contains(string(got), "hello") {
		t.Errorf("subtitleVTT = %q, %v", got, err)
	}
	if got, err := subtitleOriginal(context.Background(), d, "sub1", "srt"); err != nil || string(got) != srtCue {
		t.Errorf("subtitleOriginal = %q, %v", got, err)
	}
}

// TestSidecarSubtitleOverCapIsRefused: a sidecar past the cap is "not found" on both
// the WebVTT and original-format paths, and is never read or converted.
func TestSidecarSubtitleOverCapIsRefused(t *testing.T) {
	p := filepath.Join(t.TempDir(), "big.srt")
	big := strings.Repeat(srtCue+"\n", (maxSidecarSubtitleBytes/len(srtCue))+2)
	if err := os.WriteFile(p, []byte(big), 0o644); err != nil {
		t.Fatal(err)
	}
	d := sidecarDetail(p)
	if _, err := subtitleVTT(context.Background(), d, "sub1"); !errors.Is(err, errSubtitleNotFound) {
		t.Errorf("subtitleVTT over cap err = %v, want errSubtitleNotFound", err)
	}
	if _, err := subtitleOriginal(context.Background(), d, "sub1", "srt"); !errors.Is(err, errSubtitleNotFound) {
		t.Errorf("subtitleOriginal over cap err = %v, want errSubtitleNotFound", err)
	}
}

// TestSidecarSubtitleThatIsNotARegularFileIsRefused: a directory named like a sidecar.
func TestSidecarSubtitleThatIsNotARegularFileIsRefused(t *testing.T) {
	d := sidecarDetail(t.TempDir())
	if _, err := subtitleVTT(context.Background(), d, "sub1"); !errors.Is(err, errSubtitleNotFound) {
		t.Errorf("subtitleVTT on a directory err = %v, want errSubtitleNotFound", err)
	}
	if _, err := subtitleOriginal(context.Background(), d, "sub1", "srt"); !errors.Is(err, errSubtitleNotFound) {
		t.Errorf("subtitleOriginal on a directory err = %v, want errSubtitleNotFound", err)
	}
}

// TestHLSFileNameOKRejectsEverythingButASingleLocalElement: the {file} gate of both
// HLS routes must refuse either separator and any traversal, so no name can leave the
// session scratch dir on a platform where '\' separates path elements.
func TestHLSFileNameOKRejectsEverythingButASingleLocalElement(t *testing.T) {
	for _, ok := range []string{"index.m3u8", "segment000.ts", "segment1234.m4s", "init.mp4", "audio_a1b2-c3_004.ts", "subs_0e8c-1_002.vtt", "master.m3u8"} {
		if !hlsFileNameOK(ok) {
			t.Errorf("hlsFileNameOK(%q) = false, want true", ok)
		}
	}
	for _, bad := range []string{
		"", ".", "..", "a/b", "/abs", "../x", `..\x`, `..\..\..\windows\win.ini`, `a\b`, `\x`,
		"x\x00y", "C:x", `C:\x`, "a:b.ts",
	} {
		if hlsFileNameOK(bad) {
			t.Errorf("hlsFileNameOK(%q) = true, want false", bad)
		}
	}
}

// TestWholeSubtitleVTTRefusesAnUnsafeSubtitleID: the subs_<subID> cache path is built
// from a URL-supplied id, so an id that is not a single local element is refused
// before any filesystem read (here a file planted where the traversal would land).
func TestWholeSubtitleVTTRefusesAnUnsafeSubtitleID(t *testing.T) {
	scratch := filepath.Join(t.TempDir(), "scratch")
	if err := os.MkdirAll(scratch, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(scratch), "x.vtt"), []byte("WEBVTT\n\nsecret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(scratch, "x.vtt"), []byte("WEBVTT\n\nsecret\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sctx := playback.SessionSubtitleContext{ScratchDir: scratch}
	for _, id := range []string{"../../x", `..\..\x`, "a/b", "", ".."} {
		if _, err := wholeSubtitleVTT(context.Background(), sctx, id); !errors.Is(err, errSubtitleNotFound) {
			t.Errorf("wholeSubtitleVTT(%q) err = %v, want errSubtitleNotFound", id, err)
		}
		if _, err := subtitleSegmentCues(context.Background(), sctx, id); !errors.Is(err, errSubtitleNotFound) {
			t.Errorf("subtitleSegmentCues(%q) err = %v, want errSubtitleNotFound", id, err)
		}
	}
}

// TestSubtitleCacheReadRefusesAnOversizedFile: the cached whole-file VTT is re-read
// through the same cap, so a planted or runaway cache file falls back to re-deriving.
func TestSubtitleCacheReadRefusesAnOversizedFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "subfull_x.vtt")
	if err := os.WriteFile(p, []byte(strings.Repeat("x", maxCachedSubtitleBytes+1)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readCappedRegular(p, maxCachedSubtitleBytes); err == nil {
		t.Error("readCappedRegular accepted a file over its cap")
	}
}
