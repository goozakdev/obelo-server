package api_test

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/goozakdev/obelo-server/internal/enrich"
	"github.com/goozakdev/obelo-server/internal/testharness"
)

// An artwork URL the Admin TYPES into PUT /titles/{id}/artwork (the client says so with
// "typed": true) is the operator's own choice, so a LAN address is fetched (a NAS image is the product's use case); one that
// a provider offered as a candidate is a third party's, even though the Admin selected
// it, and stays refused at the dial — with a 4xx the Admin can read, not a 500.
// The server is the real HTTPArtworkFetcher with no configured exemption, so loopback
// is "LAN" here.
func TestAdminTypedArtworkURLReachesTheLANButAProviderCandidateDoesNot(t *testing.T) {
	t.Parallel()
	requireNamingFixtures(t)
	var typedHits, candHits atomic.Int32
	lan := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/cand.jpg" {
			candHits.Add(1)
		} else {
			typedHits.Add(1)
		}
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(jpegImage("LAN"))
	}))
	defer lan.Close()

	prov := &fakeProvider{
		fn: func(enrich.TitleRef) (enrich.TitleMetadata, error) { return richMeta(), nil },
		artworkFn: func(_ enrich.TitleRef, role string) ([]enrich.ArtworkCandidate, error) {
			return []enrich.ArtworkCandidate{{URL: lan.URL + "/cand.jpg", Width: 1000, Height: 1500, Source: "tmdb"}}, nil
		},
	}
	srv := testharness.New(t,
		testharness.WithEnrichmentKey("test-key"),
		testharness.WithMetadataProvider(prov),
		testharness.WithArtworkFetcher(enrich.HTTPArtworkFetcher{}),
	)
	token := adminToken(t, srv)
	libID := createMovieLibrary(t, srv, token, namingRoot(t))
	scanLib(t, srv, token, libID, "")
	enrichLib(t, srv, token, libID, "")
	id := titleIDByName(t, srv, token, libID, "Pinned Movie")

	// The candidate the Admin merely selects: refused, 4xx, the LAN server never asked.
	var cands artworkCandidatesResp
	if st, body := srv.AuthGET("/api/v1/titles/"+id+"/artworkCandidates?role=poster", token, &cands); st != http.StatusOK || len(cands.Candidates) != 1 {
		t.Fatalf("GET artworkCandidates = %d (%d candidates); body: %s", st, len(cands.Candidates), body)
	}
	st, body := srv.JSON(http.MethodPut, "/api/v1/titles/"+id+"/artwork", token,
		map[string]any{"role": "poster", "url": cands.Candidates[0].URL}, nil)
	if st < 400 || st >= 500 {
		t.Fatalf("selecting a provider's LAN candidate = %d, want a 4xx; body: %s", st, body)
	}
	if n := candHits.Load(); n != 0 {
		t.Errorf("the LAN server was asked %d times for the provider's URL", n)
	}

	// The same server at a URL the Admin typed: fetched and applied.
	if st, body := srv.JSON(http.MethodPut, "/api/v1/titles/"+id+"/artwork", token,
		map[string]any{"role": "poster", "url": lan.URL + "/typed.jpg", "typed": true}, nil); st != http.StatusOK {
		t.Fatalf("an Admin-typed LAN URL = %d, want 200; body: %s", st, body)
	}
	if n := typedHits.Load(); n != 1 {
		t.Errorf("the LAN server was asked %d times for the typed URL, want 1", n)
	}
}

