package scanner

import (
	"os"
	"path/filepath"
	"testing"
)

// TestContainedRegularFileRefusesEscapingSymlinks verifies Finding #3 at scan time.
func TestContainedRegularFileRefusesEscapingSymlinks(t *testing.T) {
	outside := t.TempDir()
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("CANARY"), 0o600); err != nil {
		t.Fatalf("write secret: %v", err)
	}

	root := t.TempDir()
	movieDir := filepath.Join(root, "Escape Movie (2001)")
	if err := os.MkdirAll(movieDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	regularPoster := filepath.Join(movieDir, "backdrop.jpg")
	if err := os.WriteFile(regularPoster, []byte("img"), 0o600); err != nil {
		t.Fatalf("write regular: %v", err)
	}
	escapePoster := filepath.Join(movieDir, "poster.jpg")
	if err := os.Symlink(secret, escapePoster); err != nil {
		t.Fatalf("symlink poster: %v", err)
	}

	roots := []string{root}
	if !isContainedRegularFile(roots, regularPoster) {
		t.Fatal("regular file inside library root was refused")
	}
	if isContainedRegularFile(roots, escapePoster) {
		t.Fatal("symlink escaping library root was accepted")
	}

	// Symlinked .edl beside media must not be read by edlMarkers.
	media := filepath.Join(movieDir, "Escape Movie (2001).mkv")
	if err := os.WriteFile(media, []byte("video"), 0o600); err != nil {
		t.Fatalf("write media: %v", err)
	}
	secretEDL := filepath.Join(outside, "escape.edl")
	if err := os.WriteFile(secretEDL, []byte("10.0\t40.0\t3\n"), 0o600); err != nil {
		t.Fatalf("write edl: %v", err)
	}
	if err := os.Symlink(secretEDL, filepath.Join(movieDir, "Escape Movie (2001).edl")); err != nil {
		t.Fatalf("symlink edl: %v", err)
	}
	sc := &scanCtx{}
	if spans := sc.edlMarkers(media, 120_000); len(spans) != 0 {
		t.Fatalf("edlMarkers followed symlinked .edl and returned %+v", spans)
	}
}
