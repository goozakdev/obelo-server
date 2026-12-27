package scanner

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Real-ffprobe integration for the EXTENDED Prober (issue tv-music/03 acceptance
// criterion: "real-ffprobe integration verifies tag reading through the extended
// Prober"). It generates a tagged audio file with `ffmpeg -metadata` and probes
// it with the real FFprobe, asserting the metadata tags surface on MediaInfo.Tags
// — exercising the no-new-dependency, no-new-seam tag extraction against the
// actual binary. Extends the existing sanctioned real-ffprobe allowance; skips
// when ffmpeg/ffprobe are not on PATH.

func TestFFprobeReadsMusicTags(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not on PATH")
	}

	dir := t.TempDir()
	// Write tiny tagged audio files across containers so we cover BOTH tag
	// placements ffprobe uses: format.tags (FLAC/MP3/MP4) and stream.tags (Vorbis
	// comments in OGG/Opus) — collectTags merges both.
	for _, ext := range []string{"flac", "mp3", "m4a", "ogg"} {
		out := filepath.Join(dir, "track."+ext)
		cmd := exec.Command("ffmpeg",
			"-y", "-loglevel", "error",
			"-f", "lavfi", "-i", "sine=frequency=440:duration=1",
			"-metadata", "artist=Track Artist",
			"-metadata", "album_artist=Album Artist Name",
			"-metadata", "album=Greatest Hits",
			"-metadata", "title=My Track",
			"-metadata", "track=3/12",
			"-metadata", "disc=1/2",
			"-metadata", "date=2021",
			"-metadata", "genre=Rock",
			out,
		)
		if err := cmd.Run(); err != nil {
			t.Fatalf("ffmpeg generating %s fixture: %v", ext, err)
		}

		media, err := (FFprobe{}).Probe(context.Background(), out)
		if err != nil {
			t.Fatalf("Probe(%s): %v", ext, err)
		}
		// The identity-bearing tags must surface (case-insensitive Tag accessor).
		checks := map[string]string{
			"artist":       "Track Artist",
			"album_artist": "Album Artist Name",
			"album":        "Greatest Hits",
			"title":        "My Track",
			"track":        "3/12",
			"disc":         "1/2",
			"date":         "2021",
			"genre":        "Rock",
		}
		for k, want := range checks {
			if got := media.Tag(k); got != want {
				t.Errorf("%s: Tag(%q) = %q, want %q (tags: %v)", ext, k, got, want, media.Tags)
			}
		}

		// And the extended Prober still surfaces the technical audio stream.
		if a, ok := media.PrimaryAudio(); !ok || a.Codec == "" {
			t.Errorf("%s: no audio stream from Probe (%+v)", ext, media)
		}
	}
}

