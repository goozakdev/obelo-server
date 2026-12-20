package lyrics_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/goozakdev/obelo-server/internal/lyrics"
)

// TestParseLRCBoundsMultiStampAmplification verifies Finding #2:
// a 32 KiB crafted .lrc with hundreds of leading timestamps on one long line
// cannot amplify into a multi-megabyte synced lyrics object.
func TestParseLRCBoundsMultiStampAmplification(t *testing.T) {
	const n = 2340 // ~32 KiB: 7*2340 + 7*2340
	crafted := strings.Repeat("[00:00]", n) + strings.Repeat("a", 7*n) + "\n"
	l, ok := lyrics.ParseLRC(crafted)
	if !ok {
		return // cleanly dropped
	}
	var total int
	for _, ln := range l.Lines {
		total += len(ln.Text)
	}
	if len(l.Lines) > 5000 || total > 1<<20 {
		t.Fatalf("crafted LRC amplified to %d lines / %d text bytes", len(l.Lines), total)
	}
}

// TestLocalLyricsRefusesSymlinkSidecar verifies Finding #3 (.lrc path):
// a symlinked song.lrc pointing outside the folder must not be read.
func TestLocalLyricsRefusesSymlinkSidecar(t *testing.T) {
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("TOP-SECRET-CANARY\n"), 0o600); err != nil {
		t.Fatalf("write secret: %v", err)
	}

	musicDir := t.TempDir()
	audioPath := filepath.Join(musicDir, "song.flac")
	if err := os.WriteFile(audioPath, []byte("dummy"), 0o600); err != nil {
		t.Fatalf("write audio: %v", err)
	}
	if err := os.Symlink(secret, filepath.Join(musicDir, "song.lrc")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	l, ok := lyrics.Local(audioPath, nil)
	if ok {
		t.Fatalf("lyrics.Local followed symlinked .lrc and returned %+v", l)
	}
}
