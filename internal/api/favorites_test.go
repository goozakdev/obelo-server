package api_test

import (
	"net/http"
	"testing"

	"github.com/goozakdev/obelo-server/internal/testharness"
)

// Black-box HTTP tests for per-User music Favorites: PUT/DELETE /favorites/{id},
// GET /favorites (newest first, access-filtered), and isFavorite on the Album
// detail's Album and Tracks.

type favoriteResp struct {
	Kind       string `json:"kind"`
	ID         string `json:"id"`
	Title      string `json:"title"`
	ArtistName string `json:"artistName"`
	AlbumID    string `json:"albumId"`
	AlbumTitle string `json:"albumTitle"`
}

type favoritesListResp struct {
	Favorites []favoriteResp `json:"favorites"`
}

type favTracksResp struct {
	Album struct {
		ID         string `json:"id"`
		IsFavorite *bool  `json:"isFavorite"`
	} `json:"album"`
	Tracks []struct {
		ID         string `json:"id"`
		Title      string `json:"title"`
		IsFavorite bool   `json:"isFavorite"`
	} `json:"tracks"`
}

func putFavorite(srv *testharness.Server, token, id string) (int, errorEnvelope) {
	var env errorEnvelope
	st, _ := srv.JSON(http.MethodPut, "/api/v1/favorites/"+id, token, nil, &env)
	return st, env
}

func deleteFavorite(srv *testharness.Server, token, id string) int {
	st, _ := srv.JSON(http.MethodDelete, "/api/v1/favorites/"+id, token, nil, nil)
	return st
}

func listFavorites(t *testing.T, srv *testharness.Server, token string) []favoriteResp {
	t.Helper()
	var out favoritesListResp
	if st, raw := srv.AuthGET("/api/v1/favorites", token, &out); st != http.StatusOK {
		t.Fatalf("GET /favorites status %d; body: %s", st, raw)
	}
	return out.Favorites
}

func favAlbumDetail(t *testing.T, srv *testharness.Server, token, albumID string) favTracksResp {
	t.Helper()
	var out favTracksResp
	if st, raw := srv.AuthGET("/api/v1/albums/"+albumID+"/tracks", token, &out); st != http.StatusOK {
		t.Fatalf("GET album tracks status %d; body: %s", st, raw)
	}
	return out
}

func TestFavoritesLifecycle(t *testing.T) {
	t.Parallel()
	requireMusicFixtures(t)
	srv, admin, libID := scanMusicLibrary(t)
	radiohead := findArtist(t, listArtists(t, srv, admin, libID), "Radiohead")
	var okComputer albumResp
	for _, a := range artistAlbums(t, srv, admin, radiohead).Albums {
		if a.Title == "OK Computer" {
			okComputer = a
		}
	}
	if okComputer.ID == "" {
		t.Fatal("OK Computer album not found")
	}
	tracks := favAlbumDetail(t, srv, admin, okComputer.ID)
	if len(tracks.Tracks) < 2 {
		t.Fatalf("want >= 2 tracks, got %d", len(tracks.Tracks))
	}
	t1, t2 := tracks.Tracks[0], tracks.Tracks[1]

	// Fresh: nothing favorited, but the flags are present and false.
	if tracks.Album.IsFavorite == nil || *tracks.Album.IsFavorite || t1.IsFavorite {
		t.Fatalf("fresh album detail not all-false: album %v track %v", tracks.Album.IsFavorite, t1.IsFavorite)
	}
	if got := listFavorites(t, srv, admin); len(got) != 0 {
		t.Fatalf("fresh list = %+v, want empty", got)
	}

	// Track, then Album, then another Track; PUT twice is idempotent (204 both).
	for _, id := range []string{t1.ID, t1.ID, okComputer.ID, t2.ID} {
		if st, env := putFavorite(srv, admin, id); st != http.StatusNoContent {
			t.Fatalf("PUT %s = %d (%s), want 204", id, st, env.Error.Code)
		}
	}
	got := listFavorites(t, srv, admin)
	if len(got) != 3 || got[0].ID != t2.ID || got[1].ID != okComputer.ID || got[2].ID != t1.ID {
		t.Fatalf("list order = %+v, want [t2, album, t1]", got)
	}
	if got[0].Kind != "track" || got[0].AlbumID != okComputer.ID || got[0].ArtistName != "Radiohead" ||
		got[1].Kind != "album" || got[1].Title != "OK Computer" {
		t.Fatalf("list context wrong: %+v", got)
	}

	// isFavorite on the detail: album + both tracks marked independently.
	d := favAlbumDetail(t, srv, admin, okComputer.ID)
	if d.Album.IsFavorite == nil || !*d.Album.IsFavorite || !d.Tracks[0].IsFavorite || !d.Tracks[1].IsFavorite {
		t.Fatalf("detail flags wrong: %+v", d)
	}

	// Unfavoriting the album does not touch the tracks; DELETE twice is idempotent.
	for i := 0; i < 2; i++ {
		if st := deleteFavorite(srv, admin, okComputer.ID); st != http.StatusNoContent {
			t.Fatalf("DELETE album #%d = %d, want 204", i, st)
		}
	}
	d = favAlbumDetail(t, srv, admin, okComputer.ID)
	if *d.Album.IsFavorite || !d.Tracks[0].IsFavorite {
		t.Fatalf("after album unfavorite: album=%v track0=%v", *d.Album.IsFavorite, d.Tracks[0].IsFavorite)
	}
}