// TestFFprobeTaglessMusicHasNoTags: an audio file written with NO metadata
// surfaces a nil/empty Tags map, so the music mapper falls back to the path.
func TestFFprobeTaglessMusicHasNoTags(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	out := filepath.Join(t.TempDir(), "bare.mp3")
	cmd := exec.Command("ffmpeg", "-y", "-loglevel", "error",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=1", out)
	if err := cmd.Run(); err != nil {
		t.Fatalf("ffmpeg: %v", err)
	}
	media, err := (FFprobe{}).Probe(context.Background(), out)
	if err != nil {
		t.Fatalf("Probe: %v", err)
	}
	// ffmpeg writes an "encoder" tag; the identity-bearing tags must be absent.
	for _, k := range []string{"artist", "album", "album_artist", "title"} {
		if got := media.Tag(k); got != "" {
			t.Errorf("tagless file Tag(%q) = %q, want empty", k, got)
		}
	}
	_ = os.Remove(out)
}

// TestFFprobeReadsGenuineVorbisAlbumArtistVariants writes real on-disk FLAC
// files with raw Vorbis comments (WITHOUT `ffmpeg -metadata`, which normalizes
// keys on write and hides the bug). It verifies that real ffprobe passes
// "ALBUM ARTIST" through unrewritten and that FFprobe.Probe +
// MusicIdentityFromTags still group both compilation tracks under ONE Artist
// and ONE Album.
func TestFFprobeReadsGenuineVorbisAlbumArtistVariants(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg not on PATH")
	}
	if _, err := exec.LookPath("ffprobe"); err != nil {
		t.Skip("ffprobe not on PATH")
	}

	dir := t.TempDir()
	baseFLAC := filepath.Join(dir, "base.flac")
	if out, err := exec.Command("ffmpeg",
		"-y", "-loglevel", "error",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=0.5",
		"-map_metadata", "-1",
		baseFLAC,
	).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg base flac: %v (%s)", err, out)
	}
	baseBytes, err := os.ReadFile(baseFLAC)
	if err != nil {
		t.Fatalf("read base flac: %v", err)
	}

	for _, tc := range []struct {
		name              string
		rawKey            string
		expectRawPassthru bool
	}{
		{name: "ALBUM ARTIST (foobar2000/Mp3tag)", rawKey: "ALBUM ARTIST", expectRawPassthru: true},
		{name: "ALBUMARTIST (Picard/Vorbis)", rawKey: "ALBUMARTIST"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t1Path := filepath.Join(dir, tc.rawKey+"-01.flac")
			t2Path := filepath.Join(dir, tc.rawKey+"-02.flac")
			writeFLACVorbisComments(t, baseBytes, t1Path, []string{
				"ARTIST=Artist A",
				tc.rawKey + "=Various Artists",
				"ALBUM=Summer Hits",
				"TITLE=Song One",
				"TRACKNUMBER=1",
			})
			writeFLACVorbisComments(t, baseBytes, t2Path, []string{
				"ARTIST=Artist B",
				tc.rawKey + "=Various Artists",
				"ALBUM=Summer Hits",
				"TITLE=Song Two",
				"TRACKNUMBER=2",
			})

			if tc.expectRawPassthru {
				// Sanity check: confirm raw ffprobe genuinely emits the space-spelled
				// key rather than normalizing it to album_artist.
				rawOut, err := exec.Command("ffprobe",
					"-v", "quiet", "-show_entries", "format_tags", "-of", "json", t1Path,
				).Output()
				if err != nil {
					t.Fatalf("raw ffprobe: %v", err)
				}
				var parsed struct {
					Format struct {
						Tags map[string]string `json:"tags"`
					} `json:"format"`
				}
				if err := json.Unmarshal(rawOut, &parsed); err != nil {
					t.Fatalf("unmarshal raw ffprobe: %v", err)
				}
				if parsed.Format.Tags["ALBUM ARTIST"] != "Various Artists" {
					t.Fatalf("expected raw ffprobe to pass through %q, got tags=%v", "ALBUM ARTIST", parsed.Format.Tags)
				}
				if _, hasCanonical := parsed.Format.Tags["album_artist"]; hasCanonical {
					t.Fatalf("expected raw ffprobe NOT to rewrite %q to album_artist, got tags=%v", "ALBUM ARTIST", parsed.Format.Tags)
				}
			}

			m1, err := (FFprobe{}).Probe(context.Background(), t1Path)
			if err != nil {
				t.Fatalf("Probe(t1): %v", err)
			}
			m2, err := (FFprobe{}).Probe(context.Background(), t2Path)
			if err != nil {
				t.Fatalf("Probe(t2): %v", err)
			}
			if got := m1.Tag("album_artist"); got != "Various Artists" {
				t.Errorf("t1 Tag(album_artist) = %q, want Various Artists (tags=%v)", got, m1.Tags)
			}
			if got := m2.Tag("album_artist"); got != "Various Artists" {
				t.Errorf("t2 Tag(album_artist) = %q, want Various Artists (tags=%v)", got, m2.Tags)
			}

			id1, ok1 := MusicIdentityFromTags(m1.Tags, t1Path)
			id2, ok2 := MusicIdentityFromTags(m2.Tags, t2Path)
			if !ok1 || !ok2 {
				t.Fatalf("expected both tracks to resolve (ok1=%v ok2=%v)", ok1, ok2)
			}
			if id1.AlbumArtist != "Various Artists" || id2.AlbumArtist != "Various Artists" {
				t.Errorf("AlbumArtist = %q/%q, want Various Artists", id1.AlbumArtist, id2.AlbumArtist)
			}
			if id1.ArtistKey != id2.ArtistKey {
				t.Errorf("compilation tracks fragmented: ArtistKey %q vs %q", id1.ArtistKey, id2.ArtistKey)
			}
			if id1.AlbumKey != id2.AlbumKey {
				t.Errorf("compilation tracks split album: AlbumKey %q vs %q", id1.AlbumKey, id2.AlbumKey)
			}
			if id1.Artist != "Artist A" || id2.Artist != "Artist B" {
				t.Errorf("track artists = %q/%q, want Artist A/Artist B", id1.Artist, id2.Artist)
			}
		})
	}
}

// writeFLACVorbisComments rewrites a valid FLAC file's VORBIS_COMMENT metadata
// block (type 4) with the exact KEY=VALUE comments provided, bypassing ffmpeg's
// tag-key normalization.
func writeFLACVorbisComments(t *testing.T, src []byte, dst string, comments []string) {
	t.Helper()
	if len(src) < 4 || string(src[:4]) != "fLaC" {
		t.Fatalf("not a FLAC stream")
	}

	var out bytes.Buffer
	out.WriteString("fLaC")

	off := 4
	for {
		if off+4 > len(src) {
			t.Fatalf("truncated FLAC metadata header at %d", off)
		}
		hdr := src[off]
		isLast := (hdr & 0x80) != 0
		blockType := hdr & 0x7f
		blockLen := int(src[off+1])<<16 | int(src[off+2])<<8 | int(src[off+3])
		off += 4
		if off+blockLen > len(src) {
			t.Fatalf("truncated FLAC metadata payload at %d (len %d)", off, blockLen)
		}
		if blockType != 4 { // keep STREAMINFO/etc., drop any existing VORBIS_COMMENT
			out.WriteByte(blockType) // clear isLast; our VORBIS_COMMENT will be last
			out.Write([]byte{byte(blockLen >> 16), byte(blockLen >> 8), byte(blockLen)})
			out.Write(src[off : off+blockLen])
		}
		off += blockLen
		if isLast {
			break
		}
	}

	var vc bytes.Buffer
	vendor := "obelo-test"
	_ = binary.Write(&vc, binary.LittleEndian, uint32(len(vendor)))
	vc.WriteString(vendor)
	_ = binary.Write(&vc, binary.LittleEndian, uint32(len(comments)))
	for _, c := range comments {
		_ = binary.Write(&vc, binary.LittleEndian, uint32(len(c)))
		vc.WriteString(c)
	}
	vcBytes := vc.Bytes()
	out.WriteByte(0x80 | 4) // isLast=1, blockType=VORBIS_COMMENT
	out.Write([]byte{byte(len(vcBytes) >> 16), byte(len(vcBytes) >> 8), byte(len(vcBytes))})
	out.Write(vcBytes)
	out.Write(src[off:]) // original audio frames

	if err := os.WriteFile(dst, out.Bytes(), 0o644); err != nil {
		t.Fatalf("write %s: %v", dst, err)
	}
}