// "Typed" is the client's explicit declaration, never inferred from what the plugin
// answers: a PUT without it is guarded however the candidate lookup behaves (an
// unavailable plugin or an empty list must not turn a LAN URL into an exempt one), and
// a PUT with "typed": true is fetched.
func TestArtworkPutIsGuardedUnlessTheClientDeclaresTyped(t *testing.T) {
	t.Parallel()
	requireNamingFixtures(t)
	var hits atomic.Int32
	lan := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(jpegImage("LAN"))
	}))
	defer lan.Close()

	var mode atomic.Int32 // 0 offers the LAN URL, 1 is unavailable, 2 offers nothing
	prov := &fakeProvider{
		fn: func(enrich.TitleRef) (enrich.TitleMetadata, error) { return richMeta(), nil },
		artworkFn: func(_ enrich.TitleRef, _ string) ([]enrich.ArtworkCandidate, error) {
			switch mode.Load() {
			case 1:
				return nil, enrich.ErrSearchUnavailable
			case 2:
				return nil, nil
			}
			return []enrich.ArtworkCandidate{{URL: lan.URL + "/cand.jpg", Source: "plugin"}}, nil
		},
	}
	srv := testharness.New(t,
		testharness.WithEnrichmentKey("test-key"),
		testharness.WithMetadataProvider(prov),
		testharness.WithArtworkFetcher(enrich.HTTPArtworkFetcher{}),
	)
	token := adminToken(t, srv)
	libID := createMovieLibrary(t, srv, token, namingRoot(t))
	scanLib(t, srv, token, libID, "")
	enrichLib(t, srv, token, libID, "")
	id := titleIDByName(t, srv, token, libID, "Pinned Movie")

	var cands artworkCandidatesResp
	if st, body := srv.AuthGET("/api/v1/titles/"+id+"/artworkCandidates?role=poster", token, &cands); st != http.StatusOK || len(cands.Candidates) != 1 {
		t.Fatalf("GET artworkCandidates = %d (%d candidates); body: %s", st, len(cands.Candidates), body)
	}
	for _, m := range []int32{0, 1, 2} {
		mode.Store(m)
		st, body := srv.JSON(http.MethodPut, "/api/v1/titles/"+id+"/artwork", token,
			map[string]any{"role": "poster", "url": lan.URL + "/cand.jpg"}, nil)
		if st != http.StatusUnprocessableEntity {
			t.Errorf("mode %d: PUT without typed = %d, want 422; body: %s", m, st, body)
		}
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("the LAN host was asked %d times for an undeclared URL, want 0", n)
	}
	if st, body := srv.JSON(http.MethodPut, "/api/v1/titles/"+id+"/artwork", token,
		map[string]any{"role": "poster", "url": lan.URL + "/cand.jpg", "typed": true}, nil); st != http.StatusOK {
		t.Fatalf("PUT with typed:true = %d, want 200; body: %s", st, body)
	}
	if n := hits.Load(); n != 1 {
		t.Errorf("the LAN host was asked %d times for the typed URL, want 1", n)
	}
}

// The same for a browse parent (an Artist here).
func TestEntityArtworkPutIsGuardedUnlessTheClientDeclaresTyped(t *testing.T) {
	t.Parallel()
	requireMusicFixtures(t)
	var hits atomic.Int32
	lan := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(jpegImage("LAN"))
	}))
	defer lan.Close()

	var mode atomic.Int32 // 0 offers the LAN URL, 1 is unavailable, 2 offers nothing
	prov := &fakeProvider{
		fn: func(ref enrich.TitleRef) (enrich.TitleMetadata, error) {
			return enrich.TitleMetadata{Matched: true, Source: "musicbrainz", ExternalID: "mb-" + ref.Kind}, nil
		},
		artworkFn: func(_ enrich.TitleRef, _ string) ([]enrich.ArtworkCandidate, error) {
			switch mode.Load() {
			case 1:
				return nil, enrich.ErrSearchUnavailable
			case 2:
				return nil, nil
			}
			return []enrich.ArtworkCandidate{{URL: lan.URL + "/cand.jpg", Source: "plugin"}}, nil
		},
	}
	srv := testharness.New(t,
		testharness.WithMusicBrainzEnabled(true),
		testharness.WithMetadataProvider(prov),
		testharness.WithArtworkFetcher(enrich.HTTPArtworkFetcher{}),
	)
	token := adminToken(t, srv)
	libID := createMusicLibrary(t, srv, token, musicRoot(t))
	scanLib(t, srv, token, libID, "")
	enrichLib(t, srv, token, libID, "")
	artists := listArtists(t, srv, token, libID)
	if len(artists.Artists) == 0 {
		t.Skip("no artists in music fixture")
	}
	path := "/api/v1/artists/" + artists.Artists[0].ID + "/artwork"

	for _, m := range []int32{0, 1, 2} {
		mode.Store(m)
		st, body := srv.JSON(http.MethodPut, path, token,
			map[string]any{"role": "poster", "url": lan.URL + "/cand.jpg"}, nil)
		if st != http.StatusUnprocessableEntity {
			t.Errorf("mode %d: PUT without typed = %d, want 422; body: %s", m, st, body)
		}
	}
	if n := hits.Load(); n != 0 {
		t.Fatalf("the LAN host was asked %d times for an undeclared URL, want 0", n)
	}
	if st, body := srv.JSON(http.MethodPut, path, token,
		map[string]any{"role": "poster", "url": lan.URL + "/cand.jpg", "typed": true}, nil); st != http.StatusOK {
		t.Fatalf("PUT with typed:true = %d, want 200; body: %s", st, body)
	}
	if n := hits.Load(); n != 1 {
		t.Errorf("the LAN host was asked %d times for the typed URL, want 1", n)
	}
}