func TestFavoritesRejectsOtherKindsAndUnknown(t *testing.T) {
	t.Parallel()
	requireMusicFixtures(t)
	requireFixtures(t)
	srv, admin, _ := scanMusicLibrary(t)
	movieLib := createMovieLibrary(t, srv, admin, fixtureRoot(t))
	scanLib(t, srv, admin, movieLib, "")
	var movies titlesListResp
	srv.AuthGET("/api/v1/libraries/"+movieLib+"/titles?limit=50", admin, &movies)
	dune := findTitle(t, movies, "Dune")

	if st, env := putFavorite(srv, admin, dune); st != http.StatusUnprocessableEntity || env.Error.Code != "KIND_MISMATCH" {
		t.Errorf("PUT movie = %d %q, want 422 KIND_MISMATCH", st, env.Error.Code)
	}
	// A Member without the Movie Library must not learn the Movie exists (404, not
	// 422); with access they get the kind error.
	memberID := srv.CreateUser(admin, "kid", "memberpass123", "member")
	member := srv.LoginAs("kid", "memberpass123")
	if st, env := putFavorite(srv, member, dune); st != http.StatusNotFound || env.Error.Code != "NOT_FOUND" {
		t.Errorf("ungranted member PUT movie = %d %q, want 404 NOT_FOUND", st, env.Error.Code)
	}
	grantLibraries(t, srv, admin, memberID, movieLib)
	if st, env := putFavorite(srv, member, dune); st != http.StatusUnprocessableEntity || env.Error.Code != "KIND_MISMATCH" {
		t.Errorf("granted member PUT movie = %d %q, want 422 KIND_MISMATCH", st, env.Error.Code)
	}
	if st, env := putFavorite(srv, admin, "no-such-id"); st != http.StatusNotFound || env.Error.Code != "NOT_FOUND" {
		t.Errorf("PUT unknown = %d %q, want 404 NOT_FOUND", st, env.Error.Code)
	}
	if got := listFavorites(t, srv, admin); len(got) != 0 {
		t.Errorf("rejected PUTs left favorites: %+v", got)
	}
	if st, _ := srv.JSON(http.MethodGet, "/api/v1/favorites", "", nil, nil); st != http.StatusUnauthorized {
		t.Errorf("unauthenticated GET /favorites = %d, want 401", st)
	}
}

func TestFavoritesPerUserAndAccessFiltered(t *testing.T) {
	t.Parallel()
	requireMusicFixtures(t)
	srv, admin, libID := scanMusicLibrary(t)
	radiohead := findArtist(t, listArtists(t, srv, admin, libID), "Radiohead")
	albums := artistAlbums(t, srv, admin, radiohead).Albums
	albumID := albums[0].ID
	trackID := favAlbumDetail(t, srv, admin, albumID).Tracks[0].ID

	memberID := srv.CreateUser(admin, "kid", "memberpass123", "member")
	member := srv.LoginAs("kid", "memberpass123")

	// No Library granted: the Member cannot favorite what they cannot see (404,
	// like an unknown id) — and the failed PUT stored nothing.
	for _, id := range []string{albumID, trackID} {
		if st, _ := putFavorite(srv, member, id); st != http.StatusNotFound {
			t.Errorf("ungranted member PUT %s = %d, want 404", id, st)
		}
	}
	grantLibraries(t, srv, admin, memberID, libID)
	if st, _ := putFavorite(srv, member, trackID); st != http.StatusNoContent {
		t.Fatalf("granted member PUT = %d, want 204", st)
	}
	if st, _ := putFavorite(srv, admin, albumID); st != http.StatusNoContent {
		t.Fatalf("admin PUT = %d, want 204", st)
	}

	// Per-user isolation: each sees only their own.
	if got := listFavorites(t, srv, member); len(got) != 1 || got[0].ID != trackID {
		t.Errorf("member list = %+v, want only the track", got)
	}
	if got := listFavorites(t, srv, admin); len(got) != 1 || got[0].ID != albumID {
		t.Errorf("admin list = %+v, want only the album", got)
	}

	// Revoking access hides the member's existing favorite from the list.
	grantLibraries(t, srv, admin, memberID)
	if got := listFavorites(t, srv, member); len(got) != 0 {
		t.Errorf("revoked member list = %+v, want empty (access-filtered)", got)
	}
}
