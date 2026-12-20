package catalog_test

import (
	"path/filepath"
	"testing"

	"github.com/goozakdev/obelo-server/internal/catalog"
)

// A stored cache-relative artwork name is one plain element under the artwork dir;
// a row that says otherwise must not resolve to a file outside it.
func TestResolveArtworkPathStaysInsideTheArtworkDir(t *testing.T) {
	dir := t.TempDir()
	svc := catalog.NewService(nil, dir)

	if got := svc.ResolveArtworkPath("tt1-poster.jpg"); got != filepath.Join(dir, "tt1-poster.jpg") {
		t.Errorf("plain name resolved to %q", got)
	}
	abs := filepath.Join(t.TempDir(), "poster.jpg")
	if got := svc.ResolveArtworkPath(abs); got != abs {
		t.Errorf("absolute local artwork changed: %q", got)
	}
	for _, p := range []string{"../escape.jpg", "x/../../escape.jpg", "sub/dir.jpg", "..", `..\escape.jpg`} {
		got := svc.ResolveArtworkPath(p)
		if filepath.Dir(got) != dir {
			t.Errorf("ResolveArtworkPath(%q) = %q, outside %q", p, got, dir)
		}
	}
}
