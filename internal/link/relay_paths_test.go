package link

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestWriteCachedArtworkRefusesANameThatLeavesTheDir: the base name is built from
// ids; whatever they hold, nothing may be created, replaced or removed outside the
// artwork directory.
func TestWriteCachedArtworkRefusesANameThatLeavesTheDir(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "artwork")
	outside := filepath.Join(root, "escape-poster.png")
	sibling := filepath.Join(root, "escape-poster.jpg")
	if err := os.WriteFile(sibling, []byte("precious"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, base := range []string{"x/../../escape-poster", "../escape-poster", "sub/dir", `..\escape-poster`, ""} {
		if _, err := writeCachedArtwork(dir, base, "image/png", []byte("peer-bytes")); err == nil {
			t.Errorf("writeCachedArtwork(%q) = nil error, want a refusal", base)
		}
	}
	if _, err := os.Stat(outside); err == nil {
		t.Error("a file was written outside the artwork dir")
	}
	if b, err := os.ReadFile(sibling); err != nil || string(b) != "precious" {
		t.Errorf("a file outside the artwork dir was removed or changed: %q, %v", b, err)
	}
}

// TestCachedArtworkRefusesANameThatLeavesTheDir: the read side must not hand
// ServeFile an existing file that sits outside the directory.
func TestCachedArtworkRefusesANameThatLeavesTheDir(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "artwork")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "secret.jpg"), []byte("not an image the peer may name"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, ok := cachedArtwork(dir, "../secret", time.Time{}); ok {
		t.Errorf("cachedArtwork served %q from outside the dir", got)
	}
}

// TestRelayArtworkBaseDoesNotCarryThePeersID: the cache name is derived from local
// values only — whatever shape the sharer's id has, the base is one plain element.
func TestRelayArtworkBaseDoesNotCarryThePeersID(t *testing.T) {
	for _, id := range []string{"q/../../../name", `a\b`, "..", "../../x", "plain-id"} {
		base := relayArtworkBase("link-1", id, "poster")
		if base != filepath.Base(base) || base == "." || base == ".." || strings.ContainsAny(base, `/\`) || len(base) > 200 {
			t.Errorf("relayArtworkBase(%q) = %q, want a single plain element", id, base)
		}
	}
	a := relayArtworkBase("link-1", "id-a", "poster")
	if a == relayArtworkBase("link-1", "id-b", "poster") || a == relayArtworkBase("link-2", "id-a", "poster") ||
		a == relayArtworkBase("link-1", "id-a", "background") {
		t.Error("distinct (link, id, role) triples must not share a cache name")
	}
	if a != relayArtworkBase("link-1", "id-a", "poster") {
		t.Error("the name must be stable across calls so a re-fetch overwrites in place")
	}
}

// TestApplyRefusesAnEntityIDThatIsNotAnOpaqueToken: a sharer's ids are opaque
// tokens from another household; one with a path separator is not applied.
func TestApplyRefusesAnEntityIDThatIsNotAnOpaqueToken(t *testing.T) {
	s := &Service{mirror: &fakeMirror{}}
	for _, id := range []string{"q/../../../name", "..", "a/b", "", `a\b`, "a b", strings.Repeat("a", 129)} {
		err := s.Apply("l1", "lib1", []ExportEntity{{Type: "title", ID: id}}, "", true)
		if !errors.Is(err, ErrBadEntityID) {
			t.Errorf("Apply(id %q) = %v, want ErrBadEntityID", id, err)
		}
	}
	err := s.Apply("l1", "lib1", []ExportEntity{{Type: "title", ID: "0b9d6c4e-1f2a:x_y.z"}, {Type: "edition", ID: "e1", ParentID: "a/b"}}, "", true)
	if !errors.Is(err, ErrBadEntityID) {
		t.Errorf("Apply(parent id with '/') = %v, want ErrBadEntityID", err)
	}
	err = s.Apply("l1", "lib1", []ExportEntity{{Type: "title", ID: "0b9d6c4e-1f2a:x_y.z"}}, "", true)
	if errors.Is(err, ErrBadEntityID) {
		t.Errorf("a plain opaque id was refused: %v", err)
	}
}
