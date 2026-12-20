package catalog_test

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/goozakdev/obelo-server/internal/access"
	"github.com/goozakdev/obelo-server/internal/catalog"
	"github.com/goozakdev/obelo-server/internal/store"
)

func openCatalogAuditDB(t *testing.T) (*store.DB, *catalog.Service) {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "cat-audit.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.Migrate(); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return db, catalog.NewService(db, filepath.Join(dir, "artwork"))
}

// TestRatingCeilingCoversTracksEpisodesArtworkAndPeople verifies Findings #12,
// #13, #14 and #16 at the catalog service layer.
func TestRatingCeilingCoversTracksEpisodesArtworkAndPeople(t *testing.T) {
	db, svc := openCatalogAuditDB(t)
	kidScope := access.Scope{
		LibraryIDs:    []string{"lib-mv", "lib-tv", "lib-mu"},
		RatingCeiling: 3, // PG-13 / TV-14
	}
	adminScope := access.AllAccess()

	// Seed libraries.
	for _, spec := range [][3]string{
		{"lib-mv", "Movies", "movie"},
		{"lib-tv", "Shows", "tv"},
		{"lib-mu", "Music", "music"},
	} {
		if _, err := db.CreateLibrary(spec[0], spec[1], spec[2], []store.LibraryRootInput{{ID: "r-" + spec[0], Path: t.TempDir()}}); err != nil {
			t.Fatalf("create library %s: %v", spec[0], err)
		}
	}

	// Finding #12: Album track listing must hide R-rated Track.
	if _, err := db.Exec(`INSERT INTO artists (id, library_id, name, sort_name, identity_key) VALUES ('ar1','lib-mu','Band','band','band')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO albums (id, artist_id, title, sort_title, identity_key) VALUES ('al1','ar1','LP','lp','lp')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO titles (id, library_id, kind, title, sort_title, identity_key, album_id, disc_number, track_number, content_rating) VALUES
		('t-ok', 'lib-mu', 'track', 'Clean Song', 'clean song', 'clean', 'al1', 1, 1, ''),
		('t-r',  'lib-mu', 'track', 'Explicit Song', 'explicit song', 'explicit', 'al1', 1, 2, 'R')`); err != nil {
		t.Fatal(err)
	}
	_, _, tracks, err := svc.Tracks(kidScope, "al1")
	if err != nil {
		t.Fatalf("Tracks(kid): %v", err)
	}
	if len(tracks) != 1 || tracks[0].ID != "t-ok" {
		t.Fatalf("Tracks(kid) = %+v, want only [t-ok]", tracks)
	}
	_, _, allTracks, err := svc.Tracks(adminScope, "al1")
	if err != nil || len(allTracks) != 2 {
		t.Fatalf("Tracks(admin) = %d err=%v, want 2", len(allTracks), err)
	}

	// Finding #16: Season episode listing must hide TV-MA Episode under TV-PG Show.
	if _, err := db.Exec(`INSERT INTO shows (id, library_id, title, sort_title, identity_key) VALUES ('sh-pg','lib-tv','Family Show','family show','family')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO entity_enrichment (entity_type, entity_id, content_rating) VALUES ('show','sh-pg','TV-PG')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO seasons (id, show_id, season_number, identity_key) VALUES ('se-pg-1','sh-pg',1,'family-s1')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO titles (id, library_id, kind, title, sort_title, identity_key, season_id, season_number, episode_number, content_rating) VALUES
		('ep-ok', 'lib-tv', 'episode', 'Nice Ep', 'nice ep', 'ep-ok', 'se-pg-1', 1, 1, ''),
		('ep-ma', 'lib-tv', 'episode', 'Mature Ep', 'mature ep', 'ep-ma', 'se-pg-1', 1, 2, 'TV-MA')`); err != nil {
		t.Fatal(err)
	}
	_, eps, err := svc.Episodes(kidScope, "se-pg-1")
	if err != nil {
		t.Fatalf("Episodes(kid): %v", err)
	}
	if len(eps) != 1 || eps[0].ID != "ep-ok" {
		t.Fatalf("Episodes(kid) = %+v, want only [ep-ok]", eps)
	}

	// Finding #13: Title, Episode, Show and Season artwork must enforce Rating ceiling.
	if _, err := db.Exec(`INSERT INTO titles (id, library_id, kind, title, sort_title, identity_key, content_rating) VALUES
		('m-pg', 'lib-mv', 'movie', 'PG Movie', 'pg movie', 'm-pg', 'PG'),
		('m-r',  'lib-mv', 'movie', 'R Movie',  'r movie',  'm-r',  'R')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO shows (id, library_id, title, sort_title, identity_key) VALUES ('sh-ma','lib-tv','Adult Show','adult show','adult')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO entity_enrichment (entity_type, entity_id, content_rating) VALUES ('show','sh-ma','TV-MA')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO seasons (id, show_id, season_number, identity_key) VALUES ('se-ma-1','sh-ma',1,'adult-s1')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO titles (id, library_id, kind, title, sort_title, identity_key, season_id, season_number, episode_number, content_rating) VALUES
		('ep-of-ma', 'lib-tv', 'episode', 'Ep of MA', 'ep of ma', 'ep-of-ma', 'se-ma-1', 1, 1, '')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO artwork (id, title_id, role, path, source) VALUES
		('a-mpg',   'm-pg',     'poster', 'mpg.jpg',   'fetched'),
		('a-mr',    'm-r',      'poster', 'mr.jpg',    'fetched'),
		('a-epma',  'ep-ma',    'poster', 'epma.jpg',  'fetched'),
		('a-epofm', 'ep-of-ma', 'poster', 'epofm.jpg', 'fetched')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO entity_artwork (id, entity_type, entity_id, role, path, source) VALUES
		('ea-shma', 'show',   'sh-ma',   'poster', 'shma.jpg', 'fetched'),
		('ea-sema', 'season', 'se-ma-1', 'poster', 'sema.jpg', 'fetched')`); err != nil {
		t.Fatal(err)
	}

	if _, err := svc.Artwork(kidScope, "m-pg", "poster"); err != nil {
		t.Errorf("Artwork(kid, m-pg) = %v, want nil", err)
	}
	for _, hiddenID := range []string{"m-r", "ep-ma", "ep-of-ma"} {
		if _, err := svc.Artwork(kidScope, hiddenID, "poster"); !errors.Is(err, catalog.ErrNotFound) {
			t.Errorf("Artwork(kid, %s) = %v, want ErrNotFound", hiddenID, err)
		}
	}
	if _, err := svc.EntityArtwork(kidScope, store.EntityShow, "sh-ma", "poster"); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("EntityArtwork(kid, sh-ma) = %v, want ErrNotFound", err)
	}
	if _, err := svc.EntityArtwork(kidScope, store.EntitySeason, "se-ma-1", "poster"); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("EntityArtwork(kid, se-ma-1) = %v, want ErrNotFound", err)
	}

	// Finding #14: Person headshot must respect Rating ceiling.
	if _, err := db.Exec(`INSERT INTO title_credits (title_id, person, person_ref, role, kind, ord) VALUES
		('m-r',  'Adult Actor',  'tmdb:777001', 'Actor', 'cast', 0),
		('m-pg', 'Family Actor', 'tmdb:777002', 'Actor', 'cast', 0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO entity_artwork (id, entity_type, entity_id, role, path, source) VALUES
		('ea-p1', 'person', 'tmdb:777001', 'profile', 'p1.jpg', 'fetched'),
		('ea-p2', 'person', 'tmdb:777002', 'profile', 'p2.jpg', 'fetched'),
		('ea-p3', 'person', 'tmdb:777003', 'profile', 'p3.jpg', 'fetched')`); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PersonArtwork(kidScope, "tmdb:777001", "profile"); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("PersonArtwork(kid, R-only actor) = %v, want ErrNotFound", err)
	}
	if _, err := svc.PersonArtwork(kidScope, "tmdb:777002", "profile"); err != nil {
		t.Errorf("PersonArtwork(kid, PG actor) = %v, want nil", err)
	}
	if _, err := svc.PersonArtwork(kidScope, "tmdb:777003", "profile"); !errors.Is(err, catalog.ErrNotFound) {
		t.Errorf("PersonArtwork(kid, uncredited actor) = %v, want ErrNotFound", err)
	}
	if _, err := svc.PersonArtwork(adminScope, "tmdb:777001", "profile"); err != nil {
		t.Errorf("PersonArtwork(admin, R-only actor) = %v, want nil", err)
	}
}
