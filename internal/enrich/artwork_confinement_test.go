package enrich

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	pluginapi "github.com/goozakdev/obelo-server/pluginapi/v1"
)

// A metadata Plugin's strings (an artwork role, a cast personRef) end up inside an
// artwork-cache file name. Nothing a Plugin says may create, replace or remove a
// file outside the cache directory.
func TestPluginArtworkNamesCannotEscapeTheCache(t *testing.T) {
	base := t.TempDir()
	cacheDir := filepath.Join(base, "data", "artwork")
	outside := filepath.Join(base, "outside")
	for _, d := range []string{cacheDir, outside} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	victim := filepath.Join(outside, "pwn.png")
	if err := os.WriteFile(victim, []byte("victim"), 0o644); err != nil {
		t.Fatal(err)
	}

	meta := metadataFromRecord(pluginapi.MetadataRecord{
		Matched: true,
		Name:    "x",
		Artwork: []pluginapi.ArtworkRef{{Role: "/../../../outside/pwn", URL: "https://img.example/p.jpg"}},
		Cast:    []pluginapi.Credit{{Person: "p", PersonRef: "evil:/../../../outside/person", ImageURL: "https://img.example/h.jpg"}},
	})

	svc := NewService(nil, CompositeProvider{}, &formatFetcher{contentType: "image/jpeg"}, Enablement{}, cacheDir, 0)
	ctx := context.Background()

	if p, ok := svc.cacheArtwork(ctx, "11111111-2222-3333-4444-555555555555", meta.Artwork[0]); ok {
		t.Errorf("an unknown role was cached as %q", p)
	}
	key := personCacheKey(meta.Cast[0].PersonRef)
	if key != filepath.Base(key) || key == ".." {
		t.Errorf("personCacheKey = %q, want one plain file-name element", key)
	}
	// A person key that is not clean is refused even if a caller builds it by hand.
	if p, ok := svc.cacheArtwork(ctx, "../outside/person", ArtworkRef{Role: personProfileRole, URL: "https://img.example/h.jpg"}); ok {
		t.Errorf("a key with a separator was cached as %q", p)
	}
	svc.pruneArtworkFormats("../outside/pwn.jpg")

	for _, p := range []string{filepath.Join(outside, "pwn.jpg"), filepath.Join(outside, "person-profile.jpg")} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("file written outside the cache: %s", p)
		}
	}
	if b, err := os.ReadFile(victim); err != nil || string(b) != "victim" {
		t.Errorf("a file outside the cache was removed or changed: %q, %v", b, err)
	}
	if got := svc.cacheAbs("../outside/pwn.png"); filepath.Dir(got) != cacheDir {
		t.Errorf("cacheAbs resolved a traversal to %q", got)
	}
}

// The legitimate names still work: a known role, and a person ref with a colon.
func TestArtworkCacheStillNamesLegitimateRefs(t *testing.T) {
	dir := t.TempDir()
	svc := NewService(nil, CompositeProvider{}, &formatFetcher{contentType: "image/jpeg"}, Enablement{}, dir, 0)
	ctx := context.Background()
	for _, role := range []string{"poster", "background", "cover", "logo"} {
		if p, ok := svc.cacheArtwork(ctx, "k", ArtworkRef{Role: role, URL: "http://x/p"}); !ok || p != "k-"+role+".jpg" {
			t.Errorf("role %q: got %q, %v", role, p, ok)
		}
	}
	if got := personCacheKey("tmdb:12345"); got != "person-tmdb-12345" {
		t.Errorf("personCacheKey(tmdb:12345) = %q", got)
	}
	if p, ok := svc.cacheArtwork(ctx, personCacheKey("tmdb:12345"), ArtworkRef{Role: personProfileRole, URL: "http://x/h"}); !ok || p != "person-tmdb-12345-profile.jpg" {
		t.Errorf("person headshot: got %q, %v", p, ok)
	}
}
